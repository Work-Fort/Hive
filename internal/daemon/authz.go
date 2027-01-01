// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// PermCheck describes a single permission requirement for authorization.
type PermCheck struct {
	// Name is the permission name (e.g., "task:read", "memory:write").
	Name string
	// ScopeTeamID limits the permission to a specific team.
	// Empty string means the check accepts either a global grant or a
	// grant scoped to the agent's own team.
	ScopeTeamID string
}

// AuthzService provides high-level authorization methods for both REST and MCP
// handlers. When a policy provider is configured (always in the daemon: the
// DB-backed policy by default, or a deprecated --policy-file), the policy is
// the sole authorization authority for both REST and MCP with default deny.
// Without a provider (tests only), REST only enforces API key scopes and MCP
// falls back to the legacy agent_permissions tables.
type AuthzService struct {
	store domain.Store
	// reads is where a check looks up the caller and the target: the store, or
	// the transaction of a guarded write (see within).
	reads           authzReads
	policy          policy.Provider
	bootstrapAdmins map[string]struct{}
	localWorkers    *domain.LocalMode
	nodes           *hiveauth.NodeDirectory
	// reservedHumans are names only humans may use (e.g. the local user).
	reservedHumans []string
	// bundles caches the shared bundles and Hive's central assignments,
	// which add to the policy's rules.
	bundles *bundleCache
	// bundleRules says which bundles are privileged.
	bundleRules *policy.BundleRules
}

// authzReads is what the checks of REST capabilities read.
type authzReads interface {
	GetAgent(ctx context.Context, id string) (*domain.Agent, error)
	GetTeam(ctx context.Context, id string) (*domain.Team, error)
	GetRole(ctx context.Context, id string) (*domain.Role, error)
	GetAgentRoles(ctx context.Context, agentID string) ([]domain.AgentRole, error)
	ListTeamMemberships(ctx context.Context, kind domain.MemberKind, principal string) ([]domain.TeamMember, error)
}

// AuthzOptions configures NewAuthzServiceWithOptions.
type AuthzOptions struct {
	// Provider supplies the active policy (nil = legacy mode).
	Provider policy.Provider
	// BootstrapAdmins are immutable super-admin principals (--bootstrap-admin).
	BootstrapAdmins []string
	// LocalWorkers enables API keys for local workers that are not registered
	// as agents yet. Set in local mode only.
	LocalWorkers *domain.LocalMode
	// ReservedHumans are human names (OIDC subs or usernames) that agents
	// and API keys may never take, such as the local-mode user.
	ReservedHumans []string
	// Nodes reserves the names of nodes' enrollment certificates. Agents may
	// never take one.
	Nodes *hiveauth.NodeDirectory
	// BundleRules marks shared bundles privileged (nil = Hive's defaults).
	BundleRules *policy.BundleRules
}

// NewAuthzService creates an AuthzService in legacy mode (no policy provider).
func NewAuthzService(store domain.Store) *AuthzService {
	return &AuthzService{store: store, reads: store, bundleRules: bundleRulesOrDefault(nil)}
}

// NewAuthzServiceWithPolicy creates an AuthzService using pol as the sole
// authorization authority when pol is non-nil.
func NewAuthzServiceWithPolicy(store domain.Store, pol policy.Provider) *AuthzService {
	return NewAuthzServiceWithOptions(store, AuthzOptions{Provider: pol})
}

// NewAuthzServiceWithOptions creates an AuthzService from opts.
func NewAuthzServiceWithOptions(store domain.Store, opts AuthzOptions) *AuthzService {
	return &AuthzService{
		store:           store,
		reads:           store,
		policy:          normalizeProvider(opts.Provider),
		bootstrapAdmins: BootstrapAdminSet(opts.BootstrapAdmins),
		localWorkers:    opts.LocalWorkers,
		nodes:           opts.Nodes,
		reservedHumans:  opts.ReservedHumans,
		bundles:         newBundleCache(store),
		bundleRules:     bundleRulesOrDefault(opts.BundleRules),
	}
}

var localWorkerSuffixRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// isLocalWorker reports whether principal names a local worker, which is
// registered as an agent together with its first API key.
func (a *AuthzService) isLocalWorker(principal string) bool {
	if a.localWorkers == nil || a.localWorkers.WorkerPrefix == "" {
		return false
	}
	suffix, ok := strings.CutPrefix(principal, a.localWorkers.WorkerPrefix)
	return ok && localWorkerSuffixRe.MatchString(suffix)
}

// BootstrapAdminSet normalizes a list of bootstrap admin principals.
func BootstrapAdminSet(list []string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, item := range list {
		for _, part := range strings.Split(item, ",") {
			if p := strings.TrimSpace(part); p != "" {
				set[p] = struct{}{}
			}
		}
	}
	return set
}

// normalizeProvider converts typed-nil providers into a nil interface.
func normalizeProvider(p policy.Provider) policy.Provider {
	switch v := p.(type) {
	case nil:
		return nil
	case *policy.Reloader:
		if v == nil {
			return nil
		}
	case *policy.DBProvider:
		if v == nil {
			return nil
		}
	}
	return p
}

// PolicyActive reports whether a policy provider governs authorization.
func (a *AuthzService) PolicyActive() bool {
	return a.policy != nil
}

// Provider returns the configured policy provider (nil in legacy mode).
func (a *AuthzService) Provider() policy.Provider {
	return a.policy
}

// BootstrapAdmins returns the bootstrap admin set (do not mutate).
func (a *AuthzService) BootstrapAdmins() map[string]struct{} {
	return a.bootstrapAdmins
}

// IsBootstrapAdmin reports whether subject or username is a bootstrap admin.
func (a *AuthzService) IsBootstrapAdmin(subject, username string) bool {
	if len(a.bootstrapAdmins) == 0 {
		return false
	}
	if subject != "" {
		if _, ok := a.bootstrapAdmins[subject]; ok {
			return true
		}
	}
	if username != "" {
		if _, ok := a.bootstrapAdmins[username]; ok {
			return true
		}
	}
	return false
}

// bootstrapAllows reports whether a bootstrap admin may exercise capability.
func (a *AuthzService) bootstrapAllows(subject, username, capability string) bool {
	if !policy.IsKnownCapability(capability) || policy.IsExplicitOnlyCapability(capability) {
		return false
	}
	return a.IsBootstrapAdmin(subject, username)
}

// HasCapability reports whether the authenticated REST caller holds
// capability globally (bootstrap admins always do; API key scopes apply).
// In legacy mode (no provider) it returns true when scopes allow it.
func (a *AuthzService) HasCapability(ctx context.Context, capability string) bool {
	// The caller may still be allowed without it, so this is no denial.
	if a.authorizeRESTAny(ctx, "", capability) != nil {
		recordProbe(ctx, capability)
		return false
	}
	return true
}

// ReadsFullDirectory reports whether the REST caller holds directory:read on
// every team. A caller without it still reads its own part of the directory,
// so this is no denial.
func (a *AuthzService) ReadsFullDirectory(ctx context.Context) (bool, error) {
	err := a.authorizeRESTAny(ctx, "", capDirectoryRead)
	if errors.Is(err, domain.ErrPermissionDenied) {
		recordProbe(ctx, capDirectoryRead)
		return false, nil
	}
	return err == nil, err
}

// hasScopeOrUnscoped reports whether the scopes of an API key (none: no limit)
// let it use capability. An admin scope lets it use what its tier includes, and
// "*" what policy:admin does.
func hasScopeOrUnscoped(scopes []string, capability string) bool {
	if len(scopes) == 0 {
		return true
	}
	return slices.ContainsFunc(scopes, func(s string) bool {
		if s == "*" {
			s = "policy:admin"
		}
		return policy.SameCapability(s, capability) || policy.AdminTierCovers(s, capability)
	})
}

func callerScopes(ctx context.Context) []string {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return nil
	}
	return id.Scopes
}

// CheckPermission verifies that agentID holds permName, either globally
// or scoped to scopeTeamID. Returns nil on success, domain.ErrPermissionDenied
// on failure. Store errors are propagated unwrapped.
func (a *AuthzService) CheckPermission(ctx context.Context, agentID, permName, scopeTeamID string) error {
	err := a.checkPermission(ctx, agentID, permName, scopeTeamID)
	recordDenial(ctx, err, permName)
	return err
}

// checkAnyPermission is CheckPermission for a caller who needs only one of
// permNames.
func (a *AuthzService) checkAnyPermission(ctx context.Context, agentID, scopeTeamID string, permNames ...string) error {
	var denied error
	for _, name := range permNames {
		err := a.checkPermission(ctx, agentID, name, scopeTeamID)
		if err == nil || !errors.Is(err, domain.ErrPermissionDenied) {
			return err
		}
		if denied == nil {
			denied = err
		}
	}
	recordDenial(ctx, denied, permNames[0])
	return denied
}

func (a *AuthzService) checkPermission(ctx context.Context, agentID, permName, scopeTeamID string) error {
	if !hasScopeOrUnscoped(callerScopes(ctx), permName) {
		return fmt.Errorf("%w: api key scope excludes %s", domain.ErrPermissionDenied, permName)
	}
	if a.policy != nil {
		subj, user, groups, method, callerTeamName, err := a.resolveCaller(ctx, agentID)
		if err != nil {
			return err
		}
		if a.bootstrapAllows(subj, user, permName) {
			return nil
		}
		pol := a.policy.Current()
		if pol == nil {
			return fmt.Errorf("%w: no active policy loaded", domain.ErrPermissionDenied)
		}
		targetTeamName := callerTeamName
		if scopeTeamID != "" {
			targetTeamName, err = a.resolveTeamName(ctx, scopeTeamID)
			if err != nil {
				return err
			}
		}
		if pol.CanWithAuthMethod(subj, user, groups, method, permName, targetTeamName, callerTeamName) {
			return nil
		}
		if !a.bundlesActive(ctx) {
			return fmt.Errorf("%w: principal %s lacks %s", domain.ErrPermissionDenied, user, permName)
		}
		who, err := a.whoFromContext(ctx, agentID)
		if err != nil {
			return err
		}
		targetTeamID := scopeTeamID
		if targetTeamID == "" && who.agent != nil {
			targetTeamID = who.agent.TeamID
		}
		src, err := a.newBundleMatcher(ctx, who).matchTeamID(ctx, permName, targetTeamID)
		if err != nil {
			return err
		}
		if src == nil {
			return fmt.Errorf("%w: principal %s lacks %s", domain.ErrPermissionDenied, user, permName)
		}
		return nil
	}

	ok, err := a.store.HasPermission(ctx, agentID, permName, scopeTeamID)
	if err != nil {
		return fmt.Errorf("check permission %s for agent %s: %w", permName, agentID, err)
	}
	if !ok {
		return fmt.Errorf("%w: agent %s lacks %s", domain.ErrPermissionDenied, agentID, permName)
	}
	return nil
}

// RequireAny checks that the agent holds ALL of the listed permissions.
// The name is "RequireAny" in the sense that each PermCheck is evaluated
// independently (a global grant OR a scoped grant satisfies it), but ALL
// checks in the slice must pass. This handles compound requirements like
// get_provisioning needing both role:read AND memory:read.
//
// Returns nil if all checks pass. Returns domain.ErrPermissionDenied
// wrapping the first failing check on denial.
func (a *AuthzService) RequireAny(ctx context.Context, agentID string, perms ...PermCheck) error {
	for _, p := range perms {
		if err := a.CheckPermission(ctx, agentID, p.Name, p.ScopeTeamID); err != nil {
			return err
		}
	}
	return nil
}

// ResolveAgentTeam looks up the agent and returns their team ID.
// This is used by tool handlers that need to scope permission checks
// to the agent's own team (e.g., task tools).
func (a *AuthzService) ResolveAgentTeam(ctx context.Context, agentID string) (string, error) {
	agent, err := a.store.GetAgent(ctx, agentID)
	if err != nil {
		return "", fmt.Errorf("resolve agent team: %w", err)
	}
	return agent.TeamID, nil
}

// CheckTeamPermission is a convenience that resolves the agent's team and
// then checks if the agent holds the named permission scoped to that team
// (or globally). This is the common pattern for task tools.
func (a *AuthzService) CheckTeamPermission(ctx context.Context, agentID, permName string) (string, error) {
	teamID, err := a.ResolveAgentTeam(ctx, agentID)
	if err != nil {
		return "", err
	}
	if err := a.CheckPermission(ctx, agentID, permName, teamID); err != nil {
		return "", err
	}
	return teamID, nil
}

// AuthorizeREST enforces capability on targetTeamID (empty for global
// operations) for REST callers when a policy file is active. Returns nil
// immediately when no policy file is configured.
func (a *AuthzService) AuthorizeREST(ctx context.Context, capability, targetTeamID string) error {
	return a.AuthorizeRESTAny(ctx, targetTeamID, capability)
}

// AuthorizeRESTAny succeeds if the REST caller holds any of capabilities on
// targetTeamID when a policy file is active (and intersecting any API key scopes).
func (a *AuthzService) AuthorizeRESTAny(ctx context.Context, targetTeamID string, capabilities ...string) error {
	err := a.authorizeRESTAny(ctx, targetTeamID, capabilities...)
	if len(capabilities) > 0 {
		recordDenial(ctx, err, capabilities[0])
	}
	return err
}

func (a *AuthzService) authorizeRESTAny(ctx context.Context, targetTeamID string, capabilities ...string) error {
	scopes := callerScopes(ctx)
	if a.policy == nil {
		if len(scopes) == 0 {
			return nil
		}
		for _, capName := range capabilities {
			if hasScopeOrUnscoped(scopes, capName) {
				return nil
			}
		}
		return fmt.Errorf("%w: api key scope excludes %v", domain.ErrPermissionDenied, capabilities)
	}
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return fmt.Errorf("%w: missing authenticated identity", domain.ErrPermissionDenied)
	}
	for _, capName := range capabilities {
		if hasScopeOrUnscoped(id.Scopes, capName) && a.bootstrapAllows(id.Subject, id.CanonicalName(), capName) {
			return nil
		}
	}
	pol := a.policy.Current()
	if pol == nil {
		return fmt.Errorf("%w: no active policy loaded", domain.ErrPermissionDenied)
	}
	subj, user, groups, method, callerTeamName, err := a.resolveCaller(ctx, id.CanonicalName())
	if err != nil {
		return err
	}
	targetTeamName, err := a.resolveTeamName(ctx, targetTeamID)
	if err != nil {
		return err
	}
	for _, capName := range capabilities {
		if hasScopeOrUnscoped(id.Scopes, capName) && pol.CanWithAuthMethod(subj, user, groups, method, capName, targetTeamName, callerTeamName) {
			return nil
		}
	}
	if !a.bundlesActive(ctx) {
		return fmt.Errorf("%w: principal %s lacks %v", domain.ErrPermissionDenied, user, capabilities)
	}
	who, err := a.whoFromContext(ctx, "")
	if err != nil {
		return err
	}
	target, err := a.teamRef(ctx, targetTeamID)
	if err != nil {
		return err
	}
	m := a.newBundleMatcher(ctx, who)
	for _, capName := range capabilities {
		if !hasScopeOrUnscoped(id.Scopes, capName) {
			continue
		}
		src, err := m.match(ctx, capName, target)
		if err != nil {
			return err
		}
		if src != nil {
			return nil
		}
	}
	return fmt.Errorf("%w: principal %s lacks %v", domain.ErrPermissionDenied, user, capabilities)
}

// AuthorizeRESTReadRole authorizes reading role definitions/documents over REST.
// If the caller is a registered agent on a team, it checks role:read against the
// caller's own team (so team: "self" rules apply). Otherwise it checks globally.
func (a *AuthzService) AuthorizeRESTReadRole(ctx context.Context) error {
	err := a.authorizeRESTReadRole(ctx)
	recordDenial(ctx, err, "role:read")
	return err
}

func (a *AuthzService) authorizeRESTReadRole(ctx context.Context) error {
	if !hasScopeOrUnscoped(callerScopes(ctx), "role:read") {
		return fmt.Errorf("%w: api key scope excludes role:read", domain.ErrPermissionDenied)
	}
	if a.policy == nil {
		return nil
	}
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return fmt.Errorf("%w: missing authenticated identity", domain.ErrPermissionDenied)
	}
	if a.bootstrapAllows(id.Subject, id.CanonicalName(), "role:read") {
		return nil
	}
	pol := a.policy.Current()
	if pol == nil {
		return fmt.Errorf("%w: no active policy loaded", domain.ErrPermissionDenied)
	}
	subj, user, groups, method, callerTeamName, err := a.resolveCaller(ctx, id.CanonicalName())
	if err != nil {
		return err
	}
	if pol.CanWithAuthMethod(subj, user, groups, method, "role:read", callerTeamName, callerTeamName) {
		return nil
	}
	if !a.bundlesActive(ctx) {
		return fmt.Errorf("%w: principal %s lacks role:read", domain.ErrPermissionDenied, user)
	}
	who, err := a.whoFromContext(ctx, "")
	if err != nil {
		return err
	}
	ownTeamID := ""
	if who.agent != nil {
		ownTeamID = who.agent.TeamID
	}
	src, err := a.newBundleMatcher(ctx, who).matchTeamID(ctx, "role:read", ownTeamID)
	if err != nil {
		return err
	}
	if src == nil {
		return fmt.Errorf("%w: principal %s lacks role:read", domain.ErrPermissionDenied, user)
	}
	return nil
}

// resolveCaller returns the caller's policy identity and, when the caller is
// a registered agent on a team, that team's name. OIDC callers are humans:
// they are never resolved as agents, so an agent row with a human's name
// cannot lend that human its team.
func (a *AuthzService) resolveCaller(ctx context.Context, fallbackAgentID string) (subject, username string, groups []string, authMethod, callerTeamName string, err error) {
	id, haveID := hiveauth.IdentityFromContext(ctx)
	if haveID {
		subject = id.Subject
		username = id.CanonicalName()
		groups = id.Groups
		authMethod = id.AuthMethod
	} else {
		subject = fallbackAgentID
		username = fallbackAgentID
	}
	if haveID && id.AuthMethod == "oidc" {
		return subject, username, groups, authMethod, "", nil
	}

	lookupID := username
	if lookupID == "" {
		lookupID = fallbackAgentID
	}
	if lookupID == "" {
		return subject, username, groups, authMethod, "", nil
	}

	agent, err := a.reads.GetAgent(ctx, lookupID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) && fallbackAgentID != "" && fallbackAgentID != lookupID {
			agent, err = a.reads.GetAgent(ctx, fallbackAgentID)
		}
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return subject, username, groups, authMethod, "", nil
			}
			return "", "", nil, "", "", fmt.Errorf("resolve caller agent %q: %w", lookupID, err)
		}
	}

	if agent.TeamID == "" {
		return subject, username, groups, authMethod, "", nil
	}
	callerTeamName, err = a.resolveTeamName(ctx, agent.TeamID)
	if err != nil {
		return "", "", nil, "", "", err
	}
	return subject, username, groups, authMethod, callerTeamName, nil
}

func (a *AuthzService) resolveTeamName(ctx context.Context, teamID string) (string, error) {
	if teamID == "" {
		return "", nil
	}
	team, err := a.reads.GetTeam(ctx, teamID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("resolve team %q: %w", teamID, err)
	}
	return team.Name, nil
}

// AuthorizeTeamMemoryRead allows members of teamID and holders of team:read or
// team:manage on it. Membership of a scoped API key needs memory:read.
func (a *AuthzService) AuthorizeTeamMemoryRead(ctx context.Context, teamID string) error {
	denied := a.AuthorizeRESTAny(ctx, teamID, "team:read", "team:manage")
	if !errors.Is(denied, domain.ErrPermissionDenied) || !hasScopeOrUnscoped(callerScopes(ctx), "memory:read") {
		return denied
	}
	member, err := a.isTeamMember(ctx, teamID)
	if err != nil {
		return err
	}
	if !member {
		return denied
	}
	return nil
}

// AuthorizeTeamMemoryWrite requires team:memory:write or team:manage on teamID.
func (a *AuthzService) AuthorizeTeamMemoryWrite(ctx context.Context, teamID string) error {
	return a.AuthorizeRESTAny(ctx, teamID, "team:memory:write", "team:manage")
}

// isTeamMember reports whether the REST caller is an effective member of
// teamID, as an agent or as an OIDC user.
func (a *AuthzService) isTeamMember(ctx context.Context, teamID string) (bool, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return false, nil
	}
	isMember := func(kind domain.MemberKind, principal string) (bool, error) {
		teams, err := a.store.ListTeamMemberships(ctx, kind, principal)
		return slices.ContainsFunc(teams, func(m domain.TeamMember) bool { return m.TeamID == teamID }), err
	}
	// User principals are OIDC subs; other methods' subjects are not. OIDC
	// callers are humans and never count as an agent of the same name.
	if id.AuthMethod == "oidc" {
		if id.Subject == "" {
			return false, nil
		}
		return isMember(domain.MemberKindUser, id.Subject)
	}
	agent, err := a.store.GetAgent(ctx, id.CanonicalName())
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("resolve caller agent: %w", err)
	}
	return isMember(domain.MemberKindAgent, agent.ID)
}

// callerAgent returns the registered agent the REST caller authenticates as,
// or nil when the caller is not one. OIDC callers are humans, never agents.
func (a *AuthzService) callerAgent(ctx context.Context) (*domain.Agent, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || id.AuthMethod == "oidc" {
		return nil, nil
	}
	agent, err := a.store.GetAgent(ctx, id.CanonicalName())
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve caller agent: %w", err)
	}
	return agent, nil
}

// isProjectAgent reports whether the REST caller is an agent of project p.
func (a *AuthzService) isProjectAgent(ctx context.Context, p *domain.Project) (bool, error) {
	agent, err := a.callerAgent(ctx)
	if err != nil || agent == nil {
		return false, err
	}
	return agent.Project == p.Name, nil
}

// AuthorizeProjectMemoryRead allows whoever may read the memory of the
// project's team, and the project's own agents. Agents need memory:read in a
// scoped API key.
func (a *AuthzService) AuthorizeProjectMemoryRead(ctx context.Context, p *domain.Project) error {
	denied := a.AuthorizeTeamMemoryRead(ctx, p.TeamID)
	if !errors.Is(denied, domain.ErrPermissionDenied) || !hasScopeOrUnscoped(callerScopes(ctx), "memory:read") {
		return denied
	}
	ok, err := a.isProjectAgent(ctx, p)
	if err != nil {
		return err
	}
	if !ok {
		return denied
	}
	return nil
}

// AuthorizeProjectMemoryWrite allows the project's own agents (memory:write in
// a scoped API key) and holders of agent:manage on the project's team.
func (a *AuthzService) AuthorizeProjectMemoryWrite(ctx context.Context, p *domain.Project) error {
	denied := a.AuthorizeREST(ctx, "agent:manage", p.TeamID)
	if !errors.Is(denied, domain.ErrPermissionDenied) || !hasScopeOrUnscoped(callerScopes(ctx), "memory:write") {
		return denied
	}
	ok, err := a.isProjectAgent(ctx, p)
	if err != nil {
		return err
	}
	if !ok {
		return denied
	}
	return nil
}

// AuthorizeProjectRead allows reading a project's details to whoever may read
// its memory and to agent:read or agent:manage holders on its team.
func (a *AuthzService) AuthorizeProjectRead(ctx context.Context, p *domain.Project) error {
	denied := a.AuthorizeRESTAny(ctx, p.TeamID, "agent:read", "agent:manage")
	if !errors.Is(denied, domain.ErrPermissionDenied) {
		return denied
	}
	if err := a.AuthorizeProjectMemoryRead(ctx, p); err == nil {
		return nil
	} else if !errors.Is(err, domain.ErrPermissionDenied) {
		return err
	}
	return denied
}

// AuthorizeExplicit requires that a policy rule names both the caller (or one
// of its groups) and capability, an explicit-only one, for the team. Wildcards,
// bundles and bootstrap admins never pass.
func (a *AuthzService) AuthorizeExplicit(ctx context.Context, capability, teamID string) error {
	p, err := a.explicitCaller(ctx, capability)
	if err != nil {
		return err
	}
	return explicitGrant(ctx, a.store, a.policy.Current(), p, capability, teamID)
}

func missingExplicit(capability string) error {
	return fmt.Errorf("%w: missing %s", domain.ErrPermissionDenied, capability)
}

// explicitCaller returns the caller if anything can give it capability, an
// explicit-only one. explicitGrant then decides.
func (a *AuthzService) explicitCaller(ctx context.Context, capability string) (*checkPrincipal, error) {
	p, err := a.callerPrincipal(ctx)
	if err != nil {
		return nil, err
	}
	if a.policy == nil || !policy.IsExplicitOnlyCapability(capability) || !hasScopeOrUnscoped(p.scopes, capability) {
		return nil, missingExplicit(capability)
	}
	return p, nil
}

// explicitGrant requires that pol gives p the capability on the team. All else
// that it depends on is read from r, so it also works in a guarded write.
func explicitGrant(ctx context.Context, r domain.GuardReader, pol *policy.Policy, p *checkPrincipal, capability, teamID string) error {
	teamName := func(id string) (string, error) {
		if id == "" {
			return "", nil
		}
		t, err := r.GetTeam(ctx, id)
		if errors.Is(err, domain.ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("resolve team %q: %w", id, err)
		}
		return t.Name, nil
	}
	target, err := teamName(teamID)
	if err != nil {
		return err
	}
	if pol == nil || target == "" {
		return missingExplicit(capability)
	}
	own := ""
	if p.agent != nil {
		agent, err := r.GetAgent(ctx, p.agent.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return missingExplicit(capability)
		}
		if err != nil {
			return fmt.Errorf("resolve caller: %w", err)
		}
		if own, err = teamName(agent.TeamID); err != nil {
			return err
		}
	}
	if !pol.CanWithAuthMethod(p.subject, p.username, p.groups, p.authMethod, capability, target, own) {
		return missingExplicit(capability)
	}
	return nil
}
