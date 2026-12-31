// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const sharedDoc = `{
  "groups": {
    "admin": ["root-admin"],
    "agent-operations": ["agent-infrastructure-antigravity"],
    "workers": ["agent-alpha-claude", "agent-beta-claude"],
  },
  "channels": [{"channel": "*", "read": ["group:admin"]}],
  "hive": [
    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
    {"team": "*", "principals": ["group:oidc-root"], "capabilities": ["policy:admin"]},
    {"team": "*", "principals": ["group:agent-operations"], "capabilities": ["policy:manage", "agent:manage"]},
    {"team": "self", "principals": ["group:workers"], "capabilities": ["task:read", "task:write"]},
    {"team": "team-*", "principals": ["rita"], "capabilities": ["role:read"]},
  ],
}`

func TestImport_ReplaceParityAndAutoProtect(t *testing.T) {
	doc, err := Parse([]byte(sharedDoc))
	if err != nil {
		t.Fatal(err)
	}
	rep := PlanImport(doc, nil, ImportOptions{Replace: true}, nil)
	if !rep.OK() {
		t.Fatalf("parity mismatches: %v", rep.Mismatches)
	}
	if rep.CasesChecked < 1000 {
		t.Errorf("parity matrix too small: %d", rep.CasesChecked)
	}
	prot := map[string]bool{}
	for _, g := range rep.Snapshot.Groups {
		prot[g.Name] = g.Protected
	}
	for _, name := range []string{"admin", "oidc-root"} {
		if !prot[name] {
			t.Errorf("group %s not auto-protected", name)
		}
	}
	if prot["workers"] || prot["agent-operations"] {
		t.Error("only groups of super-admins should be protected")
	}
	if len(rep.Snapshot.Rules) != 5 {
		t.Errorf("rules = %d", len(rep.Snapshot.Rules))
	}
	// Exact parity over the synthesized matrix between file and DB policy.
	db := FromSnapshot(rep.Snapshot)
	if m := CheckParity(doc, db, SynthesizeParityCases(doc, db), false); len(m) != 0 {
		t.Errorf("FromSnapshot parity: %v", m)
	}
	if d := StructuralDiff(doc, db); len(d) != 0 {
		t.Errorf("structural diff after replace import: %v", d)
	}
}

func TestImport_MergeKeepsExistingAndDedupes(t *testing.T) {
	doc, _ := Parse([]byte(sharedDoc))
	current := &domain.PolicySnapshot{
		Groups: []domain.PolicyGroup{{Name: "workers", Members: []string{"agent-gamma-claude"}}},
		Rules: []domain.PolicyRule{
			{ID: "pr_keep", Team: "*", Principals: []string{"bob"}, Capabilities: []string{"task:read"}},
			{ID: "pr_dup", Team: "self", Principals: []string{"group:workers"}, Capabilities: []string{"task:write", "task:read"}},
		},
	}
	rep := PlanImport(doc, current, ImportOptions{}, nil)
	if !rep.OK() {
		t.Fatalf("merge parity: %v", rep.Mismatches)
	}
	if len(rep.Snapshot.Rules) != 6 { // 2 existing + 4 new (one duplicate skipped)
		t.Errorf("merged rules = %d", len(rep.Snapshot.Rules))
	}
	for _, g := range rep.Snapshot.Groups {
		if g.Name == "workers" && len(g.Members) != 3 {
			t.Errorf("merged workers = %v", g.Members)
		}
	}
	// A replace import that drops bob's rule is still exact w.r.t. the document.
	rep = PlanImport(doc, current, ImportOptions{Replace: true}, nil)
	if !rep.OK() {
		t.Errorf("replace parity: %v", rep.Mismatches)
	}
}

func TestParity_DetectsDivergence(t *testing.T) {
	a, _ := Parse([]byte(`{"hive": [{"team": "self", "principals": ["x"], "capabilities": ["task:read"]}]}`))
	b, _ := Parse([]byte(`{"hive": [{"team": "*", "principals": ["x"], "capabilities": ["task:read"]}]}`))
	if m := CheckParity(a, b, SynthesizeParityCases(a, b), false); len(m) == 0 {
		t.Error("expected mismatches between self and * team rules")
	}
	if m := CheckParity(a, b, SynthesizeParityCases(a, b), true); len(m) != 0 {
		t.Errorf("subset check should pass (b grants more): %v", m)
	}
	suite := &TestSuite{Tests: []TestCase{{Name: "t", Username: "x", Capability: "task:read", Team: "t1", CallerTeam: "t1", Expect: "deny"}}}
	rep := PlanImport(a, nil, ImportOptions{Replace: true}, suite)
	if len(rep.TestFailures) != 1 || rep.OK() {
		t.Errorf("suite failure not reported: %+v", rep.TestFailures)
	}
}

func TestGuard_TwoTierBoundary(t *testing.T) {
	doc, _ := Parse([]byte(sharedDoc))
	snap := BuildImportSnapshot(doc, nil, ImportOptions{Replace: true})
	for i := range snap.Groups {
		if snap.Groups[i].Name == "workers" {
			snap.Groups[i].Members = append(snap.Groups[i].Members, "root-admin")
		}
	}
	snap.Groups = append(snap.Groups, domain.PolicyGroup{Name: "helpers", Members: []string{"agent-beta-claude"}})
	g := NewGuard(snap, map[string]struct{}{"boot": {}})

	for _, name := range []string{"admin", "oidc-root"} {
		if !g.IsProtectedGroup(name) {
			t.Errorf("%s should be protected", name)
		}
	}
	// workers lists root-admin, which gives its other members nothing.
	for _, name := range []string{"workers", "helpers", "agent-operations"} {
		if g.IsProtectedGroup(name) {
			t.Errorf("%s should not be protected", name)
		}
	}
	flagged := &domain.PolicySnapshot{Groups: []domain.PolicyGroup{{Name: "flagged", Protected: true}}}
	if !NewGuard(flagged, nil).IsProtectedGroup("flagged") {
		t.Error("a flagged group should be protected")
	}
	// Protection by reference alone (no DB row / flag).
	snap2 := &domain.PolicySnapshot{Rules: []domain.PolicyRule{{Team: "*", Principals: []string{"group:ghost"}, Capabilities: []string{"*"}}}}
	if !NewGuard(snap2, nil).IsProtectedGroup("ghost") {
		t.Error("OIDC-only privileged group must be protected")
	}

	for _, p := range []string{"root-admin", "boot"} {
		if !g.IsPrivilegedPrincipal(p) {
			t.Errorf("%s must be privileged", p)
		}
	}
	for _, p := range []string{"agent-infrastructure-antigravity", "agent-alpha-claude"} {
		if g.IsPrivilegedPrincipal(p) {
			t.Errorf("%s must not be privileged", p)
		}
	}
}

func TestRuleRequiresAdmin(t *testing.T) {
	for c := range KnownCapabilities {
		want := c == "policy:admin"
		for _, name := range []string{c, "hive:" + c} {
			if got, why := RuleRequiresAdmin([]string{"task:read", name}); got != want || (why != "") != want {
				t.Errorf("RuleRequiresAdmin(%s) = %v (%q), want %v", name, got, why, want)
			}
		}
	}
	if got, _ := RuleRequiresAdmin([]string{"*"}); !got {
		t.Error("* must require policy:admin")
	}
}

func TestImportRequiresAdmin(t *testing.T) {
	const base = `{
		"groups": {"admin": ["root"], "ops": ["ann"], "workers": ["bot"]},
		"hive": [
			{"team": "*", "principals": ["group:admin", "group:oidc-root"], "capabilities": ["*"]},
			{"team": "*", "principals": ["group:ops"], "capabilities": ["policy:manage"]},
			{"team": "*", "principals": ["bot"], "capabilities": ["task:read"]},
		],
	}`
	const adminRule = `{"team": "*", "principals": ["group:admin", "group:oidc-root"], "capabilities": ["*"]}`
	// current as rows that nobody has marked: importing marks them.
	current := snapOf(t, base)
	flagged := snapOf(t, base)
	for i := range flagged.Groups {
		if flagged.Groups[i].Name == "ops" {
			flagged.Groups[i].Protected = true
		}
	}
	noAdmins := snapOf(t, `{"groups": {"ops": ["ann"]}}`)
	for _, c := range []struct {
		name    string
		current *domain.PolicySnapshot
		doc     string
		replace bool
		want    bool
	}{
		{"merge nothing", current, `{}`, false, false},
		{"merge the same", current, base, false, false},
		{"replace with the same", current, base, true, false},
		{"merge ordinary", current, `{"groups": {"ops": ["ben"], "new": ["x"]}, "hive": [{"team": "*", "principals": ["*", "root"], "capabilities": ["agent:manage", "policy:manage"]}]}`, false, false},
		{"replace ordinary", current, `{"groups": {"admin": ["root"]}, "hive": [` + adminRule + `, {"team": "*", "principals": ["agent:*"], "capabilities": ["role:write"]}]}`, true, false},
		{"add a policy:admin rule", current, `{"hive": [{"team": "*", "principals": ["eve"], "capabilities": ["hive:policy:admin"]}]}`, false, true},
		{"add a * rule", current, `{"hive": [{"team": "x", "principals": ["eve"], "capabilities": ["*"]}]}`, false, true},
		{"add a super-admin", current, `{"groups": {"admin": ["eve"]}}`, false, true},
		{"add to a token group", current, `{"groups": {"oidc-root": ["eve"]}}`, false, true},
		{"add to a flagged group", flagged, `{"groups": {"ops": ["eve"]}}`, false, true},
		{"create the admin group", noAdmins, `{"groups": {"admin": ["eve"]}}`, false, true},
		{"create an empty admin group", noAdmins, `{"groups": {"admin": []}}`, false, true},
		{"drop everything", current, `{}`, true, true},
		{"drop the admin rule", current, `{"groups": {"admin": ["root"]}}`, true, true},
		{"drop the super-admin", current, `{"groups": {"admin": []}, "hive": [` + adminRule + `]}`, true, true},
		{"narrow the admin rule", current, `{"groups": {"admin": ["root"]}, "hive": [{"team": "*", "principals": ["group:admin"], "capabilities": ["*"]}]}`, true, true},
		{"drop a flag", flagged, base, true, true},
	} {
		doc, err := Parse([]byte(c.doc))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		next := BuildImportSnapshot(doc, c.current, ImportOptions{Replace: c.replace})
		if got, why := ImportRequiresAdmin(c.current, next); got != c.want || (why != "") != c.want {
			t.Errorf("%s: ImportRequiresAdmin = %v (%q), want %v", c.name, got, why, c.want)
		}
	}
}

// What a replace import leaves as it is keeps its ID and descriptions.
func TestImport_ReplaceKeepsUnchangedRows(t *testing.T) {
	doc := mustParse(t, `{"groups": {"admin": ["root"]}, "hive": [
		{"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
		{"team": "*", "principals": ["new"], "capabilities": ["task:read"]}]}`)
	current := &domain.PolicySnapshot{
		Groups: []domain.PolicyGroup{{Name: "admin", Description: "owners", Members: []string{"root"}}},
		Rules:  []domain.PolicyRule{{ID: "pr_1", Description: "all", Team: "*", Principals: []string{"group:admin"}, Capabilities: []string{"*"}}},
	}
	next := BuildImportSnapshot(doc, current, ImportOptions{Replace: true})
	if len(next.Groups) != 1 || next.Groups[0].Description != "owners" {
		t.Errorf("groups = %+v", next.Groups)
	}
	if len(next.Rules) != 2 || next.Rules[0].ID != "pr_1" || next.Rules[0].Description != "all" || next.Rules[1].ID == "pr_1" {
		t.Errorf("rules = %+v", next.Rules)
	}
}

type fakeSnapSource struct {
	mu   sync.Mutex
	snap *domain.PolicySnapshot
}

func (f *fakeSnapSource) GetPolicySnapshot(context.Context) (*domain.PolicySnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *f.snap
	return &cp, nil
}

func (f *fakeSnapSource) GetPolicyRevision(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap.Revision, nil
}

func TestDBProvider_RefreshAndWatcher(t *testing.T) {
	src := &fakeSnapSource{snap: &domain.PolicySnapshot{Revision: 1}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := NewDBProvider(ctx, src, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.Current().Can("x", "x", nil, "task:read", "", "") {
		t.Fatal("empty policy must deny")
	}
	src.mu.Lock()
	src.snap = &domain.PolicySnapshot{Revision: 2, Rules: []domain.PolicyRule{{ID: "r", Team: "*", Principals: []string{"x"}, Capabilities: []string{"task:read"}}}}
	src.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for !p.Current().Can("x", "x", nil, "task:read", "", "") {
		if time.Now().After(deadline) {
			t.Fatal("watcher did not pick up revision change")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if p.Revision() != 2 {
		t.Errorf("revision = %d", p.Revision())
	}
	// Refresh follows the database (e.g. after a restore).
	src.mu.Lock()
	src.snap = &domain.PolicySnapshot{Revision: 1}
	src.mu.Unlock()
	if err := p.Refresh(ctx); err != nil || p.Revision() != 1 || p.Current().Can("x", "x", nil, "task:read", "", "") {
		t.Errorf("Refresh did not follow DB: rev=%d err=%v", p.Revision(), err)
	}
}
