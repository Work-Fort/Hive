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
	for _, c := range []string{"*", "policy:admin", "policy:manage", "agent:manage", "role:lock", "agent:wake", "profile:resolve", "history:purge", "device:use", "directory:read", "hive:directory:read", "provisioning:delegate", "agent:worker-enroll", "project:lead:manage", "hive:project:lead:manage", "hive:agent:manage"} {
		for _, on := range []string{"*", "self", "core"} {
			if !IsPrivilegedCapabilityOn(c, on) {
				t.Errorf("%s on %s should be privileged", c, on)
			}
		}
	}
	for _, c := range []string{"role:read", "memory:read", "memory:write", "task:read", "task:write", "agent:read", "agent:configure", "agent:auto-switch", "catalog:report", "usage:read", "account:keep", "team:read", "team:manage", "team:memory:write", "authz:check", "policy:read"} {
		if IsPrivilegedCapabilityOn(c, "*") {
			t.Errorf("%s should be routine", c)
		}
	}
	for on, want := range map[string]bool{"*": true, "**": true, "?*": true, "[a-z]*": true, "": true, "self": false, "core": false} {
		if got := IsPrivilegedCapabilityOn("hive:role:write", on); got != want {
			t.Errorf("role:write on %q privileged = %v, want %v", on, got, want)
		}
	}
}

func TestBundleRules_Privileged(t *testing.T) {
	r := defaultRules(t)
	for _, c := range []struct {
		grant                    domain.BundleGrant
		privileged, unscopedOnly bool
	}{
		{grant("hive:agent:manage", nil), true, false},
		{grant("hive:agent:manage", team("self")), true, false},
		{grant("*:history:purge", team("team:core")), true, false},
		{grant("hive:project:lead:manage", team("team:core")), true, false},
		{grant("hive:directory:read", nil), true, true},
		{grant("*:directory:read", team("self")), true, true},
		{grant("*:*:read", nil), false, false},
		{grant("hive:team:memory:write", nil), false, false},
		{grant("hive:role:lock", nil), true, false},
		{grant("hive:role:write", nil), true, false},
		{grant("hive:role:write", team("*")), true, false},
		{grant("hive:role:write", team("team:*")), true, false},
		{grant("hive:role:write", team("team:?*")), true, false},
		{grant("hive:role:write", map[string]string{"repo": "x"}), true, false},
		{grant("*:role:write", nil), true, false},
		{grant("hive:role:write", team("self")), false, false},
		{grant("hive:role:write", team("team:core")), false, false},
		{grant("hive:policy:manage", nil), true, true},
		{grant("flow:policy:manage", nil), true, true},
		{grant("combine:policy:read", nil), true, true},
		{grant("hive:*:manage", nil), false, false},
		{grant("*:*:write", nil), false, false},
		{grant("hive:team:manage", nil), false, false},
		{grant("hive:team:memory:write", nil), false, false},
	} {
		if got := r.IsPrivileged(c.grant); got != c.privileged {
			t.Errorf("IsPrivileged(%v) = %v", c.grant, got)
		}
		if got := r.AnyUnscopedOnly([]domain.BundleGrant{c.grant}); got && !c.privileged || c.unscopedOnly != r.IsUnscopedOnly(c.grant.Permission) {
			t.Errorf("IsUnscopedOnly(%v) = %v", c.grant, got)
		}
	}
}

func TestMatchBundles_ProtectedCapabilities(t *testing.T) {
	snap := snapWith(
		[]domain.PolicyBundle{
			bundle("wild", grant("hive:*:manage", nil), grant("*:*:write", nil), grant("*:*:lock", nil), grant("*:*:purge", nil), grant("*:*:wake", nil), grant("*:*:resolve", nil), grant("*:*:use", nil)),
			bundle("ops", grant("hive:agent:manage", nil), grant("hive:role:lock", team("self"))),
			bundle("purge", grant("hive:history:purge", team("team:alpha"))),
		},
		domain.BundleAssignment{ID: "1", Bundle: "wild", Target: "wild"},
		domain.BundleAssignment{ID: "2", Bundle: "wild", Target: "wild-alpha", Scope: team("team:alpha")},
		domain.BundleAssignment{ID: "3", Bundle: "ops", Target: "lead", Scope: team("team:alpha")},
		domain.BundleAssignment{ID: "4", Bundle: "purge", Target: "lead"},
	)
	wild := BundleCaller{Names: []string{"wild"}, Team: teamA}
	for _, c := range []string{"agent:manage", "role:lock", "role:write", "history:purge", "agent:wake", "profile:resolve", "device:use"} {
		if src := MatchBundles(snap, wild, c, teamA); src != nil {
			t.Errorf("a wildcard resource gave %s: %+v", c, src)
		}
	}
	for _, c := range []string{"team:manage", "memory:write", "task:write"} {
		if MatchBundles(snap, wild, c, teamA) == nil {
			t.Errorf("a wildcard resource should give %s", c)
		}
	}
	// Limited to a named team, role:write is routine.
	alpha := BundleCaller{Names: []string{"wild-alpha"}}
	if MatchBundles(snap, alpha, "role:write", teamA) == nil || MatchBundles(snap, alpha, "role:write", teamB) != nil {
		t.Error("a wildcard assigned on team alpha should give role:write there only")
	}
	// Protected operational capabilities work limited to a team.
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
		"role-boss": true, "boss": true, "board-bot": true, "erin": true, "user:sub-erin": true, "agent:erin": false,
		"rule-mgr": true, "scoped": false, "ops": false, "helper": false,
	} {
		if got := g.IsPrivilegedPrincipal(p); got != want {
			t.Errorf("IsPrivilegedPrincipal(%s) = %v", p, got)
		}
	}
	if !g.IsProtectedPrincipal("board-bot") || g.IsProtectedPrincipal("role-boss") {
		t.Error("only policy:admin makes a principal protected")
	}
	if !g.IsProtectedGroup("mixed") || g.IsProtectedGroup("helpers") {
		t.Error("a group is protected when a bundle admin is in it")
	}
	for p, want := range map[string]bool{
		"role-b*": true, "ghost-*": true, "er*": true, "agent:er*": false, "help*": false,
		"board-bot": true, "group:mixed": true, "group:helpers": false, "*": true, "agent:*": true,
	} {
		if got, why := g.RuleRequiresAdmin("self", []string{p}, []string{"task:read"}); got != want {
			t.Errorf("RuleRequiresAdmin(%s) = %v (%s)", p, got, why)
		}
	}
	for on, want := range map[string]bool{"*": true, "?*": true, "self": false, "core": false} {
		if got, _ := g.RuleRequiresAdmin(on, []string{"helper"}, []string{"role:write"}); got != want {
			t.Errorf("RuleRequiresAdmin(role:write on %s) = %v", on, got)
		}
	}
	if !g.IsReferencedPrincipal("ghost-admin") {
		t.Error("an assignment target is referenced")
	}
}

func TestGuard_Targets(t *testing.T) {
	g := bundleGuard(t)
	for target, want := range map[string]bool{
		"rule-mgr": true, "mgr": true, "team:core": true, "role:writer": true, // through the rule-mgr agent
		"team:board": true, "role:policy": true, "ghost-admin": true, "team:humans": true,
		"helper": false, "team:plain": false, "role:plain": false, "role:ops": false, "team:none": false,
	} {
		if got := g.TargetCoversAdmin(target); got != want {
			t.Errorf("TargetCoversAdmin(%s) = %v", target, got)
		}
	}
	for target, want := range map[string]bool{
		"team:board": true, "role:policy": true, "role:ops": true, "ghost-admin": true,
		"team:core": false, "role:plain": false,
	} {
		if got := g.TargetIsPrivileged(target); got != want {
			t.Errorf("TargetIsPrivileged(%s) = %v", target, got)
		}
	}
	for id, want := range map[string]bool{"lead-1": true, "ops": true, "helper": false, "reader": false} {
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
