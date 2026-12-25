// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"
)

// DefaultBundlesMaxAge is how long services may use their cached copy of
// GET /v1/policy/shared/bundles unless --bundles-max-age says otherwise.
const DefaultBundlesMaxAge = 15 * time.Minute

// sharedBundlesBody encodes a ListBundlesResponse as snake_case ProtoJSON
// (max_age as a "900s" duration string), as workfort.policy.v1 requires.
type sharedBundlesBody struct {
	*policyv1.ListBundlesResponse
}

func (b sharedBundlesBody) MarshalJSON() ([]byte, error) {
	return wire.Marshal(b.ListBundlesResponse)
}

func (sharedBundlesBody) Schema(huma.Registry) *huma.Schema {
	return tagProto(&huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.policy.v1 ListBundlesResponse (snake_case ProtoJSON)",
		Properties: map[string]*huma.Schema{
			"version":     {Type: huma.TypeString, Description: "Opaque version; changes with any bundle, assignment or role holder"},
			"max_age":     {Type: huma.TypeString, Description: "How long the cached copy may be used (ProtoJSON duration, e.g. \"900s\")"},
			"bundles":     {Type: huma.TypeArray, Items: &huma.Schema{Type: huma.TypeObject, AdditionalProperties: true}},
			"assignments": {Type: huma.TypeArray, Items: &huma.Schema{Type: huma.TypeObject, AdditionalProperties: true}},
			"can_create":  {Type: huma.TypeBoolean, Description: "Whether the caller may create bundles; absent means false. Each bundle carries can_replace the same way"},
		},
		AdditionalProperties: true,
	}, &policyv1.ListBundlesResponse{})
}

type SharedBundlesOutput struct {
	Body sharedBundlesBody
}

// roleAssignmentDescription names the role an expanded assignment came
// from, keeping the assignment's own description.
func roleAssignmentDescription(role, desc string) string {
	if desc == "" {
		return "Role " + role
	}
	return "Role " + role + ": " + desc
}

// sharedBundles builds the ListBundlesResponse: every bundle and central
// assignment, with role assignments expanded to the role's current holders.
func (b *bundleAPI) sharedBundles(ctx context.Context, maxAge time.Duration) (*policyv1.ListBundlesResponse, error) {
	bundles, err := b.store.ListPolicyBundles(ctx)
	if err != nil {
		return nil, err
	}
	assignments, err := b.store.ListBundleAssignments(ctx)
	if err != nil {
		return nil, err
	}
	var holders map[string][]string
	for _, a := range assignments {
		if strings.HasPrefix(a.Target, "role:") {
			if holders, err = b.store.ListRoleHolders(ctx); err != nil {
				return nil, err
			}
			break
		}
	}

	resp := &policyv1.ListBundlesResponse{
		Bundles:     make([]*policyv1.Bundle, len(bundles)),
		Assignments: make([]*policyv1.BundleAssignment, len(assignments)),
	}
	for i := range bundles {
		resp.Bundles[i] = b.toProto(&bundles[i])
	}
	slices.SortFunc(resp.Bundles, func(x, y *policyv1.Bundle) int { return strings.Compare(x.Name, y.Name) })
	for i := range assignments {
		a := assignmentToProto(&assignments[i])
		if role, ok := strings.CutPrefix(assignments[i].Target, "role:"); ok {
			a.Principals = slices.Clone(holders[role])
			slices.Sort(a.Principals)
			a.Description = roleAssignmentDescription(role, a.Description)
		}
		resp.Assignments[i] = a
	}
	slices.SortFunc(resp.Assignments, func(x, y *policyv1.BundleAssignment) int { return strings.Compare(x.Id, y.Id) })

	// The version hashes the content itself, so it changes with anything
	// served (a role's holders included) and with nothing else. The
	// caller's can_create and can_replace are set after this, by the
	// handler: the version doesn't cover them.
	canon, err := proto.MarshalOptions{Deterministic: true}.Marshal(resp)
	if err != nil {
		return nil, fmt.Errorf("serialize bundles: %w", err)
	}
	sum := sha256.Sum256(canon)
	resp.Version = hex.EncodeToString(sum[:])
	resp.MaxAge = durationpb.New(maxAge)
	return resp, nil
}

func registerSharedBundleRoutes(api huma.API, authz *AuthzService, b *bundleAPI, maxAge time.Duration) {
	if maxAge <= 0 {
		maxAge = DefaultBundlesMaxAge
	}
	huma.Register(api, huma.Operation{
		OperationID: "list-shared-policy-bundles", Method: http.MethodGet, Path: "/v1/policy/shared/bundles",
		Summary: "Shared bundles and central assignments for services (workfort.policy.v1 ListBundlesResponse)",
		Description: "Role assignments arrive expanded to the role's current holders; teams stay team:<slug>. " +
			"Open to the callers of /v1/directory/teams (team:read) and to policy:read holders. " +
			"can_create and each bundle's can_replace say whether this caller may save; the version doesn't cover them.",
		Tags: []string{"Policy bundles"},
	}, func(ctx context.Context, _ *struct{}) (*SharedBundlesOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", "team:read", "team:manage", "policy:read", "policy:manage", "policy:admin"); err != nil {
			return nil, mapDomainErr(err)
		}
		resp, err := b.sharedBundles(ctx, maxAge)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		rights, err := b.rights(ctx)
		if err != nil {
			return nil, err
		}
		// Set after sharedBundles hashed the version, so the version stays
		// the same for every caller.
		resp.CanCreate = rights.canCreate()
		for _, bundle := range resp.Bundles {
			bundle.CanReplace = rights.canReplace(bundle.Name, bundle.Privileged)
		}
		return &SharedBundlesOutput{Body: sharedBundlesBody{resp}}, nil
	})
}
