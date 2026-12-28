// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"

	"github.com/Work-Fort/Hive/internal/domain"
)

// bundleWriteCaps are the capabilities every bundle write accepts (globally:
// Hive's bundles belong to no team).
var bundleWriteCaps = []string{"policy:manage", "policy:admin"}

// bundleRights is what the caller may do with bundles. It comes from the
// same check the write endpoints run (authorizeWrite and the privileged
// and target guards), worked out once per request, so a listing needs no
// store reads per bundle and the answer can't drift from what a save does.
type bundleRights struct {
	// write: the caller passes authorizeWrite (policy:manage or
	// policy:admin, API key scopes included).
	write bool
	// admin: the caller holds policy:admin, which privileged bundles need.
	admin bool
	// adminBundles are the bundles assigned to an admin, which need
	// policy:admin too. Only set for a caller with write and without admin.
	adminBundles map[string]bool
}

// canCreate reports whether the caller may create bundles
// (workfort.policy.v1 can_create).
func (r bundleRights) canCreate() bool { return r.write }

// canReplace reports whether the caller may save (replace or delete) a
// bundle that is privileged or not (workfort.policy.v1 can_replace).
func (r bundleRights) canReplace(name string, privileged bool) bool {
	return r.write && (r.admin || (!privileged && !r.adminBundles[name]))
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
	r := bundleRights{write: true, admin: b.authz.HasCapability(ctx, "policy:admin")}
	if r.admin {
		return r, nil
	}
	guard, err := b.authz.CurrentGuard(ctx)
	if err != nil {
		return bundleRights{}, mapDomainErr(err)
	}
	assignments, err := b.store.ListBundleAssignments(ctx)
	if err != nil {
		return bundleRights{}, mapDomainErr(err)
	}
	r.adminBundles = map[string]bool{}
	for _, a := range assignments {
		if !r.adminBundles[a.Bundle] && guard.TargetCoversAdmin(a.Target) {
			r.adminBundles[a.Bundle] = true
		}
	}
	return r, nil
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

// view is a workfort.policy.v1 Bundle with the caller's can_replace. The
// management API serves it with encoding/json, whose protobuf-go field
// names and omitempty leave a false can_replace out, as ProtoJSON does.
func (b *bundleAPI) view(bundle *domain.PolicyBundle, r bundleRights) *policyv1.Bundle {
	p := b.toProto(bundle)
	p.CanReplace = r.canReplace(p.Name, p.Privileged)
	return p
}
