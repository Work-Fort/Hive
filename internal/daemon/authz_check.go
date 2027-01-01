// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// Capabilities of the Scope Device Bridge (#workfort#1746).
const (
	// CapDeviceUse is the capability of device checks. An owner's standing
	// allow-list is enough to use a device: no policy rule for it is needed.
	// Owner-lend and checks without a device do go by the policy, and an API
	// key with scopes needs it among them.
	CapDeviceUse = "device:use"
	// CapAuthzCheck lets a service ask POST /v1/authz/check on behalf of
	// another principal.
	CapAuthzCheck = "authz:check"
)

// Reasons returned by POST /v1/authz/check. They are stable values that
// callers may match on.
const (
	// ReasonOwner: the principal owns the device.
	ReasonOwner = "owner"
	// ReasonGrantedAgent: the owner's allow-list names the principal.
	ReasonGrantedAgent = "granted_agent"
	// ReasonGrantedTeam: the owner's allow-list names one of the principal's
	// teams.
	ReasonGrantedTeam = "granted_team"
	// ReasonOwnerLend: the principal is eligible for a loan by the owner (it
	// holds device:use). It says nothing about the owner's consent.
	ReasonOwnerLend = "owner_lend"
	// ReasonSessionAgent: the session grants of the request name the principal.
	ReasonSessionAgent = "session_agent"
	// ReasonSessionTeam: the session grants of the request name one of the
	// principal's teams.
	ReasonSessionTeam = "session_team"
	// ReasonNotGranted: the list that was checked (the owner's allow-list, or
	// the session grants) names neither the principal nor any of its teams.
	ReasonNotGranted = "not_granted"
	// ReasonPolicyAllows: the policy grants the capability.
	ReasonPolicyAllows = "policy_allows"
	// ReasonMissingCapability: the principal lacks the capability.
	ReasonMissingCapability = "missing_capability"
	// ReasonUnknownPrincipal: the principal names no known agent or user.
	ReasonUnknownPrincipal = "unknown_principal"
)

// Resource types of POST /v1/authz/check.
const (
	AuthzResourceDevice = "device"
	AuthzResourceTeam   = "team"
)

// AuthzCheckResource is what a check is about. Without one, a capability is
// checked globally.
type AuthzCheckResource struct {
	Type string
	// Device resources.
	Kind, Serial, Owner string
	// Team resources: team ID or name.
	Team string
}

// SessionDeviceGrants is the whole list of who may use a session-only device.
// The checking service keeps it; Hive never stores it.
type SessionDeviceGrants struct {
	// Canonical IDs, never names.
	AgentIDs, TeamIDs []string
}

// AuthzCheckRequest is a request of POST /v1/authz/check.
type AuthzCheckRequest struct {
	Capability string
	// Principal is "" for the caller itself, else an agent ID, an OIDC
	// subject, or either with an "agent:" / "user:" prefix.
	Principal string
	Resource  *AuthzCheckResource
	// OwnerLend asks whether the owner of the device may lend it to Principal
	// for one lease, without a standing grant. For services only.
	OwnerLend bool
	// SessionGrants, when not nil, is checked instead of the owner's stored
	// allow-list: an empty one denies everyone. For services only, and not
	// together with OwnerLend.
	SessionGrants *SessionDeviceGrants
}

// AuthzDecision is the answer of a check.
type AuthzDecision struct {
	Allowed bool
	Reason  string
}

// checkPrincipal is a principal resolved for a check.
type checkPrincipal struct {
	subject, username string
	groups            []string
	authMethod        string
	// scopes limit an API key caller checking itself (nil: unscoped).
	scopes []string
	// agent is set for agent principals.
	agent *domain.Agent
	// unknown: no agent and no user that Hive has seen.
	unknown bool
}

// memberKind is the kind of team membership the principal can have.
func (p *checkPrincipal) member() (domain.MemberKind, string) {
	if p.agent != nil {
		return domain.MemberKindAgent, p.agent.ID
	}
	return domain.MemberKindUser, p.subject
}

// CheckAuthz answers POST /v1/authz/check. It returns ErrPermissionDenied
// when the caller asks for another principal without authz:check, and
// ErrInvalidAuthzCheck for a malformed request.
func (a *AuthzService) CheckAuthz(ctx context.Context, req AuthzCheckRequest) (AuthzDecision, error) {
	serviceOnly := req.OwnerLend || req.SessionGrants != nil
	if req.Principal != "" || serviceOnly {
		if err := a.syncPolicy(ctx); err != nil {
			return AuthzDecision{}, err
		}
	}
	if serviceOnly {
		if err := a.authorizeCheckingService(ctx); err != nil {
			return AuthzDecision{}, err
		}
		if err := validateServiceCheck(ctx, req); err != nil {
			return AuthzDecision{}, err
		}
	}
	if !policy.IsKnownCapability(req.Capability) {
		return AuthzDecision{}, fmt.Errorf("%w: unknown capability %q", ErrInvalidAuthzCheck, req.Capability)
	}
	if err := validateCheckResource(req); err != nil {
		return AuthzDecision{}, err
	}

	var p *checkPrincipal
	if req.Principal == "" {
		var err error
		if p, err = a.callerPrincipal(ctx); err != nil {
			return AuthzDecision{}, err
		}
	} else {
		if err := a.AuthorizeREST(ctx, CapAuthzCheck, ""); err != nil {
			return AuthzDecision{}, err
		}
		var err error
		if p, err = a.namedPrincipal(ctx, req.Principal); err != nil {
			return AuthzDecision{}, err
		}
		if p == nil || serviceOnly && p.unknown {
			return AuthzDecision{Reason: ReasonUnknownPrincipal}, nil
		}
	}

	// An agent whose access is disabled holds nothing.
	if p.agent != nil && !p.agent.Access.Allowed() {
		return AuthzDecision{Reason: ReasonMissingCapability}, nil
	}

	if req.Resource != nil && req.Resource.Type == AuthzResourceDevice {
		if req.OwnerLend {
			return a.checkOwnerLend(ctx, p)
		}
		if req.SessionGrants != nil {
			return a.checkSessionGrants(ctx, p, req.SessionGrants)
		}
		return a.checkDevice(ctx, p, req.Resource)
	}

	targetTeamID := ""
	if req.Resource != nil && req.Resource.Type == AuthzResourceTeam {
		team, err := lookupTeamRef(ctx, a.store, req.Resource.Team)
		if err != nil {
			return AuthzDecision{}, err
		}
		targetTeamID = team.ID
	}
	ok, err := a.principalHolds(ctx, p, req.Capability, targetTeamID, false)
	if err != nil {
		return AuthzDecision{}, err
	}
	if !ok {
		return AuthzDecision{Reason: ReasonMissingCapability}, nil
	}
	return AuthzDecision{Allowed: true, Reason: ReasonPolicyAllows}, nil
}

// authorizeCheckingService requires a service with a global authz:check. A person
// or an agent is refused whatever it holds.
func (a *AuthzService) authorizeCheckingService(ctx context.Context) error {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return fmt.Errorf("%w: missing authenticated identity", domain.ErrPermissionDenied)
	}
	agent, err := a.callerAgent(ctx)
	if err != nil {
		return err
	}
	if agent == nil && id.AuthMethod == hiveauth.AuthMethodAPIKey {
		// The principal of an API key may be an agent's name.
		if agent, err = a.store.LookupAgentByName(ctx, id.CanonicalName()); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return fmt.Errorf("resolve caller agent: %w", err)
		}
	}
	if id.IsHuman() || agent != nil {
		return fmt.Errorf("%w: only a service may do this, not a person or an agent", domain.ErrPermissionDenied)
	}
	return a.AuthorizeREST(ctx, CapAuthzCheck, "")
}

// validateServiceCheck checks what an owner-lend and a session-grant check need
// beyond a device check.
func validateServiceCheck(ctx context.Context, req AuthzCheckRequest) error {
	field := "owner_lend"
	if req.SessionGrants != nil {
		if req.OwnerLend {
			return fmt.Errorf("%w: session_grants and owner_lend exclude each other", ErrInvalidAuthzCheck)
		}
		field = "session_grants"
		for _, id := range slices.Concat(req.SessionGrants.AgentIDs, req.SessionGrants.TeamIDs) {
			if id == "" || id != strings.TrimSpace(id) {
				return fmt.Errorf("%w: session_grants has an invalid ID %q", ErrInvalidAuthzCheck, id)
			}
		}
	}
	if req.Resource == nil || req.Resource.Type != AuthzResourceDevice {
		return fmt.Errorf("%w: %s needs a device resource", ErrInvalidAuthzCheck, field)
	}
	name := strings.TrimPrefix(strings.TrimPrefix(req.Principal, policy.AgentPrincipalPrefix), policy.UserPrincipalPrefix)
	id, _ := hiveauth.IdentityFromContext(ctx)
	if name == "" || name == id.Subject || name == id.CanonicalName() {
		return fmt.Errorf("%w: %s needs the principal that uses the device, not the caller", ErrInvalidAuthzCheck, field)
	}
	return nil
}

// checkOwnerLend answers for a loan by the owner: the policy must give the
// borrower device:use. It doesn't look at the owner's allow-list, and being the
// owner gives nothing.
func (a *AuthzService) checkOwnerLend(ctx context.Context, p *checkPrincipal) (AuthzDecision, error) {
	ok, err := a.principalHolds(ctx, p, CapDeviceUse, "", true)
	if err != nil {
		return AuthzDecision{}, err
	}
	if !ok {
		return AuthzDecision{Reason: ReasonMissingCapability}, nil
	}
	return AuthzDecision{Allowed: true, Reason: ReasonOwnerLend}, nil
}

// ErrInvalidAuthzCheck is returned for a malformed authz check.
var ErrInvalidAuthzCheck = errors.New("invalid authz check")

func validateCheckResource(req AuthzCheckRequest) error {
	r := req.Resource
	if r == nil {
		return nil
	}
	switch r.Type {
	case AuthzResourceDevice:
		if req.Capability != CapDeviceUse {
			return fmt.Errorf("%w: device resources take capability %s", ErrInvalidAuthzCheck, CapDeviceUse)
		}
		if err := (domain.DeviceRef{Owner: r.Owner, Kind: r.Kind, Serial: r.Serial}).Validate(); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidAuthzCheck, err)
		}
	case AuthzResourceTeam:
		if strings.TrimSpace(r.Team) == "" {
			return fmt.Errorf("%w: team resources need team", ErrInvalidAuthzCheck)
		}
	default:
		return fmt.Errorf("%w: unknown resource type %q", ErrInvalidAuthzCheck, r.Type)
	}
	return nil
}

// checkDevice allows the owner, and principals on the owner's allow-list (by
// agent ID or by one of their teams). The allow-list is the owner's explicit
// choice and is sufficient: no policy rule for device:use is needed. CheckAuthz
// has already refused disabled agents.
func (a *AuthzService) checkDevice(ctx context.Context, p *checkPrincipal, r *AuthzCheckResource) (AuthzDecision, error) {
	if p.subject != "" && p.subject == r.Owner {
		return AuthzDecision{Allowed: true, Reason: ReasonOwner}, nil
	}
	// The scopes of an API key still limit it.
	if !hasScopeOrUnscoped(p.scopes, CapDeviceUse) {
		return AuthzDecision{Reason: ReasonMissingCapability}, nil
	}
	grants, err := a.store.ListDeviceGrants(ctx, domain.DeviceRef{Owner: r.Owner, Kind: r.Kind, Serial: r.Serial})
	if err != nil {
		return AuthzDecision{}, fmt.Errorf("list device grants: %w", err)
	}
	var teamIDs []string
	for _, g := range grants {
		if p.agent != nil && g.AgentID == p.agent.ID {
			return AuthzDecision{Allowed: true, Reason: ReasonGrantedAgent}, nil
		}
		if g.TeamID != "" {
			teamIDs = append(teamIDs, g.TeamID)
		}
	}
	return a.checkTeams(ctx, p, teamIDs, ReasonGrantedTeam)
}

// checkSessionGrants allows the principals that g names, by agent ID or by one
// of their teams. Like the owner's allow-list, g is sufficient without a policy
// rule for device:use. Nothing else allows: neither the stored allow-list nor
// being the owner. CheckAuthz has already refused unknown principals and
// disabled agents.
func (a *AuthzService) checkSessionGrants(ctx context.Context, p *checkPrincipal, g *SessionDeviceGrants) (AuthzDecision, error) {
	if p.agent != nil && slices.Contains(g.AgentIDs, p.agent.ID) {
		return AuthzDecision{Allowed: true, Reason: ReasonSessionAgent}, nil
	}
	return a.checkTeams(ctx, p, g.TeamIDs, ReasonSessionTeam)
}

// checkTeams allows p with reason when it is a member of one of teamIDs.
func (a *AuthzService) checkTeams(ctx context.Context, p *checkPrincipal, teamIDs []string, reason string) (AuthzDecision, error) {
	denied := AuthzDecision{Reason: ReasonNotGranted}
	kind, principal := p.member()
	if principal == "" || len(teamIDs) == 0 {
		return denied, nil
	}
	memberships, err := a.store.ListTeamMemberships(ctx, kind, principal)
	if err != nil {
		return AuthzDecision{}, fmt.Errorf("list team memberships: %w", err)
	}
	member := make(map[string]struct{}, len(memberships))
	for _, m := range memberships {
		member[m.TeamID] = struct{}{}
	}
	for _, id := range teamIDs {
		if _, ok := member[id]; ok {
			return AuthzDecision{Allowed: true, Reason: reason}, nil
		}
	}
	return denied, nil
}

// principalHolds evaluates the policy for p. With ownTeam, the capability is
// checked on the principal's own team (so team: "self" and team globs apply
// like for the other team-scoped capabilities); else on targetTeamID ("" is
// global).
func (a *AuthzService) principalHolds(ctx context.Context, p *checkPrincipal, capability, targetTeamID string, ownTeam bool) (bool, error) {
	if !hasScopeOrUnscoped(p.scopes, capability) {
		return false, nil
	}
	if a.bootstrapAllows(p.subject, p.username, capability) {
		return true, nil
	}
	callerTeamID := ""
	if p.agent != nil {
		callerTeamID = p.agent.TeamID
	}
	if ownTeam {
		targetTeamID = callerTeamID
	}
	if a.policy == nil {
		// Legacy mode (tests only): the agent_permissions tables.
		if p.agent == nil {
			return false, nil
		}
		return a.store.HasPermission(ctx, p.agent.ID, capability, targetTeamID)
	}
	pol := a.policy.Current()
	if pol == nil {
		return false, nil
	}
	callerTeamName, err := a.resolveTeamName(ctx, callerTeamID)
	if err != nil {
		return false, err
	}
	targetTeamName, err := a.resolveTeamName(ctx, targetTeamID)
	if err != nil {
		return false, err
	}
	if pol.CanWithAuthMethod(p.subject, p.username, p.groups, p.authMethod, capability, targetTeamName, callerTeamName) {
		return true, nil
	}
	if !a.bundlesActive(ctx) {
		return false, nil
	}
	who := bundleWho{agent: p.agent}
	if p.authMethod == "oidc" {
		who.userSubject = p.subject
	} else {
		who.name = p.username
	}
	src, err := a.newBundleMatcher(ctx, who).matchTeamID(ctx, capability, targetTeamID)
	return src != nil, err
}

// callerPrincipal resolves the authenticated caller. OIDC callers are humans
// and never resolve to an agent.
func (a *AuthzService) callerPrincipal(ctx context.Context) (*checkPrincipal, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("%w: missing authenticated identity", domain.ErrPermissionDenied)
	}
	p := &checkPrincipal{
		subject: id.Subject, username: id.CanonicalName(), groups: id.Groups,
		authMethod: id.AuthMethod, scopes: id.Scopes,
	}
	agent, err := a.callerAgent(ctx)
	if err != nil {
		return nil, err
	}
	p.agent = agent
	return p, nil
}

// namedPrincipal resolves the principal of a check on someone's behalf: an
// agent ID, else an OIDC subject. "agent:" and "user:" prefixes force the
// kind. It returns nil for an unknown agent.
func (a *AuthzService) namedPrincipal(ctx context.Context, name string) (*checkPrincipal, error) {
	asAgent, asUser := true, true
	if t, ok := strings.CutPrefix(name, policy.AgentPrincipalPrefix); ok {
		name, asUser = t, false
	} else if t, ok := strings.CutPrefix(name, policy.UserPrincipalPrefix); ok {
		name, asAgent = t, false
	}
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: principal must not be empty", ErrInvalidAuthzCheck)
	}
	if asAgent {
		agent, err := a.store.GetAgent(ctx, name)
		switch {
		case err == nil:
			return &checkPrincipal{subject: agent.ID, username: agent.ID, authMethod: "mtls", agent: agent}, nil
		case !errors.Is(err, domain.ErrNotFound):
			return nil, fmt.Errorf("resolve principal agent: %w", err)
		case !asUser:
			return nil, nil
		}
	}
	p := &checkPrincipal{subject: name, authMethod: "oidc", unknown: true}
	known, err := a.store.ListOIDCPrincipals(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve principal user: %w", err)
	}
	for _, o := range known {
		if o.Subject == name {
			p.username, p.groups, p.unknown = o.Username, o.Groups, false
			break
		}
	}
	if p.unknown {
		// Somebody can be put in a team before their first sign-in.
		teams, err := a.store.ListTeamMemberships(ctx, domain.MemberKindUser, name)
		if err != nil {
			return nil, fmt.Errorf("resolve principal user: %w", err)
		}
		p.unknown = len(teams) == 0
	}
	return p, nil
}

// lookupTeamRef finds a live team by ID, else by name.
func lookupTeamRef(ctx context.Context, store domain.Store, ref string) (*domain.Team, error) {
	team, err := store.GetTeam(ctx, ref)
	if errors.Is(err, domain.ErrNotFound) {
		team, err = store.LookupTeamByName(ctx, ref)
	}
	return team, err
}
