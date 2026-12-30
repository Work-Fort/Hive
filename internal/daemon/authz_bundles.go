// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// Hive's own authorization applies Hive's central bundle assignments (and
// the bundles they name) in addition to its own rules (wi_79b2dae1). They are
// consulted only when the rules deny, since the two only add.

// bundleCacheTTL bounds how long a bundle change made outside this process
// (CLI, another instance) can take to apply. Writes through this daemon's
// REST API apply at once.
const bundleCacheTTL = 2 * time.Second

// bundleCache holds the bundles snapshot and reloads it when the bundles
// revision changes. It checks the revision at most once per ttl.
type bundleCache struct {
	store     bundleReader
	ttl       time.Duration
	mu        sync.Mutex
	snap      *policy.BundleSnapshot
	checkedAt time.Time
}

func newBundleCache(store bundleReader) *bundleCache {
	return &bundleCache{store: store, ttl: bundleCacheTTL}
}

// get returns the current snapshot. On a store error it applies no bundle
// grants (fails closed) and logs the error.
func (c *bundleCache) get(ctx context.Context) *policy.BundleSnapshot {
	if c == nil || c.store == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.snap != nil && time.Since(c.checkedAt) < c.ttl {
		return c.snap
	}
	snap, err := c.load(ctx)
	if err != nil {
		log.Warn("load policy bundles; applying no bundle grants", "err", err)
		c.snap, c.checkedAt = nil, time.Time{}
		return nil
	}
	c.snap, c.checkedAt = snap, time.Now()
	return snap
}

func (c *bundleCache) load(ctx context.Context) (*policy.BundleSnapshot, error) {
	rev, err := c.store.GetBundlesRevision(ctx)
	if err != nil {
		return nil, err
	}
	if c.snap != nil && c.snap.Revision == rev {
		return c.snap, nil
	}
	return loadBundleSnapshot(ctx, c.store)
}

// bundleReader is what loadBundleSnapshot needs of a store or a guarded write.
type bundleReader interface {
	GetBundlesRevision(ctx context.Context) (int64, error)
	ListPolicyBundles(ctx context.Context) ([]domain.PolicyBundle, error)
	ListBundleAssignments(ctx context.Context) ([]domain.BundleAssignment, error)
}

// loadBundleSnapshot reads the bundles and central assignments. The revision
// is read first, so a write in between leaves an older one, which the cache
// then reloads.
func loadBundleSnapshot(ctx context.Context, store bundleReader) (*policy.BundleSnapshot, error) {
	rev, err := store.GetBundlesRevision(ctx)
	if err != nil {
		return nil, err
	}
	bundles, err := store.ListPolicyBundles(ctx)
	if err != nil {
		return nil, err
	}
	assignments, err := store.ListBundleAssignments(ctx)
	if err != nil {
		return nil, err
	}
	return policy.NewBundleSnapshot(rev, bundles, assignments), nil
}

// invalidate makes the next get reload the snapshot.
func (c *bundleCache) invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.snap, c.checkedAt = nil, time.Time{}
	c.mu.Unlock()
}

// expire makes the next get compare the revision, whatever the ttl.
func (c *bundleCache) expire() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.checkedAt = time.Time{}
	c.mu.Unlock()
}

// syncPolicy makes the checks that follow use every rule and bundle that is
// committed now, also by another instance. Each one read by a service after an
// invalidation then has the change that the invalidation is about.
func (a *AuthzService) syncPolicy(ctx context.Context) error {
	if p, ok := a.policy.(*policy.DBProvider); ok {
		if err := p.Sync(ctx); err != nil {
			return err
		}
	}
	a.bundles.expire()
	return nil
}

// InvalidateBundles makes the next authorization check reload the shared
// bundles and central assignments.
func (a *AuthzService) InvalidateBundles() {
	a.bundles.invalidate()
}

// bundlesActive reports whether any central assignment exists, so callers
// can skip resolving the caller when none does.
func (a *AuthzService) bundlesActive(ctx context.Context) bool {
	if a.policy == nil {
		return false
	}
	snap := a.bundles.get(ctx)
	return snap != nil && len(snap.Assignments) > 0
}

// bundleWho is the caller of a check against central assignments.
type bundleWho struct {
	// agent is the registered agent the caller is, or nil.
	agent *domain.Agent
	// name is the caller's principal name when it is not a human (an
	// unregistered API key principal); agent-name targets match it.
	name string
	// userSubject is the OIDC sub of a human caller (team memberships).
	userSubject string
	// callerTeam overrides the agent's primary team ("self" scopes).
	callerTeam *policy.TeamRef
}

// whoFromContext describes the authenticated REST caller.
func (a *AuthzService) whoFromContext(ctx context.Context, fallbackAgentID string) (bundleWho, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if ok && id.AuthMethod == "oidc" {
		return bundleWho{userSubject: id.Subject}, nil
	}
	name := fallbackAgentID
	if ok && id.CanonicalName() != "" {
		name = id.CanonicalName()
	}
	return a.whoForAgentName(ctx, name, fallbackAgentID)
}

// whoForAgentName resolves a non-human principal name (or fallback) to its
// agent, if registered.
func (a *AuthzService) whoForAgentName(ctx context.Context, name, fallback string) (bundleWho, error) {
	w := bundleWho{name: name}
	for _, n := range []string{name, fallback} {
		if n == "" {
			continue
		}
		agent, err := a.reads.GetAgent(ctx, n)
		if err == nil {
			w.agent = agent
			return w, nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return bundleWho{}, fmt.Errorf("resolve caller agent %q: %w", n, err)
		}
	}
	return w, nil
}

// teamRef returns the scope reference of a team ID; nil when teamID is
// empty or the team does not exist (only "*" scopes then admit it).
func (a *AuthzService) teamRef(ctx context.Context, teamID string) (*policy.TeamRef, error) {
	if teamID == "" {
		return nil, nil
	}
	team, err := a.reads.GetTeam(ctx, teamID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve team %q: %w", teamID, err)
	}
	return &policy.TeamRef{ID: team.ID, Slug: team.Slug}, nil
}

// bundleCaller builds what central assignments may target for w, looking up
// team memberships and roles only when some assignment targets them.
func (a *AuthzService) bundleCaller(ctx context.Context, snap *policy.BundleSnapshot, w bundleWho) (policy.BundleCaller, error) {
	var c policy.BundleCaller
	if w.name != "" {
		c.Names = append(c.Names, w.name)
	}
	if w.agent != nil {
		c.Names = append(c.Names, w.agent.ID, w.agent.Name)
	}
	c.Team = w.callerTeam
	if c.Team == nil && w.agent != nil {
		ref, err := a.teamRef(ctx, w.agent.TeamID)
		if err != nil {
			return c, err
		}
		c.Team = ref
	}
	wantTeams, wantRoles := snap.Targets()
	if wantTeams {
		kind, principal := domain.MemberKindUser, w.userSubject
		if w.agent != nil {
			kind, principal = domain.MemberKindAgent, w.agent.ID
		}
		if principal != "" {
			members, err := a.reads.ListTeamMemberships(ctx, kind, principal)
			if err != nil {
				return c, fmt.Errorf("list team memberships: %w", err)
			}
			for _, m := range members {
				ref, err := a.teamRef(ctx, m.TeamID)
				if err != nil {
					return c, err
				}
				if ref != nil && ref.Slug != "" {
					c.TeamSlugs = append(c.TeamSlugs, ref.Slug)
				}
			}
		}
	}
	if wantRoles && w.agent != nil {
		roles, err := a.reads.GetAgentRoles(ctx, w.agent.ID)
		if err != nil {
			return c, fmt.Errorf("list agent roles: %w", err)
		}
		for _, ar := range roles {
			role, err := a.reads.GetRole(ctx, ar.RoleID)
			if errors.Is(err, domain.ErrNotFound) {
				continue
			}
			if err != nil {
				return c, fmt.Errorf("resolve role %q: %w", ar.RoleID, err)
			}
			c.Roles = append(c.Roles, role.Name)
		}
	}
	return c, nil
}

// bundleMatcher evaluates central assignments for one caller, resolving the
// caller at most once across several capabilities.
type bundleMatcher struct {
	a      *AuthzService
	snap   *policy.BundleSnapshot
	who    bundleWho
	caller *policy.BundleCaller
}

func (a *AuthzService) newBundleMatcher(ctx context.Context, who bundleWho) *bundleMatcher {
	if a.policy == nil {
		return &bundleMatcher{a: a}
	}
	return &bundleMatcher{a: a, snap: a.bundles.get(ctx), who: who}
}

// match returns the source that gives the caller capability on target, or
// nil.
func (m *bundleMatcher) match(ctx context.Context, capability string, target *policy.TeamRef) (*policy.BundleSource, error) {
	if m == nil || m.snap == nil || len(m.snap.Assignments) == 0 {
		return nil, nil
	}
	if m.caller == nil {
		c, err := m.a.bundleCaller(ctx, m.snap, m.who)
		if err != nil {
			return nil, err
		}
		m.caller = &c
	}
	return policy.MatchBundles(m.snap, *m.caller, capability, target), nil
}

// matchTeamID is match with the target given as a team ID ("" = global).
func (m *bundleMatcher) matchTeamID(ctx context.Context, capability, teamID string) (*policy.BundleSource, error) {
	if m == nil || m.snap == nil || len(m.snap.Assignments) == 0 {
		return nil, nil
	}
	target, err := m.a.teamRef(ctx, teamID)
	if err != nil {
		return nil, err
	}
	return m.match(ctx, capability, target)
}

// EvaluateBundles dry-runs Hive's central assignments for POST
// /v1/policy/evaluate. team and callerTeam are team names ("" = global and
// the agent's primary team). authMethod "oidc" describes a human; any other
// value an agent, else (when unset and no agent has the name) both.
func (a *AuthzService) EvaluateBundles(ctx context.Context, subject, username, authMethod, capability, team, callerTeam string) (*policy.BundleSource, error) {
	var who bundleWho
	if authMethod == "oidc" {
		who.userSubject = subject
	} else {
		var err error
		if who, err = a.whoForAgentName(ctx, username, subject); err != nil {
			return nil, err
		}
		if who.agent == nil && authMethod == "" {
			who.userSubject = subject
		}
	}
	target, err := a.teamRefByName(ctx, team)
	if err != nil {
		return nil, err
	}
	if callerTeam != "" {
		if who.callerTeam, err = a.teamRefByName(ctx, callerTeam); err != nil {
			return nil, err
		}
	}
	return a.newBundleMatcher(ctx, who).match(ctx, capability, target)
}

func (a *AuthzService) teamRefByName(ctx context.Context, name string) (*policy.TeamRef, error) {
	if name == "" {
		return nil, nil
	}
	team, err := a.store.LookupTeamByName(ctx, name)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve team %q: %w", name, err)
	}
	return &policy.TeamRef{ID: team.ID, Slug: team.Slug}, nil
}
