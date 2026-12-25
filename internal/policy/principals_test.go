// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func mustParse(t *testing.T, doc string) *Policy {
	t.Helper()
	p, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTypedPrincipals_MatchByAuthMethod(t *testing.T) {
	p := mustParse(t, `{
		"groups": {"humans": ["user:bob"], "bots": ["agent:bob"]},
		"hive": [
			{"team": "*", "principals": ["user:alice"], "capabilities": ["task:read"]},
			{"team": "*", "principals": ["agent:alice"], "capabilities": ["task:write"]},
			{"team": "*", "principals": ["alice"], "capabilities": ["role:read"]},
			{"team": "*", "principals": ["user:ops-*"], "capabilities": ["memory:read"]},
			{"team": "*", "principals": ["agent:*"], "capabilities": ["agent:read"]},
			{"team": "*", "principals": ["group:humans"], "capabilities": ["team:read"]},
			{"team": "*", "principals": ["group:bots"], "capabilities": ["memory:write"]},
		],
	}`)
	for _, c := range []struct {
		name, method, capability string
		want                     bool
	}{
		{"alice", "oidc", "task:read", true},
		{"alice", "mtls", "task:read", false},
		{"alice", "api_key", "task:read", false},
		{"alice", "", "task:read", false},
		{"alice", "mtls", "task:write", true},
		{"alice", "api_key", "task:write", true},
		{"alice", "oidc", "task:write", false},
		// Bare principals keep matching every method.
		{"alice", "oidc", "role:read", true},
		{"alice", "mtls", "role:read", true},
		{"alice", "", "role:read", true},
		{"ops-kaz", "oidc", "memory:read", true},
		{"ops-kaz", "mtls", "memory:read", false},
		{"anyone", "mtls", "agent:read", true},
		{"anyone", "oidc", "agent:read", false},
		{"bob", "oidc", "team:read", true},
		{"bob", "mtls", "team:read", false},
		{"bob", "mtls", "memory:write", true},
		{"bob", "oidc", "memory:write", false},
	} {
		if got := p.CanWithAuthMethod(c.name, c.name, nil, c.method, c.capability, "", ""); got != c.want {
			t.Errorf("CanWithAuthMethod(%s, %q, %s) = %v, want %v", c.name, c.method, c.capability, got, c.want)
		}
	}
	// Can keeps its old behavior: bare principals only.
	if !p.Can("alice", "alice", nil, "role:read", "", "") || p.Can("alice", "alice", nil, "task:read", "", "") {
		t.Error("Can changed behavior")
	}
	if got := p.EffectiveGroupsWithAuthMethod("bob", "bob", "oidc", nil); len(got) != 1 || got[0] != "humans" {
		t.Errorf("oidc groups of bob = %v", got)
	}
}

func TestTypedPrincipals_Validation(t *testing.T) {
	rule := func(p string) Rule {
		return Rule{Team: "*", Principals: []string{p}, Capabilities: []string{"task:read"}}
	}
	for _, ok := range []string{"user:alice", "agent:bot-1", "user:al*", "agent:*", "user:*"} {
		if err := ValidateRule(rule(ok)); err != nil {
			t.Errorf("ValidateRule(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"user:", "agent:", "user: ", "user:a*b", "user:*x", "agent:group:x", "user:agent:x", "user:oidc:x"} {
		if err := ValidateRule(rule(bad)); err == nil {
			t.Errorf("ValidateRule(%q) accepted", bad)
		}
	}
	for _, ok := range []string{"user:alice", "agent:bot"} {
		if err := ValidateGroupMember(ok); err != nil {
			t.Errorf("ValidateGroupMember(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"user:", "agent:", "user:al*", "agent:*", "user:group:x"} {
		if err := ValidateGroupMember(bad); err == nil {
			t.Errorf("ValidateGroupMember(%q) accepted", bad)
		}
	}
}

func snapOf(t *testing.T, doc string) *domain.PolicySnapshot {
	t.Helper()
	p := mustParse(t, doc)
	snap := &domain.PolicySnapshot{}
	for name, members := range p.Groups {
		snap.Groups = append(snap.Groups, domain.PolicyGroup{Name: name, Members: members})
	}
	for _, r := range p.Hive {
		snap.Rules = append(snap.Rules, domain.PolicyRule{Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities})
	}
	return snap
}

func TestGuard_OIDCGroupOnlyAdmin(t *testing.T) {
	snap := snapOf(t, `{"hive": [
		{"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
		{"team": "*", "principals": ["group:policy-ops"], "capabilities": ["policy:manage"]},
	]}`)
	carol := domain.OIDCPrincipal{Subject: "sub-carol", Username: "carol", Groups: []string{"admin"}}
	pat := domain.OIDCPrincipal{Subject: "sub-pat", Username: "pat", Groups: []string{"policy-ops"}}

	plain := NewGuard(snap, nil)
	if plain.IsProtectedPrincipal("carol") {
		t.Fatal("guard without OIDC context already protects carol; test is vacuous")
	}

	g := NewGuardWithContext(snap, nil, []domain.OIDCPrincipal{carol, pat}, []string{"local-human"})
	for _, name := range []string{"carol", "sub-carol", "user:carol"} {
		if !g.IsProtectedPrincipal(name) || !g.IsPrivilegedPrincipal(name) {
			t.Errorf("%s not protected/privileged", name)
		}
	}
	if g.IsProtectedPrincipal("agent:carol") {
		t.Error("agent:carol inherits carol's OIDC groups")
	}
	if g.IsProtectedPrincipal("pat") || !g.IsPrivilegedPrincipal("pat") {
		t.Error("pat: want privileged, not protected")
	}
	if needs, _ := g.RuleRequiresAdmin("*", []string{"carol"}, []string{"task:read"}); !needs {
		t.Error("rule naming carol does not require admin")
	}
	if needs, _ := g.RuleRequiresAdmin("*", []string{"sub-carol"}, []string{"task:read"}); !needs {
		t.Error("rule naming carol's sub does not require admin")
	}
	if needs, _ := g.RuleRequiresAdmin("*", []string{"user:carol"}, []string{"task:read"}); !needs {
		t.Error("rule naming user:carol does not require admin")
	}
	for _, prefix := range []string{"ca*", "c*", "sub-c*", "user:ca*"} {
		if needs, _ := g.RuleRequiresAdmin("*", []string{prefix}, []string{"task:read"}); !needs {
			t.Errorf("prefix rule %q does not require admin", prefix)
		}
	}
	if needs, why := g.RuleRequiresAdmin("*", []string{"agent:ca*"}, []string{"task:read"}); needs {
		t.Errorf("agent:ca* requires admin: %s", why)
	}
	if needs, why := g.RuleRequiresAdmin("*", []string{"worker-*"}, []string{"task:read"}); needs {
		t.Errorf("unrelated prefix requires admin: %s", why)
	}

	for _, h := range []string{"carol", "sub-carol", "pat", "local-human", "user:carol"} {
		if !g.IsKnownHuman(h) {
			t.Errorf("IsKnownHuman(%q) = false", h)
		}
	}
	for _, h := range []string{"agent:carol", "nobody", ""} {
		if g.IsKnownHuman(h) {
			t.Errorf("IsKnownHuman(%q) = true", h)
		}
	}
}

func TestGuard_IsReferencedPrincipal(t *testing.T) {
	g := NewGuard(snapOf(t, `{
		"groups": {"ops": ["dana", "user:erin"]},
		"hive": [
			{"team": "*", "principals": ["bob", "agent:frank", "worker-*"], "capabilities": ["task:read"]},
		],
	}`), nil)
	for _, p := range []string{"bob", "dana", "erin", "frank"} {
		if !g.IsReferencedPrincipal(p) {
			t.Errorf("IsReferencedPrincipal(%q) = false", p)
		}
	}
	for _, p := range []string{"worker-1", "worker-", "nobody", ""} {
		if g.IsReferencedPrincipal(p) {
			t.Errorf("IsReferencedPrincipal(%q) = true", p)
		}
	}
}

func TestGuard_TypedPolicyAdminRules(t *testing.T) {
	g := NewGuard(snapOf(t, `{"hive": [
		{"team": "*", "principals": ["user:root"], "capabilities": ["policy:admin"]},
		{"team": "*", "principals": ["agent:ops-*"], "capabilities": ["policy:admin"]},
	]}`), nil)
	if !g.IsProtectedPrincipal("root") || !g.IsProtectedPrincipal("user:root") || g.IsProtectedPrincipal("agent:root") {
		t.Error("user:root protection wrong")
	}
	if !g.IsProtectedPrincipal("ops-1") || !g.IsProtectedPrincipal("agent:ops-1") || g.IsProtectedPrincipal("user:ops-1") {
		t.Error("agent:ops-* protection wrong")
	}
	if needs, _ := g.RuleRequiresAdmin("*", []string{"o*"}, []string{"task:read"}); !needs {
		t.Error("o* overlaps agent:ops-* but does not require admin")
	}
	if needs, _ := g.RuleRequiresAdmin("*", []string{"user:o*"}, []string{"task:read"}); needs {
		t.Error("user:o* cannot match agent:ops-* but requires admin")
	}
}

func TestParity_TypedPrincipalsProbeAuthMethods(t *testing.T) {
	typed := mustParse(t, `{"hive": [{"team": "*", "principals": ["user:alice"], "capabilities": ["task:read"]}]}`)
	bare := mustParse(t, `{"hive": [{"team": "*", "principals": ["alice"], "capabilities": ["task:read"]}]}`)
	cases := SynthesizeParityCases(typed, bare)
	methods := map[string]bool{}
	for _, c := range cases {
		methods[c.AuthMethod] = true
		if c.Username == "user:alice" {
			t.Fatal("typed principal probed by its raw entry")
		}
	}
	if !methods["oidc"] || !methods["mtls"] || !methods[""] {
		t.Fatalf("auth methods probed = %v", methods)
	}
	if len(CheckParity(typed, typed, cases, false)) != 0 {
		t.Fatal("policy differs from itself")
	}
	if len(CheckParity(bare, typed, cases, false)) == 0 {
		t.Fatal("user:alice and alice decide alike for mTLS callers")
	}
}
