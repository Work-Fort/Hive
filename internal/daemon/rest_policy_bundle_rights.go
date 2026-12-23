// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"

	"github.com/Work-Fort/Hive/internal/domain"
)

// bundleWriteCaps are the capabilities every bundle write accepts (globally:
// Hive's bundles belong to no team).
var bundleWriteCaps = []string{"policy:manage", "policy:admin"}

// bundleRights is what the caller may do with bundles. It comes from the
// same check the write endpoints run (authorizeWrite and the privileged
// guard), worked out once per request, so a listing needs no store reads
// per bundle and the answer can't drift from what a save does.
type bundleRights struct {
	// write: the caller passes authorizeWrite (policy:manage or
	// policy:admin, API key scopes included).
	write bool
	// admin: the caller holds policy:admin, which privileged bundles need.
	admin bool
}

// canCreate reports whether the caller may create bundles
// (workfort.policy.v1 can_create).
func (r bundleRights) canCreate() bool { return r.write }

// canReplace reports whether the caller may save (replace or delete) a
// bundle that is privileged or not (workfort.policy.v1 can_replace).
func (r bundleRights) canReplace(privileged bool) bool {
	return r.write && (r.admin || !privileged)
}

// rights works out the caller's bundleRights without denying the request:
// a caller who may only read gets no rights, and the denial is recorded as
// a probe, not as the request's denial.
func (b *bundleAPI) rights(ctx context.Context) (bundleRights, error) {
	if err := b.authz.authorizeRESTAny(ctx, "", bundleWriteCaps...); err != nil {
		if errors.Is(err, domain.ErrPermissionDenied) {
			recordProbe(ctx, bundleWriteCaps[0])
			return bundleRights{}, nil
		}
		return bundleRights{}, mapDomainErr(err)
	}
	return bundleRights{write: true, admin: b.authz.HasCapability(ctx, "policy:admin")}, nil
}

// bundleView is a workfort.policy.v1 Bundle with the caller's can_replace,
// in the JSON form the management API has always served (protobuf-go field
// names, empty values left out). Like ProtoJSON, a false can_replace is
// left out.
type bundleView struct {
	Name        string            `json:"name,omitempty"`
	Label       string            `json:"label,omitempty"`
	Description string            `json:"description,omitempty"`
	Grants      []*policyv1.Grant `json:"grants,omitempty"`
	Privileged  bool              `json:"privileged,omitempty"`
	CanReplace  bool              `json:"can_replace,omitempty" doc:"Whether the caller may save (replace or delete) this bundle, worked out with the check the writes use; absent means false"`
}

// createBundleBody and updateBundleBody read a bundle create or replace as
// workfort.policy.v1 CreateBundleRequest and UpdateBundleRequest. The
// read-only fields of a get (privileged, can_replace, revision) are unknown
// to them and ignored, so a bundle read with GET can be saved back
// unchanged; its revision is never used as the check.
type createBundleBody struct {
	protoBody[policyv1.CreateBundleRequest, *policyv1.CreateBundleRequest]
}

type updateBundleBody struct {
	protoBody[policyv1.UpdateBundleRequest, *policyv1.UpdateBundleRequest]
}

func (b *createBundleBody) bundle() *policyv1.Bundle {
	m := b.Message()
	return &policyv1.Bundle{Name: m.GetName(), Label: m.GetLabel(), Description: m.GetDescription(), Grants: m.GetGrants()}
}

func (b *updateBundleBody) bundle() *policyv1.Bundle {
	m := b.Message()
	return &policyv1.Bundle{Name: m.GetName(), Label: m.GetLabel(), Description: m.GetDescription(), Grants: m.GetGrants()}
}

// bundleOneView is a bundle with the bundles revision: the body of a get,
// create or replace (workfort.policy.v1 GetBundleResponse and the write
// responses).
type bundleOneView struct {
	Name        string            `json:"name,omitempty"`
	Label       string            `json:"label,omitempty"`
	Description string            `json:"description,omitempty"`
	Grants      []*policyv1.Grant `json:"grants,omitempty"`
	Privileged  bool              `json:"privileged,omitempty"`
	CanReplace  bool              `json:"can_replace,omitempty" doc:"Whether the caller may save (replace or delete) this bundle, worked out with the check the writes use; absent means false"`
	Revision    int64             `json:"revision" doc:"Bundles revision (after a write: the new one), to send back as base_revision"`
}

func (b *bundleAPI) oneView(bundle *domain.PolicyBundle, r bundleRights, rev int64) *bundleOneView {
	v := b.view(bundle, r)
	return &bundleOneView{
		Name: v.Name, Label: v.Label, Description: v.Description, Grants: v.Grants,
		Privileged: v.Privileged, CanReplace: v.CanReplace, Revision: rev,
	}
}

func (b *bundleAPI) view(bundle *domain.PolicyBundle, r bundleRights) *bundleView {
	p := b.toProto(bundle)
	return &bundleView{
		Name: p.Name, Label: p.Label, Description: p.Description, Grants: p.Grants,
		Privileged: p.Privileged, CanReplace: r.canReplace(p.Privileged),
	}
}

// withCallerRights adds the caller's can_replace to every bundle and
// can_create to the response of a ProtoJSON ListBundlesResponse, as
// workfort.policy.v1 names them. False values are left out, as ProtoJSON
// does. The response's version doesn't cover them: it stays the same for
// every caller.
func withCallerRights(raw []byte, resp *policyv1.ListBundlesResponse, r bundleRights) ([]byte, error) {
	if !r.write {
		return raw, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, fmt.Errorf("decode bundles response: %w", err)
	}
	top["can_create"] = json.RawMessage("true")
	if len(resp.Bundles) > 0 {
		var bundles []map[string]json.RawMessage
		if err := json.Unmarshal(top["bundles"], &bundles); err != nil {
			return nil, fmt.Errorf("decode bundles: %w", err)
		}
		if len(bundles) != len(resp.Bundles) {
			return nil, fmt.Errorf("decode bundles: got %d, want %d", len(bundles), len(resp.Bundles))
		}
		for i, bundle := range bundles {
			if r.canReplace(resp.Bundles[i].Privileged) {
				bundle["can_replace"] = json.RawMessage("true")
			}
		}
		enc, err := json.Marshal(bundles)
		if err != nil {
			return nil, err
		}
		top["bundles"] = enc
	}
	return json.Marshal(top)
}
