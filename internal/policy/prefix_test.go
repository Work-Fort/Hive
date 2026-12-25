// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestPrefixPrincipal_Matches(t *testing.T) {
	p, err := Parse([]byte(`{"hive": [{"team": "*", "principals": ["local-worker-*"], "capabilities": ["task:read"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		subject, username string
		want              bool
	}{
		{"local-worker-wi-1", "local-worker-wi-1", true},
		{"some-sub", "local-worker-wi-1", true},
		{"local-worker-wi-1", "", true},
		{"local-worker", "local-worker", false},
		{"my-local-worker-1", "my-local-worker-1", false},
		{"", "", false},
	} {
		if got := p.Can(c.subject, c.username, nil, "task:read", "", ""); got != c.want {
			t.Errorf("Can(%q, %q) = %v, want %v", c.subject, c.username, got, c.want)
		}
	}
	// The prefix is a name, not a group.
	if p.Can("x", "x", []string{"local-worker-1"}, "task:read", "", "") {
		t.Error("a group matched a name prefix")
	}
}

func TestPrincipal_RejectsOtherWildcards(t *testing.T) {
	rule := func(p string) Rule {
		return Rule{Team: "*", Principals: []string{p}, Capabilities: []string{"task:read"}}
	}
	for _, ok := range []string{"*", "a*", "local-worker-*", "alice", "group:ops"} {
		if err := ValidateRule(rule(ok)); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"**", "a**", "*a", "a*b", "a*b*", "group:*", "group:ops*"} {
		if err := ValidateRule(rule(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
		// A rule stored before this check must not turn into a wildcard.
		p := &Policy{Hive: []Rule{rule(bad)}}
		if p.Can("ab", "axb", []string{"ops1"}, "task:read", "", "") {
			t.Errorf("stored %q matched", bad)
		}
	}
	if _, err := Parse([]byte(`{"groups": {"g": ["agent-*"]}}`)); err == nil || !strings.Contains(err.Error(), "must not contain '*'") {
		t.Errorf("wildcard group member: %v", err)
	}
}

func TestGuard_PrefixCoversProtected(t *testing.T) {
	admin := func(principals ...string) domain.PolicyRule {
		return domain.PolicyRule{Team: "*", Principals: principals, Capabilities: []string{"*"}}
	}
	for _, c := range []struct {
		name      string
		rule      domain.PolicyRule
		groups    []domain.PolicyGroup
		bootstrap string
		principal string
		want      bool
	}{
		{"literal covered", admin("root-admin"), nil, "", "root-*", true},
		{"literal not covered", admin("root-admin"), nil, "", "agent-*", false},
		{"group member", admin("group:ops"), []domain.PolicyGroup{{Name: "ops", Members: []string{"root-admin"}}}, "", "root-*", true},
		{"unprivileged group member", admin("x"), []domain.PolicyGroup{{Name: "ops", Members: []string{"root-admin"}}}, "", "root-*", false},
		{"bootstrap admin", admin("x"), nil, "boot-1", "boot-*", true},
		{"privileged prefix is wider", admin("root-*"), nil, "", "root-eu-*", true},
		{"privileged prefix is narrower", admin("root-eu-*"), nil, "", "root-*", true},
		{"disjoint prefixes", admin("root-*"), nil, "", "agent-*", false},
		{"everyone is admin", admin("*"), nil, "", "agent-*", true},
		{"literal under a privileged prefix", admin("root-*"), nil, "", "root-1", true},
	} {
		g := NewGuard(&domain.PolicySnapshot{Rules: []domain.PolicyRule{c.rule}, Groups: c.groups}, map[string]struct{}{c.bootstrap: {}})
		if got, why := g.RuleRequiresAdmin("*", []string{c.principal}, []string{"task:read"}); got != c.want {
			t.Errorf("%s: RuleRequiresAdmin = %v (%s), want %v", c.name, got, why, c.want)
		}
	}
}

func TestParity_CoversPrefixPrincipals(t *testing.T) {
	doc := func(principal string) *Policy {
		return &Policy{Hive: []Rule{{Team: "*", Principals: []string{principal}, Capabilities: []string{"task:read"}}}}
	}
	for _, other := range []string{"local-worker-wi-*", "local-*", "other-*"} {
		a, b := doc("local-worker-*"), doc(other)
		if len(CheckParity(a, b, SynthesizeParityCases(a, b), false)) == 0 {
			t.Errorf("no mismatch between local-worker-* and %s", other)
		}
	}
	if rep := PlanImport(doc("local-worker-*"), nil, ImportOptions{Replace: true}, nil); !rep.OK() {
		t.Errorf("import: %v", rep.Mismatches)
	}
}

// OIDC tokens with the agent claim are agents: "agent:" principals match
// them and "user:" principals do not.
func TestTypedPrincipal_OIDCAgent(t *testing.T) {
	p, err := Parse([]byte(`{"hive": [
		{"team": "*", "principals": ["agent:hive-lead"], "capabilities": ["task:read"]},
		{"team": "*", "principals": ["user:hive-lead"], "capabilities": ["task:write"]}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !p.CanWithAuthMethod("sub", "hive-lead", nil, "oidc_agent", "task:read", "", "") {
		t.Error("agent: principal did not match an oidc_agent caller")
	}
	if p.CanWithAuthMethod("sub", "hive-lead", nil, "oidc_agent", "task:write", "", "") {
		t.Error("user: principal matched an oidc_agent caller")
	}
	if p.CanWithAuthMethod("sub", "hive-lead", nil, "oidc", "task:read", "", "") {
		t.Error("agent: principal matched an oidc (person) caller")
	}
}
