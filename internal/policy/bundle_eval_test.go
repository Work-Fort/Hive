// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func snapWith(bundles []domain.PolicyBundle, assignments ...domain.BundleAssignment) *BundleSnapshot {
	return NewBundleSnapshot(1, bundles, assignments)
}

func bundle(name string, grants ...domain.BundleGrant) domain.PolicyBundle {
	return domain.PolicyBundle{Name: name, Grants: grants}
}

func grant(perm string, scope map[string]string) domain.BundleGrant {
	return domain.BundleGrant{Permission: perm, Scope: scope}
}

var (
	teamA = &TeamRef{ID: "team_a", Slug: "alpha"}
	teamB = &TeamRef{ID: "team_b", Slug: "beta"}
)

func TestMatchBundlesTeamAssignment(t *testing.T) {
	snap := snapWith(
		[]domain.PolicyBundle{bundle("memory-writer", grant("hive:team:memory:write", nil))},
		domain.BundleAssignment{ID: "a1", Bundle: "memory-writer", Target: "team:alpha"},
	)
	member := BundleCaller{Names: []string{"bot"}, TeamSlugs: []string{"alpha"}}
	src := MatchBundles(snap, member, "team:memory:write", teamB)
	if src == nil {
		t.Fatal("team member should get team:memory:write from the team assignment")
	}
	if src.Assignment != "hive:a1" || src.Bundle != "memory-writer" || src.MatchedPrincipal != "team:alpha" {
		t.Fatalf("source = %+v", src)
	}
	if MatchBundles(snap, BundleCaller{Names: []string{"bot"}, TeamSlugs: []string{"beta"}}, "team:memory:write", teamB) != nil {
		t.Fatal("non-member must not get the grant")
	}
	if MatchBundles(snap, member, "team:manage", teamB) != nil {
		t.Fatal("grant must not cover other capabilities")
	}
}

func TestMatchBundlesRoleAndAgentAssignment(t *testing.T) {
	snap := snapWith(
		[]domain.PolicyBundle{bundle("reader", grant("hive:role:read", nil))},
		domain.BundleAssignment{ID: "r1", Bundle: "reader", Target: "role:reviewer"},
		domain.BundleAssignment{ID: "g1", Bundle: "reader", Target: "solo-bot"},
	)
	if src := MatchBundles(snap, BundleCaller{Roles: []string{"reviewer"}}, "role:read", nil); src == nil || src.Assignment != "hive:r1" {
		t.Fatalf("role holder: got %+v", src)
	}
	if MatchBundles(snap, BundleCaller{Roles: []string{"writer"}}, "role:read", nil) != nil {
		t.Fatal("holder of another role must not get the grant")
	}
	if src := MatchBundles(snap, BundleCaller{Names: []string{"solo-bot"}}, "role:read", nil); src == nil || src.Assignment != "hive:g1" {
		t.Fatalf("agent target: got %+v", src)
	}
	// A "role:" or "team:" name is never an agent name.
	if MatchBundles(snap, BundleCaller{Names: []string{"role:reviewer"}}, "role:read", nil) != nil {
		t.Fatal("a name must not match a role target")
	}
}

func TestMatchBundlesScopesIntersect(t *testing.T) {
	snap := snapWith(
		[]domain.PolicyBundle{
			bundle("tasks", grant("hive:task:write", nil)),
			bundle("tasks-beta", grant("hive:task:write", map[string]string{"team": "team:beta"})),
			bundle("tasks-self", grant("hive:task:read", map[string]string{"team": "self"})),
			bundle("foreign", grant("hive:task:read", map[string]string{"repo": "x"})),
		},
		domain.BundleAssignment{ID: "scoped", Bundle: "tasks", Target: "bot", Scope: map[string]string{"team": "team:alpha"}},
		domain.BundleAssignment{ID: "both", Bundle: "tasks-beta", Target: "bot2", Scope: map[string]string{"team": "team:alpha"}},
		domain.BundleAssignment{ID: "self", Bundle: "tasks-self", Target: "bot"},
		domain.BundleAssignment{ID: "foreign", Bundle: "foreign", Target: "bot3"},
	)
	bot := BundleCaller{Names: []string{"bot"}, Team: teamA}
	if MatchBundles(snap, bot, "task:write", teamA) == nil {
		t.Fatal("scoped assignment should apply on its team (slug)")
	}
	if MatchBundles(snap, bot, "task:write", &TeamRef{ID: "alpha"}) == nil {
		t.Fatal("scoped assignment should apply on its team (id)")
	}
	if MatchBundles(snap, bot, "task:write", teamB) != nil {
		t.Fatal("scoped assignment must not apply on another team")
	}
	if MatchBundles(snap, bot, "task:write", nil) != nil {
		t.Fatal("scoped assignment must not apply globally")
	}
	bot2 := BundleCaller{Names: []string{"bot2"}}
	for _, tgt := range []*TeamRef{teamA, teamB} {
		if MatchBundles(snap, bot2, "task:write", tgt) != nil {
			t.Fatalf("disjoint assignment and grant scopes must not apply on %s", tgt.Slug)
		}
	}
	if MatchBundles(snap, bot, "task:read", teamA) == nil {
		t.Fatal("self scope should apply on the caller's team")
	}
	if MatchBundles(snap, bot, "task:read", teamB) != nil {
		t.Fatal("self scope must not apply on another team")
	}
	if MatchBundles(snap, BundleCaller{Names: []string{"bot3"}}, "task:read", teamA) != nil {
		t.Fatal("a grant scoped by a key Hive lacks must not apply")
	}
}

func TestMatchBundlesWildcardsAndPrivileged(t *testing.T) {
	snap := snapWith(
		[]domain.PolicyBundle{
			bundle("admins-wild", grant("*:*:admin", nil)),
			bundle("hive-wild", grant("hive:*:manage", nil), grant("*:*:read", nil)),
			bundle("admin", grant("*:policy:admin", nil)),
			bundle("manage", grant("hive:policy:manage", nil)),
		},
		domain.BundleAssignment{ID: "w1", Bundle: "admins-wild", Target: "wild"},
		domain.BundleAssignment{ID: "w2", Bundle: "hive-wild", Target: "wild"},
		domain.BundleAssignment{ID: "p1", Bundle: "admin", Target: "boss"},
		domain.BundleAssignment{ID: "p2", Bundle: "manage", Target: "star-boss", Scope: map[string]string{"team": "*"}},
		domain.BundleAssignment{ID: "p3", Bundle: "manage", Target: "self-boss", Scope: map[string]string{"team": "self"}},
		domain.BundleAssignment{ID: "p4", Bundle: "manage", Target: "x-boss", Scope: map[string]string{"team": "team:x"}},
		domain.BundleAssignment{ID: "p5", Bundle: "manage", Target: "pattern-boss", Scope: map[string]string{"team": "team:*"}},
		domain.BundleAssignment{ID: "c1", Bundle: "admin", Target: "combine-only"},
	)
	wild := BundleCaller{Names: []string{"wild"}}
	for _, c := range []string{"policy:admin", "policy:manage"} {
		if src := MatchBundles(snap, wild, c, nil); src != nil {
			t.Fatalf("resource wildcard must never grant privileged %s (got %+v)", c, src)
		}
	}
	if MatchBundles(snap, wild, "team:manage", teamA) == nil || MatchBundles(snap, wild, "agent:manage", nil) == nil {
		t.Fatal("hive:*:manage should grant ordinary manage capabilities")
	}
	if MatchBundles(snap, wild, "policy:read", nil) == nil || MatchBundles(snap, wild, "memory:read", nil) == nil {
		t.Fatal("*:*:read should grant ordinary reads")
	}
	if src := MatchBundles(snap, BundleCaller{Names: []string{"boss"}}, "policy:admin", nil); src == nil || src.Bundle != "admin" {
		t.Fatalf("*:policy:admin should grant policy:admin, got %+v", src)
	}
	// A scope whose every value is "*" counts as unscoped (policy v1).
	if src := MatchBundles(snap, BundleCaller{Names: []string{"star-boss"}}, "policy:manage", nil); src == nil || src.Assignment != "hive:p2" {
		t.Fatalf("assignment scope {team: \"*\"} should keep privileged policy:manage, got %+v", src)
	}
	self := &TeamRef{ID: "team_x", Slug: "x"}
	for _, name := range []string{"self-boss", "x-boss", "pattern-boss"} {
		if src := MatchBundles(snap, BundleCaller{Names: []string{name}, Team: self}, "policy:manage", self); src != nil {
			t.Fatalf("%s: privileged grants must not come from a scoped assignment (got %+v)", name, src)
		}
	}
}

func TestMatchBundlesPrivilegedGrantScope(t *testing.T) {
	snap := snapWith(
		[]domain.PolicyBundle{
			bundle("star", grant("hive:policy:manage", map[string]string{"team": "*"})),
			bundle("self", grant("hive:policy:manage", map[string]string{"team": "self"})),
			bundle("x", grant("hive:policy:manage", map[string]string{"team": "team:x"})),
		},
		domain.BundleAssignment{ID: "a1", Bundle: "star", Target: "star"},
		domain.BundleAssignment{ID: "a2", Bundle: "self", Target: "self"},
		domain.BundleAssignment{ID: "a3", Bundle: "x", Target: "x"},
	)
	team := &TeamRef{ID: "team_x", Slug: "x"}
	if src := MatchBundles(snap, BundleCaller{Names: []string{"star"}}, "policy:manage", nil); src == nil || src.Bundle != "star" {
		t.Fatalf("grant scope {team: \"*\"} should keep privileged policy:manage, got %+v", src)
	}
	for _, name := range []string{"self", "x"} {
		if src := MatchBundles(snap, BundleCaller{Names: []string{name}, Team: team}, "policy:manage", team); src != nil {
			t.Fatalf("%s: privileged grants must not come from a scoped grant (got %+v)", name, src)
		}
	}
}

func TestMatchBundlesOtherServicesIgnored(t *testing.T) {
	snap := snapWith(
		[]domain.PolicyBundle{bundle("combine", grant("combine:repo:read", nil), grant("combine:policy:read", nil))},
		domain.BundleAssignment{ID: "x", Bundle: "combine", Target: "bot"},
	)
	if MatchBundles(snap, BundleCaller{Names: []string{"bot"}}, "policy:read", nil) != nil {
		t.Fatal("another service's grant must not apply to Hive")
	}
}

func TestCapabilityAliases(t *testing.T) {
	pairs := [][2]string{
		{"hive:team:memory:write", "team:memory:write"},
		{"hive:role:read", "role:read"},
		{"hive:policy:admin", "policy:admin"},
	}
	for _, p := range pairs {
		if CanonicalCapability(p[0]) != p[1] || CanonicalCapability(p[1]) != p[1] {
			t.Errorf("CanonicalCapability(%q) = %q", p[0], CanonicalCapability(p[0]))
		}
		if !SameCapability(p[0], p[1]) || !IsKnownCapability(p[0]) {
			t.Errorf("%q and %q should be the same known capability", p[0], p[1])
		}
		if IsPrivilegedCapability(p[0]) != IsPrivilegedCapability(p[1]) {
			t.Errorf("privileged differs for %q and %q", p[0], p[1])
		}
		got, err := CanonicalBundlePermission(p[0])
		want, err2 := CanonicalBundlePermission(p[1])
		if err != nil || err2 != nil || got != want || got != "hive:"+p[1] {
			t.Errorf("CanonicalBundlePermission(%q, %q) = %q, %q (%v, %v)", p[0], p[1], got, want, err, err2)
		}
	}
	if IsKnownCapability("hive:*") || IsKnownCapability("hive:nope:read") || CanonicalCapability("combine:repo:read") != "combine:repo:read" {
		t.Error("unknown names must stay unknown")
	}

	// HuJSON rules accept both forms and match either.
	for _, ruleCap := range []string{"hive:team:memory:write", "team:memory:write"} {
		pol, err := Parse([]byte(`{"hive": [{"team": "*", "principals": ["bot"], "capabilities": ["` + ruleCap + `"]}]}`))
		if err != nil {
			t.Fatalf("parse %q: %v", ruleCap, err)
		}
		for _, want := range []string{"hive:team:memory:write", "team:memory:write"} {
			if !pol.Can("bot", "bot", nil, want, "alpha", "") {
				t.Errorf("rule %q should grant %q", ruleCap, want)
			}
		}
	}
	if _, err := Parse([]byte(`{"hive": [{"team": "*", "principals": ["bot"], "capabilities": ["hive:nope:read"]}]}`)); err == nil {
		t.Error("unknown hive: capability must be rejected")
	}
}
