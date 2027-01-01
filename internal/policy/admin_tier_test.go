// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// futureCapability stands for one that a later Hive adds: no rule, bundle or
// list of this package names it.
const futureCapability = "zz-future:frobnicate"

func addFutureCapability(t *testing.T) {
	t.Helper()
	KnownCapabilities[futureCapability] = struct{}{}
	t.Cleanup(func() { delete(KnownCapabilities, futureCapability) })
}

// Admins of the whole Fort hold every capability of their tier, whether or not
// their rule or bundle lists it, and nobody else becomes an admin.
func TestPolicyManageImpliesAllNonSuperAdminCapabilities(t *testing.T) {
	addFutureCapability(t)
	manage := func(c string) bool { return c != "policy:admin" && !IsExplicitOnlyCapability(c) }
	admin := func(c string) bool { return !IsExplicitOnlyCapability(c) }
	only := func(names ...string) func(string) bool {
		return func(c string) bool { return containsString(names, c) }
	}
	none := only()

	check := func(t *testing.T, holds func(c string, target *TeamRef) bool, global, onA, onB func(string) bool) {
		t.Helper()
		for c := range KnownCapabilities {
			for _, name := range []string{c, "hive:" + c} {
				for _, on := range []struct {
					target *TeamRef
					want   func(string) bool
				}{{nil, global}, {teamA, onA}, {teamB, onB}} {
					if got := holds(name, on.target); got != on.want(c) {
						t.Errorf("%s on %v = %v, want %v", name, on.target, got, on.want(c))
					}
				}
			}
		}
		if holds("zz-unknown:read", nil) || holds("*", nil) {
			t.Error("gives an unknown capability")
		}
	}

	t.Run("rules", func(t *testing.T) {
		for name, c := range map[string]struct {
			team, capability  string
			global, onA, onB  func(string) bool
			wantPrivilegedBot bool
		}{
			"manage":              {"*", "policy:manage", manage, manage, manage, false},
			"manage alias":        {"*", "hive:policy:manage", manage, manage, manage, false},
			"admin":               {"*", "policy:admin", admin, admin, admin, true},
			"admin alias":         {"*", "hive:policy:admin", admin, admin, admin, true},
			"star":                {"*", "*", admin, admin, admin, true},
			"manage on a team":    {"alpha", "policy:manage", none, only("policy:manage"), none, false},
			"manage on self":      {"self", "policy:manage", none, only("policy:manage"), none, false},
			"manage on a glob":    {"a*", "policy:manage", none, only("policy:manage"), none, false},
			"admin on a team":     {"alpha", "policy:admin", none, only("policy:admin"), none, true},
			"an ordinary one":     {"*", "agent:manage", only("agent:manage"), only("agent:manage"), only("agent:manage"), false},
			"reading the policy":  {"*", "policy:read", only("policy:read"), only("policy:read"), only("policy:read"), false},
			"reading a directory": {"*", "directory:read", only("directory:read"), only("directory:read"), only("directory:read"), false},
		} {
			t.Run(name, func(t *testing.T) {
				pol := &Policy{Hive: []Rule{{Team: c.team, Principals: []string{"bot"}, Capabilities: []string{c.capability}}}}
				slug := func(r *TeamRef) string {
					if r == nil {
						return ""
					}
					return r.Slug
				}
				check(t, func(capability string, target *TeamRef) bool {
					if pol.Can("other", "other", nil, capability, slug(target), "alpha") {
						t.Errorf("another principal holds %s", capability)
					}
					return pol.Can("bot", "bot", nil, capability, slug(target), "alpha")
				}, c.global, c.onA, c.onB)

				guard := NewGuard(&domain.PolicySnapshot{Rules: []domain.PolicyRule{{Team: c.team, Principals: []string{"bot"}, Capabilities: []string{c.capability}}}}, nil)
				if got := guard.IsPrivilegedPrincipal("bot"); got != c.wantPrivilegedBot {
					t.Errorf("super-admin = %v, want %v", got, c.wantPrivilegedBot)
				}
			})
		}
	})

	t.Run("bundles", func(t *testing.T) {
		for name, c := range map[string]struct {
			permission        string
			grant, assignment map[string]string
			want              func(string) bool
			wantPrivilegedBot bool
		}{
			"manage":                  {"hive:policy:manage", nil, nil, manage, false},
			"manage of every service": {"*:policy:manage", nil, nil, manage, false},
			"manage, team *":          {"hive:policy:manage", team("*"), team("*"), manage, false},
			"admin":                   {"hive:policy:admin", nil, nil, admin, true},
			"admin of every service":  {"*:policy:admin", nil, nil, admin, true},
			"manage granted on self":  {"hive:policy:manage", team("self"), nil, none, false},
			"manage granted on alpha": {"hive:policy:manage", team("team:alpha"), nil, none, false},
			"manage granted on team:*": {
				"hive:policy:manage", team("team:*"), nil, none, false},
			"manage assigned on self":  {"hive:policy:manage", nil, team("self"), none, false},
			"manage assigned on alpha": {"hive:policy:manage", nil, team("team:alpha"), none, false},
			"admin assigned on alpha":  {"hive:policy:admin", nil, team("team:alpha"), none, false},
			"another scope key":        {"hive:policy:manage", map[string]string{"repo": "*"}, nil, none, false},
			"another service":          {"flow:policy:manage", nil, nil, none, false},
		} {
			t.Run(name, func(t *testing.T) {
				snap := snapWith([]domain.PolicyBundle{bundle("b", grant(c.permission, c.grant))},
					domain.BundleAssignment{ID: "1", Bundle: "b", Target: "bot", Scope: c.assignment})
				check(t, func(capability string, target *TeamRef) bool {
					return MatchBundles(snap, BundleCaller{Names: []string{"bot"}, Team: teamA}, capability, target) != nil
				}, c.want, c.want, c.want)

				guard := NewGuard(&domain.PolicySnapshot{}, nil).WithBundles(snap, defaultRules(t), nil)
				if got := guard.IsPrivilegedPrincipal("bot"); got != c.wantPrivilegedBot {
					t.Errorf("super-admin = %v, want %v", got, c.wantPrivilegedBot)
				}
			})
		}
	})

	// A wildcard resource isn't an admin grant.
	t.Run("wildcard bundles", func(t *testing.T) {
		for _, permission := range []string{"*:*:manage", "hive:*:manage", "*:*:admin", "*:*:read"} {
			snap := snapWith([]domain.PolicyBundle{bundle("b", grant(permission, nil))}, domain.BundleAssignment{ID: "1", Bundle: "b", Target: "bot"})
			for _, c := range []string{"policy:manage", "policy:admin", "agent:manage", "role:lock", "directory:read", futureCapability} {
				if MatchBundles(snap, BundleCaller{Names: []string{"bot"}}, c, nil) != nil {
					t.Errorf("%s gives %s", permission, c)
				}
			}
		}
	})
}
