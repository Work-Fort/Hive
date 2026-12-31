// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func defaultRules(t *testing.T) *BundleRules {
	t.Helper()
	r, err := NewBundleRules(nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func team(v string) map[string]string { return map[string]string{"team": v} }

func TestPrivilegedCapabilities(t *testing.T) {
	for c := range KnownCapabilities {
		want := c == "policy:admin"
		if IsPrivilegedCapability(c) != want || IsPrivilegedCapability("hive:"+c) != want {
			t.Errorf("%s privileged = %v, want %v", c, !want, want)
		}
	}
	if !IsPrivilegedCapability("*") {
		t.Error("* should be privileged")
	}
}

func TestBundleRules_Privileged(t *testing.T) {
	r := defaultRules(t)
	for _, c := range []struct {
		grant                    domain.BundleGrant
		privileged, unscopedOnly bool
	}{
		{grant("hive:policy:admin", nil), true, true},
		{grant("hive:policy:admin", team("self")), true, true},
		{grant("*:policy:admin", nil), true, true},
		{grant("nexus:policy:admin", nil), true, true},
		{grant("sharkfin:policy:admin", nil), true, true},
		{grant("allot:policy:admin", nil), true, true},
		{grant("flow:policy:super_admin", nil), true, true},
		{grant("*:policy:super_admin", nil), true, true},
		{grant("other:policy:super_admin", nil), true, true},
		{grant("combine:policy:admin", nil), false, true}, // Combine's admin tier
		{grant("flow:policy:admin", nil), false, true},
		{grant("hive:policy:manage", nil), false, true},
		{grant("flow:policy:manage", nil), false, true},
		{grant("*:policy:manage", nil), false, true},
		{grant("combine:policy:manage", nil), false, true},
		{grant("combine:policy:read", nil), false, true},
		{grant("combine:repo:forge_admin", nil), false, true},
		{grant("combine:agent-key:manage", nil), false, true},
		{grant("hive:directory:read", nil), false, true},
		{grant("*:directory:read", team("self")), false, true},
		{grant("hive:agent:manage", nil), false, false},
		{grant("*:history:purge", team("team:core")), false, false},
		{grant("hive:project:lead:manage", team("team:core")), false, false},
		{grant("hive:role:lock", nil), false, false},
		{grant("hive:role:write", nil), false, false},
		{grant("*:role:write", team("team:*")), false, false},
		{grant("*:*:admin", nil), false, false},
		{grant("hive:*:manage", nil), false, false},
		{grant("*:*:read", nil), false, false},
		{grant("hive:team:memory:write", nil), false, false},
	} {
		if got := r.IsPrivileged(c.grant); got != c.privileged {
			t.Errorf("IsPrivileged(%v) = %v", c.grant, got)
		}
		if got := r.AnyUnscopedOnly([]domain.BundleGrant{c.grant}); got != c.unscopedOnly {
			t.Errorf("AnyUnscopedOnly(%v) = %v", c.grant, got)
		}
	}
}

// Configured permissions of other services replace the default ones.
func TestBundleRules_Configured(t *testing.T) {
	r, err := NewBundleRules([]string{"depot:policy:*", " depot:key:manage ", ""})
	if err != nil {
		t.Fatal(err)
	}
	for perm, want := range map[string][2]bool{
		"depot:policy:admin": {true, true}, "depot:policy:edit": {true, true}, "depot:key:manage": {true, true},
		"hive:policy:admin": {true, true}, "other:policy:admin": {false, true}, "nexus:policy:super_admin": {false, false}, "depot:key:read": {false, false},
	} {
		if got := [2]bool{r.IsPrivileged(grant(perm, nil)), r.IsUnscopedOnly(perm)}; got != want {
			t.Errorf("%s: privileged, unscoped only = %v, want %v", perm, got, want)
		}
	}
	if _, err := NewBundleRules([]string{"policy:admin"}); err == nil {
		t.Error("a two-part name was accepted")
	}
}

func TestMatchBundles_WildcardResource(t *testing.T) {
	snap := snapWith(
		[]domain.PolicyBundle{
			bundle("wild", grant("hive:*:manage", nil), grant("*:*:write", nil), grant("*:*:lock", nil), grant("*:*:purge", nil), grant("*:*:admin", nil), grant("hive:*:admin", nil)),
			bundle("ops", grant("hive:agent:manage", nil), grant("hive:role:lock", team("self"))),
			bundle("purge", grant("hive:history:purge", team("team:alpha"))),
		},
		domain.BundleAssignment{ID: "1", Bundle: "wild", Target: "wild"},
		domain.BundleAssignment{ID: "2", Bundle: "wild", Target: "wild-alpha", Scope: team("team:alpha")},
		domain.BundleAssignment{ID: "3", Bundle: "ops", Target: "lead", Scope: team("team:alpha")},
		domain.BundleAssignment{ID: "4", Bundle: "purge", Target: "lead"},
	)
	wild := BundleCaller{Names: []string{"wild"}, Team: teamA}
	for _, target := range []*TeamRef{nil, teamA} {
		// policy:manage may grant all but policy:admin, but only by name.
		for c := range wildcardExcluded {
			if src := MatchBundles(snap, wild, c, target); src != nil {
				t.Errorf("a wildcard resource gave %s: %+v", c, src)
			}
		}
	}
	if MatchBundles(snap, BundleCaller{Names: []string{"wild-alpha"}}, "role:write", teamA) == nil {
		t.Error("a wildcard resource limited to a named team should give role:write")
	}
	for _, c := range []string{"team:manage", "memory:write"} {
		if MatchBundles(snap, wild, c, teamA) == nil {
			t.Errorf("a wildcard resource should give %s", c)
		}
	}
	// Explicit-only capabilities come from no bundle.
	for c := range ExplicitOnlyCapabilities {
		if MatchBundles(snap, wild, c, teamA) != nil {
			t.Errorf("a wildcard resource gave %s", c)
		}
	}
	alpha := BundleCaller{Names: []string{"wild-alpha"}}
	if MatchBundles(snap, alpha, "role:write", teamA) == nil || MatchBundles(snap, alpha, "role:write", teamB) != nil {
		t.Error("a wildcard assigned on team alpha should give role:write there only")
	}
	if MatchBundles(snap, alpha, "policy:manage", teamA) != nil {
		t.Error("a scoped wildcard gave the global-only policy:manage")
	}
	lead := BundleCaller{Names: []string{"lead"}, Team: teamA}
	for _, c := range []string{"agent:manage", "role:lock", "history:purge"} {
		if MatchBundles(snap, lead, c, teamA) == nil {
			t.Errorf("team-scoped %s should apply on its team", c)
		}
		if MatchBundles(snap, lead, c, teamB) != nil || MatchBundles(snap, lead, c, nil) != nil {
			t.Errorf("team-scoped %s must not apply elsewhere", c)
		}
	}
}

func bundleGuard(t *testing.T) *Guard {
	t.Helper()
	pol := snapOf(t, `{
		"groups": {"helpers": ["helper"], "mixed": ["helper", "role-boss"]},
		"hive": [
			{"team": "*", "principals": ["rule-mgr"], "capabilities": ["policy:manage"]},
			{"team": "*", "principals": ["user:sub-dana"], "capabilities": ["policy:manage"]},
			{"team": "self", "principals": ["lead-*"], "capabilities": ["role:lock"]},
			{"team": "self", "principals": ["self-boss"], "capabilities": ["policy:admin"]},
			{"team": "self", "principals": ["agent:*"], "capabilities": ["device:use"]},
		],
	}`)
	snap := snapWith(
		[]domain.PolicyBundle{
			bundle("admin", grant("*:policy:admin", nil)),
			bundle("manage", grant("hive:policy:manage", nil)),
			bundle("manage-scoped", grant("hive:policy:manage", team("self"))),
			bundle("ops", grant("hive:agent:manage", team("self"))),
			bundle("reader", grant("*:*:read", nil)),
		},
		domain.BundleAssignment{ID: "1", Bundle: "admin", Target: "ghost-admin"},
		domain.BundleAssignment{ID: "2", Bundle: "manage", Target: "role:policy"},
		domain.BundleAssignment{ID: "3", Bundle: "admin", Target: "team:board"},
		domain.BundleAssignment{ID: "4", Bundle: "manage-scoped", Target: "role:scoped"},
		domain.BundleAssignment{ID: "5", Bundle: "ops", Target: "role:ops"},
		domain.BundleAssignment{ID: "6", Bundle: "reader", Target: "team:core"},
	)
	return NewGuard(pol, nil).WithBundles(snap, defaultRules(t), []GuardSubject{
		{ID: "role-boss", Name: "boss", Roles: []string{"policy"}},
		{ID: "board-bot", Name: "board-bot", TeamSlugs: []string{"board"}},
		{Human: true, ID: "sub-erin", Name: "erin", TeamSlugs: []string{"board"}},
		{Human: true, ID: "sub-dana", Name: "dana", TeamSlugs: []string{"humans"}},
		{ID: "scoped", Name: "scoped", Roles: []string{"scoped"}},
		{ID: "ops", Name: "ops", Roles: []string{"ops"}},
		{ID: "rule-mgr", Name: "mgr", TeamSlugs: []string{"core"}, Roles: []string{"writer"}},
		{ID: "helper", Name: "helper-name", TeamSlugs: []string{"plain"}, Roles: []string{"plain"}},
		{ID: "lead-1", Name: "lead-1"},
		{ID: "reader", Name: "reader", TeamSlugs: []string{"core"}},
	})
}

func TestGuard_BundleAdmins(t *testing.T) {
	g := bundleGuard(t)
	for p, want := range map[string]bool{
		"ghost-admin": true, "agent:ghost-admin": true, "user:ghost-admin": false,
		"board-bot": true, "erin": true, "user:sub-erin": true, "agent:erin": false,
		"role-boss": false, "boss": false, "rule-mgr": false, "user:sub-dana": false, "scoped": false, "ops": false, "helper": false,
	} {
		if got := g.IsPrivilegedPrincipal(p); got != want {
			t.Errorf("IsPrivilegedPrincipal(%s) = %v", p, got)
		}
	}
	if !g.IsReferencedPrincipal("ghost-admin") {
		t.Error("an assignment target is referenced")
	}
}

func TestGuard_Targets(t *testing.T) {
	g := bundleGuard(t)
	for target, want := range map[string]bool{
		"team:board": true, "ghost-admin": true,
		"role:policy": false, "role:ops": false, "team:core": false, "role:plain": false,
	} {
		if got := g.TargetIsPrivileged(target); got != want {
			t.Errorf("TargetIsPrivileged(%s) = %v", target, got)
		}
	}
	for id, want := range map[string]bool{"self-boss": true, "lead-1": false, "ops": false, "helper": false, "reader": false} {
		if got := g.HasPrivilegedSelfScope(id); got != want {
			t.Errorf("HasPrivilegedSelfScope(%s) = %v", id, got)
		}
	}
}

func TestGuard_AgentRights(t *testing.T) {
	pol := snapOf(t, `{
		"groups": {"idle": ["grouped"]},
		"hive": [
			{"team": "*", "principals": ["ruled", "pre-*", "user:fresh"], "capabilities": ["task:read"]},
		],
	}`)
	snap := snapWith([]domain.PolicyBundle{bundle("reader", grant("*:*:read", nil))},
		domain.BundleAssignment{ID: "1", Bundle: "reader", Target: "assigned"},
		domain.BundleAssignment{ID: "2", Bundle: "reader", Target: "team:core"},
		domain.BundleAssignment{ID: "3", Bundle: "reader", Target: "role:dev"})
	g := NewGuard(pol, map[string]struct{}{"boot": {}}).WithBundles(snap, defaultRules(t), []GuardSubject{
		{ID: "teamed", TeamSlugs: []string{"core"}}, {ID: "roled", Roles: []string{"dev"}}, {ID: "named", Name: "assigned"},
		{ID: "fresh", Name: "fresh", TeamSlugs: []string{"other"}, Roles: []string{"other"}},
	})
	for id, want := range map[string]bool{
		"grouped": true, "ruled": true, "pre-1": true, "assigned": true, "teamed": true, "roled": true, "named": true, "boot": true,
		"fresh": false, "unknown": false,
	} {
		if source, got := g.AgentRights(id); got != want {
			t.Errorf("AgentRights(%s) = %q, %v", id, source, got)
		}
	}
}
