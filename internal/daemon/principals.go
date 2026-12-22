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

// humanContext loads what a policy.Guard needs to know about humans: the
// observed OIDC principals and the reserved human names (the local-mode user
// and every user member of a team, by sub and username).
func (a *AuthzService) humanContext(ctx context.Context) ([]domain.OIDCPrincipal, []string, error) {
	principals, err := a.store.ListOIDCPrincipals(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list oidc principals: %w", err)
	}
	reserved := append([]string{}, a.reservedHumans...)
	if a.localWorkers != nil && a.localWorkers.HumanSub != "" {
		reserved = append(reserved, a.localWorkers.HumanSub)
	}
	dir, err := a.store.GetTeamDirectory(ctx)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, nil, fmt.Errorf("load team directory: %w", err)
	}
	if dir != nil {
		for _, t := range dir.Teams {
			for _, m := range t.Members {
				if m.Kind != domain.MemberKindUser {
					continue
				}
				reserved = append(reserved, m.Principal, m.Username)
			}
		}
	}
	return principals, reserved, nil
}

// PolicyGuard builds the two-tier boundary guard over snap, aware of the
// observed OIDC principals and reserved human names.
func (a *AuthzService) PolicyGuard(ctx context.Context, snap *domain.PolicySnapshot) (*policy.Guard, error) {
	principals, reserved, err := a.humanContext(ctx)
	if err != nil {
		return nil, err
	}
	return policy.NewGuardWithContext(snap, a.bootstrapAdmins, principals, reserved), nil
}

// currentPolicySnapshot returns the snapshot of the active policy: the DB
// snapshot, the file policy's, or an empty one without a provider.
func (a *AuthzService) currentPolicySnapshot(ctx context.Context) (*domain.PolicySnapshot, error) {
	switch prov := a.Provider().(type) {
	case *policy.DBProvider:
		return a.store.GetPolicySnapshot(ctx)
	case nil:
		return &domain.PolicySnapshot{}, nil
	default:
		return SnapshotFromPolicy(prov.Current()), nil
	}
}

// CurrentGuard builds PolicyGuard over the active policy.
func (a *AuthzService) CurrentGuard(ctx context.Context) (*policy.Guard, error) {
	snap, err := a.currentPolicySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return a.PolicyGuard(ctx, snap)
}

// authorizeNewAgentID keeps agent IDs out of the human and policy-syntax
// namespaces. Agent IDs are matched by bare policy principals, so an agent
// named like a human or an admin would inherit their grants:
//   - IDs with '*' or a principal prefix (group:, user:, agent:, oidc:) are
//     rejected (400);
//   - bootstrap admins and known humans are rejected for every caller (403);
//   - without policy:admin, privileged principals and principals named
//     directly by a policy rule or group are rejected (403).
//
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

func authorizeNewAgentID(ctx context.Context, authz *AuthzService, id string) error {
	if strings.Contains(id, "*") || policy.IsReservedPrincipalPrefix(id) {
		return huma.Error400BadRequest(fmt.Sprintf("agent id %q must not contain '*' or start with group:, user:, agent:, or oidc:", id))
	}
	if authz.IsBootstrapAdmin(id, id) {
		return huma.Error403Forbidden(fmt.Sprintf("agent id %q is a bootstrap admin", id))
	}
	guard, err := authz.CurrentGuard(ctx)
	if err != nil {
		return mapDomainErr(err)
	}
	if guard.IsKnownHuman(id) {
		return huma.Error403Forbidden(fmt.Sprintf("agent id %q names a human", id))
	}
	if !authz.PolicyActive() || authz.HasCapability(ctx, "policy:admin") {
		return nil
	}
	if guard.IsPrivilegedPrincipal(id) {
		return forbiddenAdmin(fmt.Sprintf("agent id %q is a privileged principal", id))
	}
	if guard.IsReferencedPrincipal(id) {
		return forbiddenAdmin(fmt.Sprintf("agent id %q is named by the policy", id))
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
