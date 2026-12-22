// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// Shared permission bundles and Hive's central assignments of them
// (workfort.policy.v1 Bundle / BundleAssignment, wi_1504c7e0). Management
// lives under Hive's own /v1/policy prefix; the shared contract
// (/v1/policy/shared) serves them to other services separately.

var (
	bundleNameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)
	assignmentIDRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	scopeKeyRe       = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	maxBundleGrants  = 256
	maxScopeEntries  = 16
	maxScopeValueLen = 256
)

type BundleListOutput struct {
	Body struct {
		Revision int64              `json:"revision" doc:"Bundles revision; increases on every bundle or assignment change"`
		Bundles  []*policyv1.Bundle `json:"bundles"`
	}
}

type BundleOutput struct {
	Revision int64 `header:"X-Bundles-Revision" doc:"Bundles revision after this call"`
	Body     *policyv1.Bundle
}

type BundleNameInput struct {
	Name string `path:"name" doc:"Bundle name"`
}

type CreateBundleInput struct {
	Body *policyv1.Bundle
}

type UpdateBundleInput struct {
	Name string `path:"name" doc:"Bundle name"`
	Body *policyv1.Bundle
}

type BundleDeleteOutput struct {
	Revision int64 `header:"X-Bundles-Revision" doc:"Bundles revision after this call"`
}

type BundleAssignmentListOutput struct {
	Body struct {
		Revision    int64                        `json:"revision" doc:"Bundles revision; increases on every bundle or assignment change"`
		Assignments []*policyv1.BundleAssignment `json:"assignments"`
	}
}

type BundleAssignmentOutput struct {
	Revision int64 `header:"X-Bundles-Revision" doc:"Bundles revision after this call"`
	Body     *policyv1.BundleAssignment
}

type BundleAssignmentIDInput struct {
	ID string `path:"id" doc:"Assignment ID"`
}

type CreateBundleAssignmentInput struct {
	Body *policyv1.BundleAssignment
}

type UpdateBundleAssignmentInput struct {
	ID   string `path:"id" doc:"Assignment ID"`
	Body *policyv1.BundleAssignment
}

type bundleAPI struct {
	store domain.Store
	authz *AuthzService
	rules *policy.BundleRules
}

func invalidBundle(code, path, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	return huma.NewError(http.StatusUnprocessableEntity, code+": "+msg, &huma.ErrorDetail{
		Message: code + ": " + msg, Location: "body." + path,
	})
}

func (b *bundleAPI) privileged(bundle *domain.PolicyBundle) bool {
	for _, g := range bundle.Grants {
		if b.rules.IsPrivileged(g.Permission) {
			return true
		}
	}
	return false
}

func (b *bundleAPI) toProto(bundle *domain.PolicyBundle) *policyv1.Bundle {
	out := &policyv1.Bundle{
		Name: bundle.Name, Label: bundle.Label, Description: bundle.Description,
		Grants: make([]*policyv1.Grant, len(bundle.Grants)), Privileged: b.privileged(bundle),
	}
	for i, g := range bundle.Grants {
		out.Grants[i] = &policyv1.Grant{Permission: g.Permission, Scope: maps.Clone(g.Scope)}
	}
	return out
}

func assignmentToProto(a *domain.BundleAssignment) *policyv1.BundleAssignment {
	out := &policyv1.BundleAssignment{
		Id: a.ID, Bundle: a.Bundle, Principals: []string{a.Target}, Description: a.Description,
	}
	if len(a.Scope) > 0 {
		out.Scope = maps.Clone(a.Scope)
	}
	return out
}

func validateScope(path string, scope map[string]string) (map[string]string, error) {
	if len(scope) > maxScopeEntries {
		return nil, invalidBundle("invalid_scope", path, "at most %d scope keys", maxScopeEntries)
	}
	out := map[string]string{}
	for k, v := range scope {
		if !scopeKeyRe.MatchString(k) {
			return nil, invalidBundle("invalid_scope", path, "invalid scope key %q", k)
		}
		v = strings.TrimSpace(v)
		if v == "" || len(v) > maxScopeValueLen {
			return nil, invalidBundle("invalid_scope", path, "scope %q needs a value of 1-%d characters", k, maxScopeValueLen)
		}
		out[k] = v
	}
	return out, nil
}

// normalizeBundle validates body and returns the domain bundle with
// canonical permission names.
func (b *bundleAPI) normalizeBundle(name string, body *policyv1.Bundle) (*domain.PolicyBundle, error) {
	if body == nil {
		return nil, invalidBundle("invalid_bundle", "", "body is required")
	}
	if !bundleNameRe.MatchString(name) {
		return nil, invalidBundle("invalid_name", "name", "bundle name %q must match %s", name, bundleNameRe)
	}
	if len(body.Grants) == 0 {
		return nil, invalidBundle("invalid_bundle", "grants", "a bundle needs at least one grant")
	}
	if len(body.Grants) > maxBundleGrants {
		return nil, invalidBundle("invalid_bundle", "grants", "at most %d grants", maxBundleGrants)
	}
	out := &domain.PolicyBundle{
		Name: name, Label: strings.TrimSpace(body.Label), Description: strings.TrimSpace(body.Description),
		Grants: make([]domain.BundleGrant, 0, len(body.Grants)),
	}
	seen := map[string]struct{}{}
	for i, g := range body.Grants {
		path := fmt.Sprintf("grants[%d]", i)
		if g == nil {
			return nil, invalidBundle("invalid_permission", path, "grant is empty")
		}
		perm, err := policy.CanonicalBundlePermission(g.Permission)
		if err != nil {
			return nil, invalidBundle("invalid_permission", path+".permission", "%s", err.Error())
		}
		scope, err := validateScope(path+".scope", g.Scope)
		if err != nil {
			return nil, err
		}
		if len(scope) > 0 && b.rules.IsPrivileged(perm) {
			return nil, invalidBundle("privileged_scoped", path+".scope", "privileged permission %q must be unscoped", perm)
		}
		key := perm + "\x00" + fmt.Sprint(scope)
		if _, dup := seen[key]; dup {
			return nil, invalidBundle("duplicate_grant", path, "duplicate grant %q", perm)
		}
		seen[key] = struct{}{}
		grant := domain.BundleGrant{Permission: perm}
		if len(scope) > 0 {
			grant.Scope = scope
		}
		out.Grants = append(out.Grants, grant)
	}
	return out, nil
}

// validateTarget checks an assignment target: "team:<slug>", "role:<name>"
// or an agent name.
func validateTarget(target string) error {
	if target == "" {
		return invalidBundle("invalid_principal", "principals", "an assignment needs exactly one target")
	}
	if strings.ContainsAny(target, " \t\r\n") || len(target) > 128 {
		return invalidBundle("invalid_principal", "principals[0]", "invalid target %q", target)
	}
	if prefix, rest, ok := strings.Cut(target, ":"); ok {
		if (prefix != "team" && prefix != "role") || rest == "" || strings.Contains(rest, ":") {
			return invalidBundle("invalid_principal", "principals[0]",
				"target %q must be team:<slug>, role:<name> or an agent name", target)
		}
	}
	return nil
}

func normalizeAssignment(id string, body *policyv1.BundleAssignment) (*domain.BundleAssignment, error) {
	if body == nil {
		return nil, invalidBundle("invalid_assignment", "", "body is required")
	}
	if !assignmentIDRe.MatchString(id) {
		return nil, invalidBundle("invalid_id", "id", "assignment id %q must match %s", id, assignmentIDRe)
	}
	if len(body.Principals) != 1 {
		return nil, invalidBundle("invalid_principal", "principals", "a central assignment has exactly one target (team:<slug>, role:<name> or an agent name)")
	}
	target := strings.TrimSpace(body.Principals[0])
	if err := validateTarget(target); err != nil {
		return nil, err
	}
	bundle := strings.TrimSpace(body.Bundle)
	if bundle == "" {
		return nil, invalidBundle("invalid_assignment", "bundle", "bundle is required")
	}
	scope, err := validateScope("scope", body.Scope)
	if err != nil {
		return nil, err
	}
	return &domain.BundleAssignment{
		ID: id, Bundle: bundle, Target: target, Scope: scope, Description: strings.TrimSpace(body.Description),
	}, nil
}

func (b *bundleAPI) authorizeRead(ctx context.Context) error {
	return mapDomainErr(b.authz.AuthorizeRESTAny(ctx, "", "policy:read", "policy:manage", "policy:admin"))
}

// authorizeWrite authorizes a mutating call and reports whether the caller
// holds policy:admin, which privileged bundles need.
func (b *bundleAPI) authorizeWrite(ctx context.Context) (bool, error) {
	if err := b.authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin"); err != nil {
		return false, mapDomainErr(err)
	}
	return b.authz.HasCapability(ctx, "policy:admin"), nil
}

// checkAssignable loads the bundle of a and enforces the privileged rules:
// policy:admin to assign it, and no assignment scope.
func (b *bundleAPI) checkAssignable(ctx context.Context, a *domain.BundleAssignment, admin bool) error {
	bundle, err := b.store.GetPolicyBundle(ctx, a.Bundle)
	if err != nil {
		return mapDomainErr(err)
	}
	if !b.privileged(bundle) {
		return nil
	}
	if !admin {
		return forbiddenAdmin(fmt.Sprintf("bundle %q is privileged", bundle.Name))
	}
	if len(a.Scope) > 0 {
		return invalidBundle("privileged_scoped", "scope", "privileged bundle %q can't be assigned with a scope", bundle.Name)
	}
	return nil
}

func registerPolicyBundleRoutes(api huma.API, store domain.Store, authz *AuthzService, rules *policy.BundleRules) {
	b := &bundleAPI{store: store, authz: authz, rules: rules}
	tags := []string{"Policy bundles"}

	huma.Register(api, huma.Operation{
		OperationID: "list-policy-bundles", Method: http.MethodGet, Path: "/v1/policy/bundles",
		Summary: "List shared permission bundles", Tags: tags,
	}, func(ctx context.Context, _ *struct{}) (*BundleListOutput, error) {
		if err := b.authorizeRead(ctx); err != nil {
			return nil, err
		}
		rev, err := store.GetBundlesRevision(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		list, err := store.ListPolicyBundles(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &BundleListOutput{}
		out.Body.Revision = rev
		out.Body.Bundles = make([]*policyv1.Bundle, len(list))
		for i := range list {
			out.Body.Bundles[i] = b.toProto(&list[i])
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-policy-bundle", Method: http.MethodGet, Path: "/v1/policy/bundles/{name}",
		Summary: "Get a shared permission bundle", Tags: tags,
	}, func(ctx context.Context, in *BundleNameInput) (*BundleOutput, error) {
		if err := b.authorizeRead(ctx); err != nil {
			return nil, err
		}
		bundle, err := store.GetPolicyBundle(ctx, in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		rev, err := store.GetBundlesRevision(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &BundleOutput{Revision: rev, Body: b.toProto(bundle)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "create-policy-bundle", Method: http.MethodPost, Path: "/v1/policy/bundles",
		Summary: "Create a shared permission bundle (privileged bundles need policy:admin)", Tags: tags,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *CreateBundleInput) (*BundleOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		name := ""
		if in.Body != nil {
			name = strings.TrimSpace(in.Body.Name)
		}
		bundle, err := b.normalizeBundle(name, in.Body)
		if err != nil {
			return nil, err
		}
		if b.privileged(bundle) && !admin {
			return nil, forbiddenAdmin("the bundle grants a privileged permission")
		}
		rev, err := store.CreatePolicyBundle(ctx, bundle)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		b.authz.InvalidateBundles()
		return &BundleOutput{Revision: rev, Body: b.toProto(bundle)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-policy-bundle", Method: http.MethodPut, Path: "/v1/policy/bundles/{name}",
		Summary: "Replace a shared permission bundle (privileged bundles need policy:admin)", Tags: tags,
	}, func(ctx context.Context, in *UpdateBundleInput) (*BundleOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		if in.Body != nil && in.Body.Name != "" && in.Body.Name != in.Name {
			return nil, invalidBundle("invalid_name", "name", "body name %q does not match %q (bundles can't be renamed)", in.Body.Name, in.Name)
		}
		bundle, err := b.normalizeBundle(in.Name, in.Body)
		if err != nil {
			return nil, err
		}
		cur, err := store.GetPolicyBundle(ctx, in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !admin && (b.privileged(cur) || b.privileged(bundle)) {
			return nil, forbiddenAdmin("the bundle is or would become privileged")
		}
		if b.privileged(bundle) && !b.privileged(cur) {
			list, err := store.ListBundleAssignments(ctx)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			for _, a := range list {
				if a.Bundle == in.Name && len(a.Scope) > 0 {
					return nil, invalidBundle("privileged_scoped", "grants",
						"the bundle would become privileged but assignment %q has a scope", a.ID)
				}
			}
		}
		rev, err := store.UpdatePolicyBundle(ctx, bundle)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		b.authz.InvalidateBundles()
		bundle.CreatedAt = cur.CreatedAt
		return &BundleOutput{Revision: rev, Body: b.toProto(bundle)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-policy-bundle", Method: http.MethodDelete, Path: "/v1/policy/bundles/{name}",
		Summary: "Delete a shared permission bundle without assignments (privileged bundles need policy:admin)", Tags: tags,
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *BundleNameInput) (*BundleDeleteOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		cur, err := store.GetPolicyBundle(ctx, in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !admin && b.privileged(cur) {
			return nil, forbiddenAdmin(fmt.Sprintf("bundle %q is privileged", in.Name))
		}
		rev, err := store.DeletePolicyBundle(ctx, in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		b.authz.InvalidateBundles()
		return &BundleDeleteOutput{Revision: rev}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-policy-bundle-assignments", Method: http.MethodGet, Path: "/v1/policy/assignments",
		Summary: "List Hive's central bundle assignments", Tags: tags,
	}, func(ctx context.Context, _ *struct{}) (*BundleAssignmentListOutput, error) {
		if err := b.authorizeRead(ctx); err != nil {
			return nil, err
		}
		rev, err := store.GetBundlesRevision(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		list, err := store.ListBundleAssignments(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &BundleAssignmentListOutput{}
		out.Body.Revision = rev
		out.Body.Assignments = make([]*policyv1.BundleAssignment, len(list))
		for i := range list {
			out.Body.Assignments[i] = assignmentToProto(&list[i])
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-policy-bundle-assignment", Method: http.MethodGet, Path: "/v1/policy/assignments/{id}",
		Summary: "Get a central bundle assignment", Tags: tags,
	}, func(ctx context.Context, in *BundleAssignmentIDInput) (*BundleAssignmentOutput, error) {
		if err := b.authorizeRead(ctx); err != nil {
			return nil, err
		}
		a, err := store.GetBundleAssignment(ctx, in.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		rev, err := store.GetBundlesRevision(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &BundleAssignmentOutput{Revision: rev, Body: assignmentToProto(a)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "create-policy-bundle-assignment", Method: http.MethodPost, Path: "/v1/policy/assignments",
		Summary: "Assign a bundle to a team (team:<slug>), role (role:<name>) or agent; privileged bundles need policy:admin", Tags: tags,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *CreateBundleAssignmentInput) (*BundleAssignmentOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		id := ""
		if in.Body != nil {
			id = strings.TrimSpace(in.Body.Id)
		}
		if id == "" {
			id = NewID("ba")
		}
		a, err := normalizeAssignment(id, in.Body)
		if err != nil {
			return nil, err
		}
		if err := b.checkAssignable(ctx, a, admin); err != nil {
			return nil, err
		}
		rev, err := store.CreateBundleAssignment(ctx, a)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		b.authz.InvalidateBundles()
		return &BundleAssignmentOutput{Revision: rev, Body: assignmentToProto(a)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-policy-bundle-assignment", Method: http.MethodPut, Path: "/v1/policy/assignments/{id}",
		Summary: "Replace a central bundle assignment; privileged bundles need policy:admin", Tags: tags,
	}, func(ctx context.Context, in *UpdateBundleAssignmentInput) (*BundleAssignmentOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		if in.Body != nil && in.Body.Id != "" && in.Body.Id != in.ID {
			return nil, invalidBundle("invalid_id", "id", "body id %q does not match %q (ids are stable)", in.Body.Id, in.ID)
		}
		a, err := normalizeAssignment(in.ID, in.Body)
		if err != nil {
			return nil, err
		}
		cur, err := store.GetBundleAssignment(ctx, in.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if cur.Bundle != a.Bundle && !admin {
			// Moving away from a privileged bundle changes who holds it.
			if bundle, err := store.GetPolicyBundle(ctx, cur.Bundle); err == nil && b.privileged(bundle) {
				return nil, forbiddenAdmin(fmt.Sprintf("bundle %q is privileged", bundle.Name))
			}
		}
		if err := b.checkAssignable(ctx, a, admin); err != nil {
			return nil, err
		}
		rev, err := store.UpdateBundleAssignment(ctx, a)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		b.authz.InvalidateBundles()
		return &BundleAssignmentOutput{Revision: rev, Body: assignmentToProto(a)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-policy-bundle-assignment", Method: http.MethodDelete, Path: "/v1/policy/assignments/{id}",
		Summary: "Delete a central bundle assignment; privileged bundles need policy:admin", Tags: tags,
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *BundleAssignmentIDInput) (*BundleDeleteOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		cur, err := store.GetBundleAssignment(ctx, in.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !admin {
			if bundle, err := store.GetPolicyBundle(ctx, cur.Bundle); err == nil && b.privileged(bundle) {
				return nil, forbiddenAdmin(fmt.Sprintf("bundle %q is privileged", bundle.Name))
			}
		}
		rev, err := store.DeleteBundleAssignment(ctx, in.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		b.authz.InvalidateBundles()
		return &BundleDeleteOutput{Revision: rev}, nil
	})
}
