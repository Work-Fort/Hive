// SPDX-License-Identifier: GPL-3.0-or-later
package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"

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
// handlers. When a HuJSON policy reloader is configured, the policy file is the
// sole authorization authority (for both REST and MCP). When no policy file is
// configured, AuthzService falls back to the database RBAC tables for MCP tools.
type AuthzService struct {
	store  domain.Store
	policy *policy.Reloader
}

// NewAuthzService creates an AuthzService backed by the database RBAC store.
func NewAuthzService(store domain.Store) *AuthzService {
	return &AuthzService{store: store}
}

// NewAuthzServiceWithPolicy creates an AuthzService using pol as the sole
// authorization authority when pol is non-nil.
func NewAuthzServiceWithPolicy(store domain.Store, pol *policy.Reloader) *AuthzService {
	return &AuthzService{store: store, policy: pol}
}

// PolicyActive reports whether a HuJSON policy file governs authorization.
func (a *AuthzService) PolicyActive() bool {
	return a.policy != nil
}

func hasScopeOrUnscoped(scopes []string, capability string) bool {
	if len(scopes) == 0 {
		return true
	}
	return slices.Contains(scopes, capability)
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
	if !hasScopeOrUnscoped(callerScopes(ctx), permName) {
		return fmt.Errorf("%w: api key scope excludes %s", domain.ErrPermissionDenied, permName)
	}
	if a.policy != nil {
		pol := a.policy.Current()
		if pol == nil {
			return fmt.Errorf("%w: no active policy loaded", domain.ErrPermissionDenied)
		}
		subj, user, groups, callerTeamName, err := a.resolveCaller(ctx, agentID)
		if err != nil {
			return err
		}
		targetTeamName := callerTeamName
		if scopeTeamID != "" {
			targetTeamName, err = a.resolveTeamName(ctx, scopeTeamID)
			if err != nil {
				return err
			}
		}
		if !pol.Can(subj, user, groups, permName, targetTeamName, callerTeamName) {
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
	pol := a.policy.Current()
	if pol == nil {
		return fmt.Errorf("%w: no active policy loaded", domain.ErrPermissionDenied)
	}
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return fmt.Errorf("%w: missing authenticated identity", domain.ErrPermissionDenied)
	}
	subj, user, groups, callerTeamName, err := a.resolveCaller(ctx, id.CanonicalName())
	if err != nil {
		return err
	}
	targetTeamName, err := a.resolveTeamName(ctx, targetTeamID)
	if err != nil {
		return err
	}
	for _, capName := range capabilities {
		if hasScopeOrUnscoped(id.Scopes, capName) && pol.Can(subj, user, groups, capName, targetTeamName, callerTeamName) {
			return nil
		}
	}
	return fmt.Errorf("%w: principal %s lacks %v", domain.ErrPermissionDenied, user, capabilities)
}

// AuthorizeRESTReadRole authorizes reading role definitions/documents over REST.
// If the caller is a registered agent on a team, it checks role:read against the
// caller's own team (so team: "self" rules apply). Otherwise it checks globally.
func (a *AuthzService) AuthorizeRESTReadRole(ctx context.Context) error {
	if !hasScopeOrUnscoped(callerScopes(ctx), "role:read") {
		return fmt.Errorf("%w: api key scope excludes role:read", domain.ErrPermissionDenied)
	}
	if a.policy == nil {
		return nil
	}
	pol := a.policy.Current()
	if pol == nil {
		return fmt.Errorf("%w: no active policy loaded", domain.ErrPermissionDenied)
	}
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return fmt.Errorf("%w: missing authenticated identity", domain.ErrPermissionDenied)
	}
	subj, user, groups, callerTeamName, err := a.resolveCaller(ctx, id.CanonicalName())
	if err != nil {
		return err
	}
	if !pol.Can(subj, user, groups, "role:read", callerTeamName, callerTeamName) {
		return fmt.Errorf("%w: principal %s lacks role:read", domain.ErrPermissionDenied, user)
	}
	return nil
}

func (a *AuthzService) resolveCaller(ctx context.Context, fallbackAgentID string) (subject, username string, groups []string, callerTeamName string, err error) {
	if id, ok := hiveauth.IdentityFromContext(ctx); ok {
		subject = id.Subject
		username = id.CanonicalName()
		groups = id.Groups
	} else {
		subject = fallbackAgentID
		username = fallbackAgentID
	}

	lookupID := username
	if lookupID == "" {
		lookupID = fallbackAgentID
	}
	if lookupID == "" {
		return subject, username, groups, "", nil
	}

	agent, err := a.store.GetAgent(ctx, lookupID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) && fallbackAgentID != "" && fallbackAgentID != lookupID {
			agent, err = a.store.GetAgent(ctx, fallbackAgentID)
		}
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return subject, username, groups, "", nil
			}
			return "", "", nil, "", fmt.Errorf("resolve caller agent %q: %w", lookupID, err)
		}
	}

	if agent.TeamID == "" {
		return subject, username, groups, "", nil
	}
	callerTeamName, err = a.resolveTeamName(ctx, agent.TeamID)
	if err != nil {
		return "", "", nil, "", err
	}
	return subject, username, groups, callerTeamName, nil
}

func (a *AuthzService) resolveTeamName(ctx context.Context, teamID string) (string, error) {
	if teamID == "" {
		return "", nil
	}
	team, err := a.store.GetTeam(ctx, teamID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("resolve team %q: %w", teamID, err)
	}
	return team.Name, nil
}
