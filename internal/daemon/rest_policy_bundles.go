// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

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

	// reservedBundleNames are path segments under /v1/policy/bundles.
	reservedBundleNames = map[string]bool{"revisions": true, "rollback": true}
)

type BundleListOutput struct {
	ETag string `header:"ETag" doc:"Bundles revision as an entity tag; send it back in If-Match to save without overwriting a newer change"`
	Body struct {
		Revision  int64              `json:"revision" doc:"Bundles revision; increases on every bundle or assignment change"`
		CanCreate bool               `json:"can_create,omitempty" doc:"Whether the caller may create bundles, worked out with the check the writes use; absent means false"`
		Bundles   []*policyv1.Bundle `json:"bundles"`
	}
}

type BundleOutput struct {
	Revision int64  `header:"X-Bundles-Revision" doc:"Bundles revision after this call"`
	ETag     string `header:"ETag" doc:"The same revision as an entity tag, for If-Match"`
	Body     *bundleOneView
}

type BundleNameInput struct {
	Name string `path:"name" doc:"Bundle name"`
}

type CreateBundleInput struct {
	IfMatch string `header:"If-Match" doc:"Bundles revision (the ETag of a list or get) the change is based on, the same as base_revision; 409 with the current revision in ETag when it is no longer current. Omit both to save unconditionally; when both are set they must agree (400)."`
	Body    createBundleBody
}

type UpdateBundleInput struct {
	Name    string `path:"name" doc:"Bundle name"`
	IfMatch string `header:"If-Match" doc:"Bundles revision (the ETag of a list or get) the change is based on, the same as base_revision; 409 with the current revision in ETag when it is no longer current. Omit both to save unconditionally; when both are set they must agree (400)."`
	Body    updateBundleBody
}

type DeleteBundleInput struct {
	Name    string `path:"name" doc:"Bundle name"`
	IfMatch string `header:"If-Match" doc:"Bundles revision (the ETag of a list or get) the change is based on; 409 with the current revision in ETag when it is no longer current. Omit to save unconditionally."`
}

type BundleDeleteOutput struct {
	Revision int64  `header:"X-Bundles-Revision" doc:"Bundles revision after this call"`
	ETag     string `header:"ETag" doc:"The same revision as an entity tag, for If-Match"`
}

type BundleAssignmentListOutput struct {
	ETag string `header:"ETag" doc:"Bundles revision as an entity tag; send it back in If-Match to save without overwriting a newer change"`
	Body struct {
		Revision    int64                        `json:"revision" doc:"Bundles revision; increases on every bundle or assignment change"`
		Assignments []*policyv1.BundleAssignment `json:"assignments"`
	}
}

type BundleAssignmentOutput struct {
	Revision int64  `header:"X-Bundles-Revision" doc:"Bundles revision after this call"`
	ETag     string `header:"ETag" doc:"The same revision as an entity tag, for If-Match"`
	Body     *assignmentOneView
}

// assignmentOneView is an assignment with the bundles revision: the body of
// a get, create or replace (workfort.policy.v1 GetBundleAssignmentResponse
// and the write responses).
type assignmentOneView struct {
	ID          string            `json:"id,omitempty"`
	Bundle      string            `json:"bundle,omitempty"`
	Principals  []string          `json:"principals,omitempty" doc:"One target: team:<slug>, role:<name> or an agent name"`
	Scope       map[string]string `json:"scope,omitempty"`
	Description string            `json:"description,omitempty"`
	Revision    int64             `json:"revision" doc:"Bundles revision (after a write: the new one), to send back as base_revision"`
}

func assignmentOneOf(a *domain.BundleAssignment, rev int64) *assignmentOneView {
	p := assignmentToProto(a)
	return &assignmentOneView{ID: p.Id, Bundle: p.Bundle, Principals: p.Principals, Scope: p.Scope, Description: p.Description, Revision: rev}
}

// createAssignmentBody and updateAssignmentBody read an assignment create
// or replace as workfort.policy.v1 CreateBundleAssignmentRequest and
// UpdateBundleAssignmentRequest. A revision read with GET is ignored.
type createAssignmentBody struct {
	protoBody[policyv1.CreateBundleAssignmentRequest, *policyv1.CreateBundleAssignmentRequest]
}

type updateAssignmentBody struct {
	protoBody[policyv1.UpdateBundleAssignmentRequest, *policyv1.UpdateBundleAssignmentRequest]
}

func (b *createAssignmentBody) assignment() *policyv1.BundleAssignment {
	m := b.Message()
	return &policyv1.BundleAssignment{Id: m.GetId(), Bundle: m.GetBundle(), Principals: m.GetPrincipals(), Scope: m.GetScope(), Description: m.GetDescription()}
}

func (b *updateAssignmentBody) assignment() *policyv1.BundleAssignment {
	m := b.Message()
	return &policyv1.BundleAssignment{Id: m.GetId(), Bundle: m.GetBundle(), Principals: m.GetPrincipals(), Scope: m.GetScope(), Description: m.GetDescription()}
}

type BundleAssignmentIDInput struct {
	ID string `path:"id" doc:"Assignment ID"`
}

type CreateBundleAssignmentInput struct {
	IfMatch string `header:"If-Match" doc:"Bundles revision (the ETag of a list or get) the change is based on, the same as base_revision; 409 with the current revision in ETag when it is no longer current. Omit both to save unconditionally; when both are set they must agree (400)."`
	Body    createAssignmentBody
}

type UpdateBundleAssignmentInput struct {
	ID      string `path:"id" doc:"Assignment ID"`
	IfMatch string `header:"If-Match" doc:"Bundles revision (the ETag of a list or get) the change is based on, the same as base_revision; 409 with the current revision in ETag when it is no longer current. Omit both to save unconditionally; when both are set they must agree (400)."`
	Body    updateAssignmentBody
}

type DeleteBundleAssignmentInput struct {
	ID      string `path:"id" doc:"Assignment ID"`
	IfMatch string `header:"If-Match" doc:"Bundles revision (the ETag of a list or get) the change is based on; 409 with the current revision in ETag when it is no longer current. Omit to save unconditionally."`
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
	return b.rules.AnyPrivileged(bundle.Grants)
}

// guard returns the privileged rules and the base revision the store
// checks in the write's transaction.
func (b *bundleAPI) guard(ctx context.Context, admin bool, base int64) domain.BundleGuard {
	return domain.BundleGuard{
		Privileged: b.rules.AnyPrivileged, UnscopedOnly: b.rules.AnyUnscopedOnly,
		AllowPrivileged: admin, Author: callerName(ctx), BaseRevision: base,
	}
}

// targetWrite runs a write that changes what assignments give: without
// policy:admin it may not touch assignments that apply to an admin, nor the
// bundles of such assignments. Then it runs in a guarded write, so nobody can
// make a target an admin in between. write must use only w.
func (b *bundleAPI) targetWrite(ctx context.Context, admin bool, base int64, write func(w domain.GuardedWriter, guard domain.BundleGuard) (int64, error)) (rev int64, err error) {
	guard := b.guard(ctx, admin, base)
	if admin {
		return write(b.store, guard)
	}
	err = b.authz.guardedWrite(ctx, func(tx domain.GuardedTx, pg *policy.Guard) (err error) {
		guard.ProtectedTarget = pg.TargetCoversAdmin
		rev, err = write(tx, guard)
		return err
	})
	return rev, err
}

// bundlesETag is the entity tag of a bundles revision.
func bundlesETag(rev int64) string {
	return `"` + strconv.FormatInt(rev, 10) + `"`
}

// parseIfMatch reads the bundles revision of an If-Match header: one entity
// tag as sent in ETag ("12"; a weak W/"12" or a bare 12 are accepted too).
// Empty and "*" (the bundles always exist) mean no check and return 0.
func parseIfMatch(h string) (int64, error) {
	h = strings.TrimSpace(h)
	if h == "" || h == "*" {
		return 0, nil
	}
	tag := strings.TrimPrefix(h, "W/")
	if len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"' {
		tag = tag[1 : len(tag)-1]
	}
	rev, err := strconv.ParseInt(tag, 10, 64)
	if err != nil || rev < 1 {
		msg := fmt.Sprintf("invalid_if_match: If-Match %q must be one bundles revision as sent in ETag (for example \"12\")", h)
		return 0, huma.NewError(http.StatusBadRequest, msg, &huma.ErrorDetail{Message: msg, Location: "header.If-Match", Value: h})
	}
	return rev, nil
}

// ifMatchLocation is where a 409 points when the base revision came from
// If-Match (or there was none).
const ifMatchLocation = "header.If-Match"

// writeBase returns the base revision of a write from its If-Match header
// and body base_revision, which mean the same; both set and different is
// 400. A body base_revision below 1 is never current: 409 with the current
// revision, like any stale base. It also returns where a 409 should point.
func (b *bundleAPI) writeBase(ctx context.Context, ifMatch string, body *int64) (int64, string, error) {
	base, err := parseIfMatch(ifMatch)
	if err != nil || body == nil {
		return base, ifMatchLocation, err
	}
	if base > 0 && base != *body {
		msg := fmt.Sprintf("invalid_base_revision: base_revision %d does not match If-Match revision %d", *body, base)
		return 0, "", huma.NewError(http.StatusBadRequest, msg, &huma.ErrorDetail{Message: msg, Location: "body.base_revision", Value: *body})
	}
	if *body < 1 {
		return 0, "", b.notCurrent(ctx, *body, "body.base_revision")
	}
	return *body, "body.base_revision", nil
}

// notCurrent is the 409 of a base revision that can't be current (below
// 1), carrying the current revision like any stale base.
func (b *bundleAPI) notCurrent(ctx context.Context, base int64, location string) error {
	cur, err := b.store.GetBundlesRevision(ctx)
	if err != nil {
		return huma.Error500InternalServerError("read bundles revision")
	}
	return revisionConflict(&domain.RevisionConflictError{Base: base, Current: cur}, location)
}

// revisionConflict is the 409 of a write whose base revision is no longer
// current. The current revision is in the ETag and X-Bundles-Revision
// headers and in the error detail's value, so the caller can re-read,
// merge and retry.
func revisionConflict(c *domain.RevisionConflictError, location string) error {
	err := huma.NewError(http.StatusConflict, c.Error(), &huma.ErrorDetail{
		Message: "current revision", Location: location, Value: c.Current,
	})
	return huma.ErrorWithHeaders(err, http.Header{
		"Etag":               {bundlesETag(c.Current)},
		"X-Bundles-Revision": {strconv.FormatInt(c.Current, 10)},
	})
}

// mapBundleErr maps a store error of a bundle write; path locates the
// field a privileged_scoped error points at, and baseAt the base revision
// a 409 points at.
func mapBundleErr(err error, path, baseAt string) error {
	var conflict *domain.RevisionConflictError
	switch {
	case errors.As(err, &conflict):
		return revisionConflict(conflict, baseAt)
	case errors.Is(err, domain.ErrPrivilegedBundle):
		return forbiddenAdmin(strings.TrimPrefix(err.Error(), domain.ErrPrivilegedBundle.Error()+": "))
	case errors.Is(err, domain.ErrPrivilegedScoped):
		return invalidBundle("privileged_scoped", path, "%s",
			strings.TrimPrefix(err.Error(), domain.ErrPrivilegedScoped.Error()+": "))
	}
	return mapDomainErr(err)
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
	if reservedBundleNames[name] {
		return nil, invalidBundle("invalid_name", "name", "bundle name %q is reserved", name)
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
		if !domain.IsUnscoped(scope) && b.rules.IsUnscopedOnly(perm) {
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
	if err := b.authz.AuthorizeRESTAny(ctx, "", bundleWriteCaps...); err != nil {
		return false, mapDomainErr(err)
	}
	return b.authz.HasCapability(ctx, "policy:admin"), nil
}

func registerPolicyBundleRoutes(api huma.API, store domain.Store, authz *AuthzService, rules *policy.BundleRules, maxAge time.Duration) {
	b := &bundleAPI{store: store, authz: authz, rules: rules}
	registerSharedBundleRoutes(api, authz, b, maxAge)
	registerBundleRevisionRoutes(api, b)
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
		rights, err := b.rights(ctx)
		if err != nil {
			return nil, err
		}
		out := &BundleListOutput{ETag: bundlesETag(rev)}
		out.Body.Revision = rev
		out.Body.CanCreate = rights.canCreate()
		out.Body.Bundles = make([]*policyv1.Bundle, len(list))
		for i := range list {
			out.Body.Bundles[i] = b.view(&list[i], rights)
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
		// Read the revision before the object: a save landing between the
		// two reads then yields an older ETag (a spurious 409 at worst),
		// never old content under a newer ETag (a lost update).
		rev, err := store.GetBundlesRevision(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		bundle, err := store.GetPolicyBundle(ctx, in.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		rights, err := b.rights(ctx)
		if err != nil {
			return nil, err
		}
		return &BundleOutput{Revision: rev, ETag: bundlesETag(rev), Body: b.oneView(bundle, rights, rev)}, nil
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
		base, baseAt, err := b.writeBase(ctx, in.IfMatch, in.Body.Message().BaseRevision)
		if err != nil {
			return nil, err
		}
		body := in.Body.bundle()
		bundle, err := b.normalizeBundle(strings.TrimSpace(body.Name), body)
		if err != nil {
			return nil, err
		}
		if b.privileged(bundle) && !admin {
			return nil, forbiddenAdmin("the bundle grants a privileged permission")
		}
		rev, err := store.CreatePolicyBundle(ctx, bundle, b.guard(ctx, admin, base))
		if err != nil {
			return nil, mapBundleErr(err, "grants", baseAt)
		}
		b.authz.InvalidateBundles()
		return &BundleOutput{Revision: rev, ETag: bundlesETag(rev), Body: b.oneView(bundle, bundleRights{write: true, admin: admin}, rev)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-policy-bundle", Method: http.MethodPut, Path: "/v1/policy/bundles/{name}",
		Summary: "Replace a shared permission bundle (privileged bundles and bundles assigned to an admin need policy:admin)", Tags: tags,
	}, func(ctx context.Context, in *UpdateBundleInput) (*BundleOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		base, baseAt, err := b.writeBase(ctx, in.IfMatch, in.Body.Message().BaseRevision)
		if err != nil {
			return nil, err
		}
		body := in.Body.bundle()
		if body.Name != "" && body.Name != in.Name {
			return nil, invalidBundle("invalid_name", "name", "body name %q does not match %q (bundles can't be renamed)", body.Name, in.Name)
		}
		bundle, err := b.normalizeBundle(in.Name, body)
		if err != nil {
			return nil, err
		}
		rev, err := b.targetWrite(ctx, admin, base, func(w domain.GuardedWriter, guard domain.BundleGuard) (int64, error) {
			return w.UpdatePolicyBundle(ctx, bundle, guard)
		})
		if err != nil {
			return nil, mapBundleErr(err, "grants", baseAt)
		}
		b.authz.InvalidateBundles()
		return &BundleOutput{Revision: rev, ETag: bundlesETag(rev), Body: b.oneView(bundle, bundleRights{write: true, admin: admin}, rev)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-policy-bundle", Method: http.MethodDelete, Path: "/v1/policy/bundles/{name}",
		Summary: "Delete a shared permission bundle without assignments (privileged bundles need policy:admin)", Tags: tags,
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *DeleteBundleInput) (*BundleDeleteOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		base, err := parseIfMatch(in.IfMatch)
		if err != nil {
			return nil, err
		}
		rev, err := store.DeletePolicyBundle(ctx, in.Name, b.guard(ctx, admin, base))
		if err != nil {
			return nil, mapBundleErr(err, "", ifMatchLocation)
		}
		b.authz.InvalidateBundles()
		return &BundleDeleteOutput{Revision: rev, ETag: bundlesETag(rev)}, nil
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
		out := &BundleAssignmentListOutput{ETag: bundlesETag(rev)}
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
		// Read the revision before the object: a save landing between the
		// two reads then yields an older ETag (a spurious 409 at worst),
		// never old content under a newer ETag (a lost update).
		rev, err := store.GetBundlesRevision(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		a, err := store.GetBundleAssignment(ctx, in.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &BundleAssignmentOutput{Revision: rev, ETag: bundlesETag(rev), Body: assignmentOneOf(a, rev)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "create-policy-bundle-assignment", Method: http.MethodPost, Path: "/v1/policy/assignments",
		Summary: "Assign a bundle to a team (team:<slug>), role (role:<name>) or agent; privileged bundles and targets that include an admin need policy:admin", Tags: tags,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *CreateBundleAssignmentInput) (*BundleAssignmentOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		base, baseAt, err := b.writeBase(ctx, in.IfMatch, in.Body.Message().BaseRevision)
		if err != nil {
			return nil, err
		}
		body := in.Body.assignment()
		id := strings.TrimSpace(body.Id)
		if id == "" {
			id = NewID("ba")
		}
		a, err := normalizeAssignment(id, body)
		if err != nil {
			return nil, err
		}
		rev, err := b.targetWrite(ctx, admin, base, func(w domain.GuardedWriter, guard domain.BundleGuard) (int64, error) {
			return w.CreateBundleAssignment(ctx, a, guard)
		})
		if err != nil {
			return nil, mapBundleErr(err, "scope", baseAt)
		}
		b.authz.InvalidateBundles()
		return &BundleAssignmentOutput{Revision: rev, ETag: bundlesETag(rev), Body: assignmentOneOf(a, rev)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-policy-bundle-assignment", Method: http.MethodPut, Path: "/v1/policy/assignments/{id}",
		Summary: "Replace a central bundle assignment; privileged bundles and targets that include an admin need policy:admin", Tags: tags,
	}, func(ctx context.Context, in *UpdateBundleAssignmentInput) (*BundleAssignmentOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		base, baseAt, err := b.writeBase(ctx, in.IfMatch, in.Body.Message().BaseRevision)
		if err != nil {
			return nil, err
		}
		body := in.Body.assignment()
		if body.Id != "" && body.Id != in.ID {
			return nil, invalidBundle("invalid_id", "id", "body id %q does not match %q (ids are stable)", body.Id, in.ID)
		}
		a, err := normalizeAssignment(in.ID, body)
		if err != nil {
			return nil, err
		}
		rev, err := b.targetWrite(ctx, admin, base, func(w domain.GuardedWriter, guard domain.BundleGuard) (int64, error) {
			return w.UpdateBundleAssignment(ctx, a, guard)
		})
		if err != nil {
			return nil, mapBundleErr(err, "scope", baseAt)
		}
		b.authz.InvalidateBundles()
		return &BundleAssignmentOutput{Revision: rev, ETag: bundlesETag(rev), Body: assignmentOneOf(a, rev)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-policy-bundle-assignment", Method: http.MethodDelete, Path: "/v1/policy/assignments/{id}",
		Summary: "Delete a central bundle assignment; privileged bundles and targets that include an admin need policy:admin", Tags: tags,
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *DeleteBundleAssignmentInput) (*BundleDeleteOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		base, err := parseIfMatch(in.IfMatch)
		if err != nil {
			return nil, err
		}
		rev, err := b.targetWrite(ctx, admin, base, func(w domain.GuardedWriter, guard domain.BundleGuard) (int64, error) {
			return w.DeleteBundleAssignment(ctx, in.ID, guard)
		})
		if err != nil {
			return nil, mapBundleErr(err, "", ifMatchLocation)
		}
		b.authz.InvalidateBundles()
		return &BundleDeleteOutput{Revision: rev, ETag: bundlesETag(rev)}, nil
	})
}
