// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// --- types ---

type policyGroupResponse struct {
	Name        string     `json:"name" doc:"Group name (referenced as group:<name>)"`
	Description string     `json:"description" doc:"Free-form description"`
	Protected   bool       `json:"protected" doc:"Effective protection: only policy:admin may modify"`
	Members     []string   `json:"members" doc:"Member principals"`
	CreatedAt   *time.Time `json:"created_at,omitempty" doc:"Creation timestamp"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty" doc:"Last update timestamp"`
}

type policyRuleResponse struct {
	ID           string     `json:"id,omitempty" doc:"Rule ID (empty in file mode)"`
	Team         string     `json:"team" doc:"Team pattern: *, self, or a path.Match glob"`
	Principals   []string   `json:"principals" doc:"Principals: usernames, subjects, name prefixes such as worker-*, group:<name>, user:<name> (OIDC humans only), agent:<name> (mTLS / API key agents only), or *"`
	Capabilities []string   `json:"capabilities" doc:"Granted capabilities (or *)"`
	Description  string     `json:"description" doc:"Free-form description"`
	CreatedAt    *time.Time `json:"created_at,omitempty" doc:"Creation timestamp"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty" doc:"Last update timestamp"`
}

type policyResponse struct {
	Source          string                `json:"source" enum:"db,file" doc:"Policy source"`
	Revision        int64                 `json:"revision" doc:"Policy revision (0 in file mode)"`
	BootstrapAdmins []string              `json:"bootstrap_admins" doc:"Immutable bootstrap super-admins"`
	Groups          []policyGroupResponse `json:"groups"`
	Rules           []policyRuleResponse  `json:"rules"`
}

type PolicyOutput struct {
	Body policyResponse
}

type PolicyEvaluateInput struct {
	Body struct {
		Subject    string   `json:"subject,omitempty" doc:"Caller subject"`
		Username   string   `json:"username" doc:"Caller username / principal"`
		Groups     []string `json:"groups,omitempty" doc:"Token (OIDC) groups"`
		AuthMethod string   `json:"auth_method,omitempty" doc:"Caller auth method: oidc (a person), oidc_agent (an OIDC token with the agent claim), mtls, or api_key. Typed principals (user:<name>, agent:<name>) match only when it is set; bare principals match every method."`
		Capability string   `json:"capability" doc:"Capability to check" minLength:"1"`
		Team       string   `json:"team,omitempty" doc:"Target team name (empty = global)"`
		CallerTeam string   `json:"caller_team,omitempty" doc:"Caller's own team name"`
	}
}

type policyEvaluateResponse struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
	// Source names what allowed the request: a rule ID, or
	// "hive:<assignment id>" for a central bundle assignment.
	Source string `json:"source,omitempty" doc:"What allowed the request: a rule ID, or hive:<assignment id> for a central bundle assignment"`
	// Bundle is the bundle of a central assignment that allowed the request.
	Bundle string `json:"bundle,omitempty" doc:"Bundle of the central assignment that allowed the request"`
	// Permission is the bundle grant that matched, as written.
	Permission string `json:"permission,omitempty" doc:"Bundle grant permission that matched, as written"`
}

type PolicyEvaluateOutput struct {
	Body policyEvaluateResponse
}

type PolicyGroupListOutput struct {
	Body []policyGroupResponse
}

type PolicyGroupOutput struct {
	Body policyGroupResponse
}

type PolicyGroupNameInput struct {
	Name string `path:"name" doc:"Group name"`
}

type CreatePolicyGroupInput struct {
	Body struct {
		Name        string   `json:"name" minLength:"1" doc:"Group name"`
		Description string   `json:"description,omitempty" doc:"Description"`
		Protected   bool     `json:"protected,omitempty" doc:"Mark protected (policy:admin only)"`
		Members     []string `json:"members,omitempty" doc:"Initial members"`
	}
}

type UpdatePolicyGroupInput struct {
	Name string `path:"name" doc:"Group name"`
	Body struct {
		Description *string `json:"description,omitempty" doc:"Description"`
		Protected   *bool   `json:"protected,omitempty" doc:"Protected flag (policy:admin only)"`
	}
}

type AddPolicyGroupMemberInput struct {
	Name string `path:"name" doc:"Group name"`
	Body struct {
		Principal string `json:"principal" minLength:"1" doc:"Principal to add"`
	}
}

type PolicyGroupMemberInput struct {
	Name      string `path:"name" doc:"Group name"`
	Principal string `path:"principal" doc:"Member principal"`
}

type PolicyRuleListOutput struct {
	Body []policyRuleResponse
}

type PolicyRuleOutput struct {
	Body policyRuleResponse
}

type policyRuleBody struct {
	Team         string   `json:"team" minLength:"1" doc:"Team pattern"`
	Principals   []string `json:"principals" doc:"Principals"`
	Capabilities []string `json:"capabilities" doc:"Capabilities"`
	Description  string   `json:"description,omitempty" doc:"Description"`
}

type CreatePolicyRuleInput struct {
	Body policyRuleBody
}

type UpdatePolicyRuleInput struct {
	ID   string `path:"id" doc:"Rule ID"`
	Body policyRuleBody
}

type PolicyImportInput struct {
	Body struct {
		Document string `json:"document" minLength:"1" doc:"HuJSON/JSON permissions document (non-hive sections ignored)"`
		Tests    string `json:"tests,omitempty" doc:"Optional HuJSON/JSON policy test suite for parity"`
		Replace  bool   `json:"replace,omitempty" doc:"Replace the DB policy instead of merging"`
		DryRun   bool   `json:"dry_run,omitempty" doc:"Report without applying"`
	}
}

type policyImportResponse struct {
	Applied        bool                    `json:"applied"`
	DryRun         bool                    `json:"dry_run"`
	Revision       int64                   `json:"revision"`
	Groups         int                     `json:"groups"`
	Rules          int                     `json:"rules"`
	CasesChecked   int                     `json:"cases_checked"`
	Mismatches     []policy.ParityMismatch `json:"mismatches"`
	TestFailures   []string                `json:"test_failures"`
	StructuralDiff []string                `json:"structural_diff"`
}

type PolicyImportOutput struct {
	Body policyImportResponse
}

// --- service ---

// policyAPI implements the /v1/policy* endpoints and the two-tier admin
// boundary (Decision 0047).
type policyAPI struct {
	store domain.Store
	authz *AuthzService
}

func (p *policyAPI) dbProvider() *policy.DBProvider {
	d, _ := p.authz.Provider().(*policy.DBProvider)
	return d
}

func (p *policyAPI) source() string {
	switch p.authz.Provider().(type) {
	case *policy.DBProvider:
		return "db"
	case nil:
		return "none"
	default:
		return "file"
	}
}

var errPolicyReadOnly = huma.NewError(http.StatusConflict,
	"policy is managed by the deprecated --policy-file; runtime policy changes are disabled until the daemon runs without --policy-file (import with 'hive policy import' first)")

func (p *policyAPI) authorizeRead(ctx context.Context) error {
	return mapDomainErr(p.authz.AuthorizeRESTAny(ctx, "", "policy:read", "policy:manage", "policy:admin"))
}

// authorizeWrite authorizes a mutating call and reports whether the caller is
// a policy:admin (super-admin tier).
func (p *policyAPI) authorizeWrite(ctx context.Context) (bool, error) {
	if err := p.authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin"); err != nil {
		return false, mapDomainErr(err)
	}
	if p.dbProvider() == nil {
		return false, errPolicyReadOnly
	}
	return p.authz.HasCapability(ctx, "policy:admin"), nil
}

// write runs fn, which checks and makes a change of the policy, in one guarded
// write, and then applies the new policy. The guard is over the policy before
// the change.
func (p *policyAPI) write(ctx context.Context, fn func(tx domain.GuardedTx, guard *policy.Guard) error) error {
	if err := p.authz.guardedWrite(ctx, fn); err != nil {
		return mapDomainErr(err)
	}
	return p.refresh(ctx)
}

func (p *policyAPI) refresh(ctx context.Context) error {
	if d := p.dbProvider(); d != nil {
		if err := d.Refresh(ctx); err != nil {
			return mapDomainErr(err)
		}
	}
	return nil
}

func forbiddenAdmin(reason string) error {
	return huma.NewError(http.StatusForbidden, "requires policy:admin: "+reason)
}

// checkGroupWrite refuses changing a protected group or its members.
func checkGroupWrite(guard *policy.Guard, group string) error {
	if guard.IsProtectedGroup(group) {
		return forbiddenAdmin("group " + group + " is protected")
	}
	return nil
}

func groupToResponse(g domain.PolicyGroup, guard *policy.Guard) policyGroupResponse {
	members := g.Members
	if members == nil {
		members = []string{}
	}
	resp := policyGroupResponse{
		Name:        g.Name,
		Description: g.Description,
		Protected:   g.Protected || (guard != nil && guard.IsProtectedGroup(g.Name)),
		Members:     members,
	}
	if !g.CreatedAt.IsZero() {
		c, u := g.CreatedAt, g.UpdatedAt
		resp.CreatedAt, resp.UpdatedAt = &c, &u
	}
	return resp
}

func ruleToResponse(r domain.PolicyRule) policyRuleResponse {
	resp := policyRuleResponse{
		ID: r.ID, Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities, Description: r.Description,
	}
	if resp.Principals == nil {
		resp.Principals = []string{}
	}
	if resp.Capabilities == nil {
		resp.Capabilities = []string{}
	}
	if !r.CreatedAt.IsZero() {
		c, u := r.CreatedAt, r.UpdatedAt
		resp.CreatedAt, resp.UpdatedAt = &c, &u
	}
	return resp
}

// SnapshotFromPolicy converts an in-memory policy (e.g. a file policy) into a
// snapshot without IDs or timestamps.
func SnapshotFromPolicy(pol *policy.Policy) *domain.PolicySnapshot {
	snap := &domain.PolicySnapshot{Groups: []domain.PolicyGroup{}, Rules: []domain.PolicyRule{}}
	if pol == nil {
		return snap
	}
	names := make([]string, 0, len(pol.Groups))
	for n := range pol.Groups {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		snap.Groups = append(snap.Groups, domain.PolicyGroup{Name: n, Members: append([]string{}, pol.Groups[n]...)})
	}
	for _, r := range pol.Hive {
		snap.Rules = append(snap.Rules, domain.PolicyRule{Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities})
	}
	return snap
}

func (p *policyAPI) currentSnapshot(ctx context.Context) (*domain.PolicySnapshot, error) {
	if p.dbProvider() != nil {
		snap, err := p.store.GetPolicySnapshot(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return snap, nil
	}
	var cur *policy.Policy
	if prov := p.authz.Provider(); prov != nil {
		cur = prov.Current()
	}
	return SnapshotFromPolicy(cur), nil
}

func sortedBootstrap(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func validateGroupName(name string) error {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, " \t\n/") || strings.HasPrefix(name, "group:") {
		return huma.Error400BadRequest("invalid group name " + fmt.Sprintf("%q", name))
	}
	return nil
}

func normalizeRuleBody(b policyRuleBody) (domain.PolicyRule, error) {
	r := domain.PolicyRule{
		Team:         strings.TrimSpace(b.Team),
		Principals:   trimNonEmpty(b.Principals),
		Capabilities: trimNonEmpty(b.Capabilities),
		Description:  b.Description,
	}
	if err := policy.ValidateRule(policy.Rule{Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities}); err != nil {
		return r, huma.Error400BadRequest("invalid rule" + err.Error())
	}
	return r, nil
}

func trimNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]struct{}{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// keyCaller is what a caller of /v1/api-keys may do.
type keyCaller int

const (
	// keyCallerAgents holds only agent:manage: explicit, unprivileged scopes,
	// and new keys only as checkAPIKeyIssue says.
	keyCallerAgents keyCaller = iota
	// keyCallerManager holds policy:manage: every key of agents that are not
	// super-admins, except those with a protected scope.
	keyCallerManager
	// keyCallerAdmin holds policy:admin: every key.
	keyCallerAdmin
)

// authorizeAPIKeys authorizes a call of /v1/api-keys and says what the caller
// may do. It may read the store, so call it before a guarded write.
func (a *AuthzService) authorizeAPIKeys(ctx context.Context) (keyCaller, error) {
	if err := a.AuthorizeRESTAny(ctx, "", "agent:manage", "policy:manage", "policy:admin"); err != nil {
		return keyCallerAgents, mapDomainErr(err)
	}
	switch {
	case a.HasCapability(ctx, "policy:admin"):
		return keyCallerAdmin, nil
	case a.HasCapability(ctx, "policy:manage"):
		return keyCallerManager, nil
	}
	return keyCallerAgents, nil
}

// checkKeyScopes refuses the key scopes that caller may not give. An unscoped
// key carries every capability its principal holds at use time, so with only
// agent:manage a key minted for an agent without rights would silently gain
// those the agent gets later. Requiring explicit scopes pins the key's power
// at mint time.
func checkKeyScopes(caller keyCaller, scopes []string) error {
	if caller == keyCallerAdmin {
		return nil
	}
	if caller == keyCallerAgents && len(scopes) == 0 {
		return huma.Error403Forbidden("requires policy:manage: unscoped key")
	}
	return refusePrivilegedScopes(scopes)
}

// checkAPIKeyIssue decides whether caller, who doesn't hold policy:admin, may
// issue a key for principal. authorizeAPIKeyPrincipal and checkKeyScopes must
// accept it. With only agent:manage it must also be one of:
//   - a local worker, in local mode;
//   - the first key ever (revoked keys count) of an agent without any rights.
//
// It runs in the transaction that stores the key.
func checkAPIKeyIssue(ctx context.Context, r domain.GuardReader, authz *AuthzService, guard *policy.Guard, caller keyCaller, principal string, scopes []string) error {
	if err := checkKeyScopes(caller, scopes); err != nil {
		return err
	}
	if err := authorizeAPIKeyPrincipal(ctx, r, authz, guard, caller, principal, scopes); err != nil {
		return err
	}
	if caller == keyCallerManager || authz.isLocalWorker(principal) {
		return nil
	}
	keys, err := r.ListAPIKeys(ctx, principal)
	if err != nil {
		return mapDomainErr(err)
	}
	if len(keys) > 0 {
		return huma.Error403Forbidden(fmt.Sprintf("requires policy:manage: principal %q already has or had an API key", principal))
	}
	if source, ok := guard.AgentRights(principal); ok {
		return huma.Error403Forbidden(fmt.Sprintf("requires policy:manage: principal %q already has rights (%s)", principal, source))
	}
	return nil
}

// authorizeAPIKeyPrincipal enforces the API key no-escalation rule for callers
// without policy:admin: they may not manage keys with a protected scope, nor
// keys of super-admins (OIDC-group-only ones included) or known humans
// (observed OIDC subjects and usernames, reserved human names). With only
// agent:manage the principal must also be a registered agent. Local workers
// need not be registered yet: creating their first key registers them.
//
// Issuing and revoking a key run it in the transaction of the write.
func authorizeAPIKeyPrincipal(ctx context.Context, r domain.GuardReader, authz *AuthzService, guard *policy.Guard, caller keyCaller, principal string, scopes []string) error {
	if err := refusePrivilegedScopes(scopes); err != nil {
		return err
	}
	if caller == keyCallerAgents && !authz.isLocalWorker(principal) {
		if _, err := r.GetAgent(ctx, principal); errors.Is(err, domain.ErrNotFound) {
			return huma.Error403Forbidden(fmt.Sprintf("requires policy:manage: principal %q is not a registered agent", principal))
		} else if err != nil {
			return mapDomainErr(err)
		}
	}
	if guard.IsKnownHuman(principal) {
		return huma.Error403Forbidden(fmt.Sprintf("principal %q is a human; API keys are for agents", principal))
	}
	if guard.IsPrivilegedPrincipal(principal) {
		return forbiddenAdmin(fmt.Sprintf("principal %q is privileged", principal))
	}
	return nil
}

// refusePrivilegedScopes refuses key scopes with a protected capability.
func refusePrivilegedScopes(scopes []string) error {
	for _, s := range scopes {
		if policy.IsPrivilegedCapability(s) {
			return forbiddenAdmin("scope " + s + " is privileged")
		}
	}
	return nil
}

// authorizeAPIKeyAccess guards reading key.
func authorizeAPIKeyAccess(ctx context.Context, store domain.Store, authz *AuthzService, caller keyCaller, key *domain.APIKey) error {
	if caller == keyCallerAdmin {
		return nil
	}
	guard, err := authz.CurrentGuard(ctx)
	if err != nil {
		return mapDomainErr(err)
	}
	return authorizeAPIKeyPrincipal(ctx, store, authz, guard, caller, key.Principal, key.Scopes)
}

// --- routes ---

func registerPolicyRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	p := &policyAPI{store: store, authz: authz}
	tags := []string{"Policy"}

	huma.Register(api, huma.Operation{
		OperationID: "get-policy", Method: http.MethodGet, Path: "/v1/policy",
		Summary: "Get the active authorization policy", Tags: tags,
	}, func(ctx context.Context, _ *struct{}) (*PolicyOutput, error) {
		if err := p.authorizeRead(ctx); err != nil {
			return nil, err
		}
		snap, err := p.currentSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		guard, err := authz.PolicyGuard(ctx, snap)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := policyResponse{
			Source:          p.source(),
			Revision:        snap.Revision,
			BootstrapAdmins: sortedBootstrap(authz.BootstrapAdmins()),
			Groups:          []policyGroupResponse{},
			Rules:           []policyRuleResponse{},
		}
		for _, g := range snap.Groups {
			resp.Groups = append(resp.Groups, groupToResponse(g, guard))
		}
		for _, r := range snap.Rules {
			resp.Rules = append(resp.Rules, ruleToResponse(r))
		}
		return &PolicyOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "evaluate-policy", Method: http.MethodPost, Path: "/v1/policy/evaluate",
		Summary: "Dry-run an authorization decision against the active policy", Tags: tags,
	}, func(ctx context.Context, in *PolicyEvaluateInput) (*PolicyEvaluateOutput, error) {
		if err := p.authorizeRead(ctx); err != nil {
			return nil, err
		}
		b := in.Body
		if !policy.IsKnownCapability(b.Capability) {
			return nil, huma.Error400BadRequest("unknown capability: " + b.Capability)
		}
		switch b.AuthMethod {
		case "", "oidc", "mtls", "api_key", "oidc_agent":
		default:
			return nil, huma.Error400BadRequest("unknown auth_method: " + b.AuthMethod + " (want oidc, oidc_agent, mtls, or api_key)")
		}
		subject := b.Subject
		if subject == "" {
			subject = b.Username
		}
		if authz.IsBootstrapAdmin(subject, b.Username) {
			return &PolicyEvaluateOutput{Body: policyEvaluateResponse{Allowed: true, Reason: "bootstrap admin"}}, nil
		}
		var pol *policy.Policy
		if prov := authz.Provider(); prov != nil {
			pol = prov.Current()
		}
		if pol == nil {
			return &PolicyEvaluateOutput{Body: policyEvaluateResponse{Allowed: false, Reason: "no active policy (default deny)"}}, nil
		}
		idx := pol.MatchRuleWithAuthMethod(subject, b.Username, b.Groups, b.AuthMethod, b.Capability, b.Team, b.CallerTeam)
		if idx < 0 {
			src, err := p.authz.EvaluateBundles(ctx, subject, b.Username, b.AuthMethod, b.Capability, b.Team, b.CallerTeam)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			if src == nil {
				return &PolicyEvaluateOutput{Body: policyEvaluateResponse{Allowed: false, Reason: "no matching rule or bundle assignment (default deny)"}}, nil
			}
			return &PolicyEvaluateOutput{Body: policyEvaluateResponse{
				Allowed:    true,
				Reason:     fmt.Sprintf("allowed by %s (bundle %s, grant %s)", src.Assignment, src.Bundle, src.Grant.Permission),
				Source:     src.Assignment,
				Bundle:     src.Bundle,
				Permission: src.Grant.Permission,
			}}, nil
		}
		reason, source := fmt.Sprintf("allowed by rule #%d", idx), fmt.Sprintf("rules[%d]", idx)
		if snap := p.dbProvider().Snapshot(); snap != nil && idx < len(snap.Rules) {
			reason, source = "allowed by rule "+snap.Rules[idx].ID, snap.Rules[idx].ID
		}
		return &PolicyEvaluateOutput{Body: policyEvaluateResponse{Allowed: true, Reason: reason, Source: source}}, nil
	})

	// --- groups ---

	huma.Register(api, huma.Operation{
		OperationID: "list-policy-groups", Method: http.MethodGet, Path: "/v1/policy/groups",
		Summary: "List policy groups", Tags: tags,
	}, func(ctx context.Context, _ *struct{}) (*PolicyGroupListOutput, error) {
		if err := p.authorizeRead(ctx); err != nil {
			return nil, err
		}
		snap, err := p.currentSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		guard, err := authz.PolicyGuard(ctx, snap)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := []policyGroupResponse{}
		for _, g := range snap.Groups {
			out = append(out, groupToResponse(g, guard))
		}
		return &PolicyGroupListOutput{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-policy-group", Method: http.MethodGet, Path: "/v1/policy/groups/{name}",
		Summary: "Get a policy group", Tags: tags,
	}, func(ctx context.Context, in *PolicyGroupNameInput) (*PolicyGroupOutput, error) {
		if err := p.authorizeRead(ctx); err != nil {
			return nil, err
		}
		snap, err := p.currentSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		guard, err := authz.PolicyGuard(ctx, snap)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		for _, g := range snap.Groups {
			if g.Name == in.Name {
				return &PolicyGroupOutput{Body: groupToResponse(g, guard)}, nil
			}
		}
		return nil, huma.Error404NotFound("policy group not found: " + in.Name)
	})

	huma.Register(api, huma.Operation{
		OperationID: "create-policy-group", Method: http.MethodPost, Path: "/v1/policy/groups",
		Summary: "Create a policy group", Tags: tags, DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *CreatePolicyGroupInput) (*PolicyGroupOutput, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		name := in.Body.Name
		if err := validateGroupName(name); err != nil {
			return nil, err
		}
		g := &domain.PolicyGroup{Name: name, Description: in.Body.Description, Protected: in.Body.Protected, Members: trimNonEmpty(in.Body.Members)}
		for _, m := range g.Members {
			if err := policy.ValidateGroupMember(m); err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
		}
		if !isAdmin && g.Protected {
			return nil, forbiddenAdmin("cannot create a protected group")
		}
		var resp policyGroupResponse
		err = p.write(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			if !isAdmin {
				if err := checkGroupWrite(guard, name); err != nil {
					return err
				}
			}
			if err := tx.CreatePolicyGroup(ctx, g); err != nil {
				return err
			}
			resp = groupToResponse(*g, guard)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return &PolicyGroupOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-policy-group", Method: http.MethodPut, Path: "/v1/policy/groups/{name}",
		Summary: "Update a policy group's description or protected flag", Tags: tags,
	}, func(ctx context.Context, in *UpdatePolicyGroupInput) (*PolicyGroupOutput, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		var resp policyGroupResponse
		err = p.write(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			g, err := tx.GetPolicyGroup(ctx, in.Name)
			if err != nil {
				return err
			}
			if !isAdmin {
				if err := checkGroupWrite(guard, in.Name); err != nil {
					return err
				}
				if in.Body.Protected != nil && *in.Body.Protected != g.Protected {
					return forbiddenAdmin("cannot change the protected flag")
				}
			}
			if in.Body.Description != nil {
				g.Description = *in.Body.Description
			}
			if in.Body.Protected != nil {
				g.Protected = *in.Body.Protected
			}
			if err := tx.UpdatePolicyGroup(ctx, g); err != nil {
				return err
			}
			resp = groupToResponse(*g, guard)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return &PolicyGroupOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-policy-group", Method: http.MethodDelete, Path: "/v1/policy/groups/{name}",
		Summary: "Delete a policy group", Tags: tags, DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *PolicyGroupNameInput) (*struct{}, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		return nil, p.write(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			if !isAdmin {
				if err := checkGroupWrite(guard, in.Name); err != nil {
					return err
				}
			}
			return tx.DeletePolicyGroup(ctx, in.Name)
		})
	})

	huma.Register(api, huma.Operation{
		OperationID: "add-policy-group-member", Method: http.MethodPost, Path: "/v1/policy/groups/{name}/members",
		Summary: "Add a member to a policy group", Tags: tags,
	}, func(ctx context.Context, in *AddPolicyGroupMemberInput) (*PolicyGroupOutput, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		principal := strings.TrimSpace(in.Body.Principal)
		if err := policy.ValidateGroupMember(principal); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		var resp policyGroupResponse
		err = p.write(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			if !isAdmin {
				if err := checkGroupWrite(guard, in.Name); err != nil {
					return err
				}
			}
			if err := tx.AddPolicyGroupMember(ctx, in.Name, principal); err != nil {
				return err
			}
			g, err := tx.GetPolicyGroup(ctx, in.Name)
			if err != nil {
				return err
			}
			resp = groupToResponse(*g, guard)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return &PolicyGroupOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "remove-policy-group-member", Method: http.MethodDelete, Path: "/v1/policy/groups/{name}/members/{principal}",
		Summary: "Remove a member from a policy group", Tags: tags, DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *PolicyGroupMemberInput) (*struct{}, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		principal := strings.TrimSpace(in.Principal)
		if principal == "" {
			return nil, huma.Error400BadRequest("principal must not be empty")
		}
		return nil, p.write(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			if !isAdmin {
				if err := checkGroupWrite(guard, in.Name); err != nil {
					return err
				}
			}
			return tx.RemovePolicyGroupMember(ctx, in.Name, principal)
		})
	})

	// --- rules ---

	huma.Register(api, huma.Operation{
		OperationID: "list-policy-rules", Method: http.MethodGet, Path: "/v1/policy/rules",
		Summary: "List policy rules", Tags: tags,
	}, func(ctx context.Context, _ *struct{}) (*PolicyRuleListOutput, error) {
		if err := p.authorizeRead(ctx); err != nil {
			return nil, err
		}
		snap, err := p.currentSnapshot(ctx)
		if err != nil {
			return nil, err
		}
		out := []policyRuleResponse{}
		for _, r := range snap.Rules {
			out = append(out, ruleToResponse(r))
		}
		return &PolicyRuleListOutput{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-policy-rule", Method: http.MethodGet, Path: "/v1/policy/rules/{id}",
		Summary: "Get a policy rule", Tags: tags,
	}, func(ctx context.Context, in *IDPathInput) (*PolicyRuleOutput, error) {
		if err := p.authorizeRead(ctx); err != nil {
			return nil, err
		}
		if p.dbProvider() == nil {
			return nil, huma.Error404NotFound("policy rule not found: " + in.ID)
		}
		r, err := store.GetPolicyRule(ctx, in.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &PolicyRuleOutput{Body: ruleToResponse(*r)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "create-policy-rule", Method: http.MethodPost, Path: "/v1/policy/rules",
		Summary: "Create a policy rule", Tags: tags, DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *CreatePolicyRuleInput) (*PolicyRuleOutput, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		rule, err := normalizeRuleBody(in.Body)
		if err != nil {
			return nil, err
		}
		rule.ID = policy.NewRuleID()
		err = p.write(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			if !isAdmin {
				if needs, why := policy.RuleRequiresAdmin(rule.Capabilities); needs {
					return forbiddenAdmin(why)
				}
			}
			return tx.CreatePolicyRule(ctx, &rule)
		})
		if err != nil {
			return nil, err
		}
		return &PolicyRuleOutput{Body: ruleToResponse(rule)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-policy-rule", Method: http.MethodPut, Path: "/v1/policy/rules/{id}",
		Summary: "Replace a policy rule", Tags: tags,
	}, func(ctx context.Context, in *UpdatePolicyRuleInput) (*PolicyRuleOutput, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		rule, err := normalizeRuleBody(in.Body)
		if err != nil {
			return nil, err
		}
		err = p.write(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			existing, err := tx.GetPolicyRule(ctx, in.ID)
			if err != nil {
				return err
			}
			if !isAdmin {
				if needs, why := policy.RuleRequiresAdmin(existing.Capabilities); needs {
					return forbiddenAdmin("existing " + why)
				}
				if needs, why := policy.RuleRequiresAdmin(rule.Capabilities); needs {
					return forbiddenAdmin(why)
				}
			}
			rule.ID = existing.ID
			rule.CreatedAt = existing.CreatedAt
			return tx.UpdatePolicyRule(ctx, &rule)
		})
		if err != nil {
			return nil, err
		}
		return &PolicyRuleOutput{Body: ruleToResponse(rule)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-policy-rule", Method: http.MethodDelete, Path: "/v1/policy/rules/{id}",
		Summary: "Delete a policy rule", Tags: tags, DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *IDPathInput) (*struct{}, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		return nil, p.write(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			existing, err := tx.GetPolicyRule(ctx, in.ID)
			if err != nil {
				return err
			}
			if !isAdmin {
				if needs, why := policy.RuleRequiresAdmin(existing.Capabilities); needs {
					return forbiddenAdmin(why)
				}
			}
			return tx.DeletePolicyRule(ctx, in.ID)
		})
	})

	// --- import ---

	huma.Register(api, huma.Operation{
		OperationID: "import-policy", Method: http.MethodPost, Path: "/v1/policy/import",
		Summary: "Import a HuJSON permissions document into the DB policy", Tags: tags,
		Description: "Needs policy:manage, and policy:admin (403 otherwise, also for a dry run) when the import would add, change or remove a rule that grants policy:admin or *, or a protected group.",
	}, func(ctx context.Context, in *PolicyImportInput) (*PolicyImportOutput, error) {
		isAdmin, err := p.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		doc, err := policy.Parse([]byte(in.Body.Document))
		if err != nil {
			return nil, huma.Error400BadRequest("invalid policy document: " + err.Error())
		}
		var suite *policy.TestSuite
		if strings.TrimSpace(in.Body.Tests) != "" {
			if suite, err = policy.ParseTestSuite([]byte(in.Body.Tests)); err != nil {
				return nil, huma.Error400BadRequest("invalid tests document: " + err.Error())
			}
		}
		var resp policyImportResponse
		// plan works out what the import does to current and whether the
		// caller may do it.
		plan := func(current *domain.PolicySnapshot) (*policy.ImportReport, error) {
			rep := policy.PlanImport(doc, current, policy.ImportOptions{Replace: in.Body.Replace}, suite)
			if !isAdmin {
				if needs, why := policy.ImportRequiresAdmin(current, rep.Snapshot); needs {
					return nil, forbiddenAdmin(why)
				}
			}
			resp = importReportToResponse(rep, in.Body.DryRun)
			resp.Revision = current.Revision
			return rep, nil
		}
		if in.Body.DryRun {
			current, err := store.GetPolicySnapshot(ctx)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			if _, err := plan(current); err != nil {
				return nil, err
			}
			return &PolicyImportOutput{Body: resp}, nil
		}
		err = p.write(ctx, func(tx domain.GuardedTx, _ *policy.Guard) error {
			current, err := tx.GetPolicySnapshot(ctx)
			if err != nil {
				return err
			}
			rep, err := plan(current)
			if err != nil {
				return err
			}
			if !rep.OK() {
				return huma.NewError(http.StatusUnprocessableEntity,
					fmt.Sprintf("decision parity check failed (%d mismatches, %d test failures); nothing applied", len(rep.Mismatches), len(rep.TestFailures)))
			}
			resp.Revision, err = tx.ReplacePolicy(ctx, rep.Snapshot)
			return err
		})
		if err != nil {
			return nil, err
		}
		resp.Applied = true
		return &PolicyImportOutput{Body: resp}, nil
	})
}

func importReportToResponse(rep *policy.ImportReport, dryRun bool) policyImportResponse {
	resp := policyImportResponse{
		DryRun:         dryRun,
		Groups:         len(rep.Snapshot.Groups),
		Rules:          len(rep.Snapshot.Rules),
		CasesChecked:   rep.CasesChecked,
		Mismatches:     rep.Mismatches,
		TestFailures:   []string{},
		StructuralDiff: rep.StructuralDiff,
	}
	if resp.Mismatches == nil {
		resp.Mismatches = []policy.ParityMismatch{}
	}
	if resp.StructuralDiff == nil {
		resp.StructuralDiff = []string{}
	}
	for _, f := range rep.TestFailures {
		resp.TestFailures = append(resp.TestFailures, fmt.Sprintf("%s: got %s, want %s", f.Name, f.Got, f.Want))
	}
	return resp
}
