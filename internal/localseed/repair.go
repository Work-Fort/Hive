// SPDX-License-Identifier: Apache-2.0
package localseed

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// seededFlowKeyRe matches the names that build gives Flow's keys.
var seededFlowKeyRe = regexp.MustCompile(`^seed:` + flowUsername + `:[0-9]+$`)

// FlowReadRepair says what gives the seeded Flow identity team:read and
// directory:read in a database from before new seeds included them.
type FlowReadRepair struct {
	Principal string
	// Keys are Flow's active seeded keys.
	Keys []FlowReadKey
	// Rules are the policy rules that name Flow, directly or through a group.
	Rules []domain.PolicyRule
	// RuleAdds are the capabilities that the policy doesn't grant Flow yet.
	RuleAdds []string
	// UpdateRule is Flow's own rule with RuleAdds added, CreateRule a new
	// rule for Flow alone. Both are nil if the policy already grants them.
	UpdateRule, CreateRule *domain.PolicyRule
}

// FlowReadKey is one of Flow's active seeded keys.
type FlowReadKey struct {
	ID, Name string
	Scopes   []string
	// Adds are the capabilities that the key doesn't allow yet, and NewScopes
	// its scopes with them. Both are nil if it allows them all.
	Adds, NewScopes []string
}

// Satisfied reports whether there is nothing to change.
func (r *FlowReadRepair) Satisfied() bool { return r.change().Empty() }

func (r *FlowReadRepair) change() *domain.GrantChange {
	c := &domain.GrantChange{KeyScopes: map[string][]string{}, UpdateRule: r.UpdateRule, CreateRule: r.CreateRule}
	for _, k := range r.Keys {
		if k.NewScopes != nil {
			c.KeyScopes[k.ID] = k.NewScopes
		}
	}
	return c
}

// PreviewFlowRead returns the repair that ApplyFlowRead would make now.
func PreviewFlowRead(ctx context.Context, store domain.Store) (*FlowReadRepair, error) {
	if err := requireLocalMode(ctx, store); err != nil {
		return nil, err
	}
	snap, err := store.GetPolicySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := store.ListAPIKeys(ctx, flowUsername)
	if err != nil {
		return nil, err
	}
	return planFlowRead(snap, keys, time.Now())
}

// ApplyFlowRead makes the repair and returns it. It only adds
// flowReadCapabilities, and only for Flow. It is an error if Flow has no active seeded key or no longer
// has its admin rule, because an operator may have removed them on purpose.
func ApplyFlowRead(ctx context.Context, store domain.Store) (*FlowReadRepair, error) {
	if err := requireLocalMode(ctx, store); err != nil {
		return nil, err
	}
	var out *FlowReadRepair
	err := store.ChangePrincipalGrants(ctx, flowUsername, func(snap *domain.PolicySnapshot, keys []*domain.APIKey) (*domain.GrantChange, error) {
		var err error
		if out, err = planFlowRead(snap, keys, time.Now()); err != nil {
			return nil, err
		}
		return out.change(), nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func requireLocalMode(ctx context.Context, store Store) error {
	_, err := store.GetLocalMode(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return errors.New("this database was not set up by a local-mode seed")
	}
	return err
}

func planFlowRead(snap *domain.PolicySnapshot, keys []*domain.APIKey, now time.Time) (*FlowReadRepair, error) {
	out := &FlowReadRepair{Principal: flowUsername}
	for _, k := range keys {
		if k.Principal != flowUsername || !seededFlowKeyRe.MatchString(k.Name) || k.RevokedAt != nil ||
			k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
			continue
		}
		key := FlowReadKey{ID: k.ID, Name: k.Name, Scopes: k.Scopes}
		// A key without scopes is not limited; adding one would limit it.
		if len(k.Scopes) > 0 {
			key.Adds = missing(func(c string) bool { return hasCapability(k.Scopes, c) })
		}
		if key.Adds != nil {
			key.NewScopes = slices.Concat(k.Scopes, key.Adds)
		}
		out.Keys = append(out.Keys, key)
	}
	if len(out.Keys) == 0 {
		return nil, fmt.Errorf("%s has no active seeded API key (seed:%s:*); keys are never created or reactivated", flowUsername, flowUsername)
	}

	names := []string{flowUsername, policy.AgentPrincipalPrefix + flowUsername}
	isFlow := func(principal string) bool { return slices.Contains(names, principal) }
	refs := slices.Clone(names)
	for _, g := range snap.Groups {
		if slices.ContainsFunc(g.Members, isFlow) {
			refs = append(refs, "group:"+g.Name)
		}
	}
	admin, own := false, -1
	for _, r := range snap.Rules {
		if !slices.ContainsFunc(r.Principals, func(p string) bool { return slices.Contains(refs, p) }) {
			continue
		}
		out.Rules = append(out.Rules, r)
		if r.Team != "*" || !slices.Contains(r.Capabilities, "*") && !hasCapability(r.Capabilities, adminCapabilities[0]) {
			continue
		}
		admin = true
		// A rule with any other principal would give the reads to that too.
		if own < 0 && !slices.ContainsFunc(r.Principals, func(p string) bool { return !isFlow(p) }) {
			own = len(out.Rules) - 1
		}
	}
	if !admin {
		return nil, fmt.Errorf("no policy rule gives %s %s on every team, as the local-mode seed did; removed rules are not restored", flowUsername, adminCapabilities[0])
	}

	// As the daemon decides for a request with one of the keys.
	pol := policy.FromSnapshot(snap)
	out.RuleAdds = missing(func(c string) bool {
		return pol.CanWithAuthMethod(flowUsername, flowUsername, nil, "api_key", c, "", "")
	})
	if out.RuleAdds == nil {
		return out, nil
	}
	if own >= 0 {
		r := out.Rules[own]
		r.Capabilities = slices.Concat(r.Capabilities, out.RuleAdds)
		out.UpdateRule = &r
	} else {
		out.CreateRule = &domain.PolicyRule{
			ID: policy.NewRuleID(), Team: "*", Principals: []string{flowUsername}, Capabilities: out.RuleAdds,
			Description: "Flow reads the team and principal directories",
		}
	}
	return out, nil
}

// missing returns the flowReadCapabilities that has denies, or nil.
func missing(has func(string) bool) []string {
	var out []string
	for _, c := range flowReadCapabilities {
		if !has(c) {
			out = append(out, c)
		}
	}
	return out
}

func hasCapability(list []string, want string) bool {
	return slices.ContainsFunc(list, func(c string) bool { return policy.SameCapability(c, want) })
}
