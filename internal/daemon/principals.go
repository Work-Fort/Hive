// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// oidcObserveInterval is how long an unchanged OIDC principal is not written
// again.
const oidcObserveInterval = time.Minute

// oidcObserver records the humans that authenticate with OIDC tokens (see
// domain.OIDCPrincipal), writing a principal when it is new or changed and
// at most once per oidcObserveInterval otherwise.
type oidcObserver struct {
	store domain.OIDCPrincipalStore
	now   func() time.Time

	mu      sync.Mutex
	written map[string]oidcObservation // by subject
}

type oidcObservation struct {
	key string // username + display name + sorted groups
	at  time.Time
}

func newOIDCObserver(store domain.OIDCPrincipalStore) *oidcObserver {
	return &oidcObserver{store: store, now: time.Now, written: map[string]oidcObservation{}}
}

func sortedUnique(in []string) []string {
	set := map[string]struct{}{}
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			set[s] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Observe is an auth.MiddlewareOptions.OnOIDCAuthenticated hook. Store errors
// are logged and never fail the request.
func (o *oidcObserver) Observe(ctx context.Context, id hiveauth.Identity) {
	if o == nil || o.store == nil || id.AuthMethod != "oidc" || id.Subject == "" {
		return
	}
	groups := sortedUnique(id.Groups)
	key := id.Username + "\x00" + id.Name + "\x00" + strings.Join(groups, "\x00")
	now := o.now()

	o.mu.Lock()
	last, ok := o.written[id.Subject]
	if ok && last.key == key && now.Sub(last.at) < oidcObserveInterval {
		o.mu.Unlock()
		return
	}
	// Claim the slot so concurrent requests do not write the same row.
	o.written[id.Subject] = oidcObservation{key: key, at: now}
	o.mu.Unlock()

	err := o.store.UpsertOIDCPrincipal(context.WithoutCancel(ctx), &domain.OIDCPrincipal{
		Subject: id.Subject, Username: id.Username, DisplayName: id.Name, Groups: groups, LastSeenAt: now,
	})
	if err != nil {
		log.Warn("record oidc principal", "subject", id.Subject, "err", err)
		o.mu.Lock()
		if cur, ok := o.written[id.Subject]; ok && cur.key == key && cur.at.Equal(now) {
			delete(o.written, id.Subject)
		}
		o.mu.Unlock()
	}
}

// PolicyGuard builds the two-tier boundary guard over snap. It knows the
// observed OIDC principals, the reserved human names (the local-mode user and
// every user member of a team, by sub and username) and Hive's central bundle
// assignments with the agents and humans they reach. It reads the store, not
// the bundle cache, so a store error refuses the request instead of hiding
// admins.
func (a *AuthzService) PolicyGuard(ctx context.Context, snap *domain.PolicySnapshot) (*policy.Guard, error) {
	return a.policyGuardFrom(ctx, a.store, snap)
}

// policyGuardFrom is PolicyGuard over what r reads.
func (a *AuthzService) policyGuardFrom(ctx context.Context, r domain.GuardReader, snap *domain.PolicySnapshot) (*policy.Guard, error) {
	principals, err := r.ListOIDCPrincipals(ctx)
	if err != nil {
		return nil, fmt.Errorf("list oidc principals: %w", err)
	}
	dir, err := r.GetTeamDirectory(ctx)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("load team directory: %w", err)
	}
	if dir == nil {
		dir = &domain.TeamDirectory{}
	}
	reserved := append([]string{}, a.reservedHumans...)
	if a.localWorkers != nil && a.localWorkers.HumanSub != "" {
		reserved = append(reserved, a.localWorkers.HumanSub)
	}
	for _, t := range dir.Teams {
		for _, m := range t.Members {
			if m.Kind == domain.MemberKindUser {
				reserved = append(reserved, m.Principal, m.Username)
			}
		}
	}
	guard := policy.NewGuardWithContext(snap, a.bootstrapAdmins, principals, reserved)

	bundles, err := loadBundleSnapshot(ctx, r)
	if err != nil {
		return nil, fmt.Errorf("load policy bundles: %w", err)
	}
	subjects, err := guardSubjects(ctx, r, dir)
	if err != nil {
		return nil, err
	}
	return guard.WithBundles(bundles, a.bundleRules, subjects), nil
}

// guardSubjects lists every agent, and every human who is a member of a team
// in dir, with the teams and roles that central assignments may target.
func guardSubjects(ctx context.Context, r domain.GuardReader, dir *domain.TeamDirectory) ([]policy.GuardSubject, error) {
	agents, err := r.ListAgents(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	holders, err := r.ListRoleHolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("list role holders: %w", err)
	}
	roles := map[string][]string{} // by agent name, which is unique
	for role, names := range holders {
		for _, name := range names {
			roles[name] = append(roles[name], role)
		}
	}
	teams := map[string][]string{} // by member kind and principal
	usernames := map[string]string{}
	for _, t := range dir.Teams {
		for _, m := range t.Members {
			key := string(m.Kind) + ":" + m.Principal
			teams[key] = append(teams[key], t.Slug)
			if m.Kind == domain.MemberKindUser {
				usernames[m.Principal] = m.Username
			}
		}
	}
	out := make([]policy.GuardSubject, 0, len(agents)+len(usernames))
	for _, ag := range agents {
		out = append(out, policy.GuardSubject{
			ID: ag.ID, Name: ag.Name, Roles: roles[ag.Name], TeamSlugs: teams[string(domain.MemberKindAgent)+":"+ag.ID],
		})
	}
	for sub, username := range usernames {
		out = append(out, policy.GuardSubject{
			Human: true, ID: sub, Name: username, TeamSlugs: teams[string(domain.MemberKindUser)+":"+sub],
		})
	}
	return out, nil
}

// currentPolicySnapshot returns the snapshot of the active policy: the DB
// snapshot, the file policy's, or an empty one without a provider.
func (a *AuthzService) currentPolicySnapshot(ctx context.Context, r domain.GuardReader) (*domain.PolicySnapshot, error) {
	switch prov := a.Provider().(type) {
	case *policy.DBProvider:
		return r.GetPolicySnapshot(ctx)
	case nil:
		return &domain.PolicySnapshot{}, nil
	default:
		return SnapshotFromPolicy(prov.Current()), nil
	}
}

// CurrentGuard builds PolicyGuard over the active policy.
func (a *AuthzService) CurrentGuard(ctx context.Context) (*policy.Guard, error) {
	return a.currentGuardFrom(ctx, a.store)
}

// currentGuardFrom is CurrentGuard over what r reads.
func (a *AuthzService) currentGuardFrom(ctx context.Context, r domain.GuardReader) (*policy.Guard, error) {
	snap, err := a.currentPolicySnapshot(ctx, r)
	if err != nil {
		return nil, err
	}
	return a.policyGuardFrom(ctx, r, snap)
}

// agentIDFormat is what new agent IDs must match: Flow and Sharkfin use the
// ID in hold targets ("agent:<id>"), which allow only these characters.
var agentIDFormat = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// checkNewAgentIDFormat refuses new agent IDs that agentIDFormat does not
// match. Existing agents are not checked.
func checkNewAgentIDFormat(id string) error {
	if !agentIDFormat.MatchString(id) {
		return huma.Error422UnprocessableEntity("agent id must be 1 to 128 characters of letters, digits, '.', '_' and '-'")
	}
	return nil
}

// authorizeNewAgentID keeps agent IDs out of the human and policy-syntax
// namespaces. Agent IDs are matched by bare policy principals, so an agent
// named like a human or an admin would inherit their grants:
//   - IDs with '*' or a principal prefix (group:, user:, agent:, oidc:) are
//     rejected (400);
//   - bootstrap admins and known humans are rejected for every caller (403);
//   - without policy:admin, super-admins are rejected (403);
//   - without policy:manage too, principals named directly by a policy rule, a
//     group or a central bundle assignment are rejected (403).
//
// It decides nothing for a write: that takes validateNewAgentID and, in the
// write's transaction, checkNewAgentID.
func authorizeNewAgentID(ctx context.Context, authz *AuthzService, id string) error {
	if err := validateNewAgentID(authz, id); err != nil {
		return err
	}
	guard, err := authz.CurrentGuard(ctx)
	if err != nil {
		return mapDomainErr(err)
	}
	return checkNewAgentID(guard, authz.newAgentCaller(ctx), id)
}

// validateNewAgentID is the part of authorizeNewAgentID that depends only on
// the configuration.
func validateNewAgentID(authz *AuthzService, id string) error {
	if strings.Contains(id, "*") || policy.IsReservedPrincipalPrefix(id) {
		return huma.Error400BadRequest(fmt.Sprintf("agent id %q must not contain '*' or start with group:, user:, agent:, or oidc:", id))
	}
	if authz.nodes.Reserved(id) {
		return huma.Error403Forbidden(fmt.Sprintf("agent id %q is reserved for node enrollment", id))
	}
	if authz.IsBootstrapAdmin(id, id) {
		return huma.Error403Forbidden(fmt.Sprintf("agent id %q is a bootstrap admin", id))
	}
	return nil
}

// newAgentCaller is what decides which agent IDs a caller may create.
type newAgentCaller struct {
	// delegated: the guard limits the caller (isDelegated).
	delegated bool
	// manager: the caller holds policy:manage.
	manager bool
}

// newAgentCaller may read the store, so call it before a guarded write.
func (a *AuthzService) newAgentCaller(ctx context.Context) newAgentCaller {
	return newAgentCaller{delegated: a.isDelegated(ctx), manager: a.HasCapability(ctx, "policy:manage")}
}

// checkNewAgentID is the part of authorizeNewAgentID that depends on the
// policy and the people Hive knows.
func checkNewAgentID(guard *policy.Guard, caller newAgentCaller, id string) error {
	if guard.IsKnownHuman(id) {
		return huma.Error403Forbidden(fmt.Sprintf("agent id %q names a human", id))
	}
	if !caller.delegated {
		return nil
	}
	if guard.IsPrivilegedPrincipal(id) {
		return forbiddenAdmin(fmt.Sprintf("agent id %q is a privileged principal", id))
	}
	if !caller.manager && guard.IsReferencedPrincipal(id) {
		return huma.Error403Forbidden(fmt.Sprintf("requires policy:manage: agent id %q is named by the policy", id))
	}
	return nil
}

// agentExistsFor returns an auth.MiddlewareOptions.AgentExists hook over
// store, or nil without one.
func agentExistsFor(store domain.Store) func(ctx context.Context, name string) (bool, error) {
	if store == nil {
		return nil
	}
	return func(ctx context.Context, name string) (bool, error) {
		if name == "" {
			return false, nil
		}
		_, err := store.GetAgent(ctx, name)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, domain.ErrNotFound):
			return false, nil
		default:
			return false, err
		}
	}
}

// agentAccessDeniedFor returns an auth.MiddlewareOptions.AgentAccessDenied hook
// over store, or nil without one.
func agentAccessDeniedFor(store domain.Store) func(ctx context.Context, id string, orName bool) (bool, error) {
	if store == nil {
		return nil
	}
	return store.AgentAccessDenied
}
