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
	for _, name := range []string{"admin", "oidc-root", "agent-operations"} {
		if !prot[name] {
			t.Errorf("group %s not auto-protected", name)
		}
	}
	if prot["workers"] {
		t.Error("workers should not be protected")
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

	for _, name := range []string{"admin", "oidc-root", "agent-operations", "admin"} {
		if !g.IsProtectedGroup(name) {
			t.Errorf("%s should be protected", name)
		}
	}
	if !g.IsProtectedGroup("workers") {
		t.Error("workers lists root-admin, so it should be protected")
	}
	if g.IsProtectedGroup("helpers") {
		t.Error("helpers should not be protected")
	}
	// Protection by reference alone (no DB row / flag).
	snap2 := &domain.PolicySnapshot{Rules: []domain.PolicyRule{{Team: "*", Principals: []string{"group:ghost"}, Capabilities: []string{"*"}}}}
	if !NewGuard(snap2, nil).IsProtectedGroup("ghost") {
		t.Error("OIDC-only privileged group must be protected")
	}

	if !g.IsProtectedPrincipal("root-admin") || !g.IsProtectedPrincipal("boot") {
		t.Error("root-admin (admin group) and boot (bootstrap) must be protected")
	}
	if g.IsProtectedPrincipal("agent-infrastructure-antigravity") {
		t.Error("policy:manage holder is not a protected (super-admin) principal")
	}
	if !g.IsPrivilegedPrincipal("agent-infrastructure-antigravity") {
		t.Error("policy:manage holder must be privileged")
	}
	if g.IsPrivilegedPrincipal("agent-alpha-claude") {
		t.Error("worker must not be privileged")
	}

	cases := []struct {
		principals, caps []string
		admin            bool
	}{
		{[]string{"group:helpers"}, []string{"task:read"}, false},
		{[]string{"agent-beta-claude"}, []string{"task:read"}, false},
		{[]string{"group:workers"}, []string{"task:read"}, true}, // lists root-admin
		{[]string{"agent-infrastructure-antigravity"}, []string{"task:read"}, true},
		{[]string{"agent-infra*"}, []string{"task:read"}, true},
		{[]string{"*"}, []string{"task:read"}, true},
		{[]string{"agent:*"}, []string{"task:read"}, true},
		{[]string{"user:*"}, []string{"task:read"}, true},
		{[]string{"group:workers"}, []string{"*"}, true},
		{[]string{"group:workers"}, []string{"policy:manage"}, true},
		{[]string{"root-admin"}, []string{"task:read"}, true},
		{[]string{"group:admin"}, []string{"task:read"}, true},
		{[]string{"group:agent-operations"}, []string{"task:read"}, true},
	}
	for _, c := range cases {
		if got, _ := g.RuleRequiresAdmin("*", c.principals, c.caps); got != c.admin {
			t.Errorf("RuleRequiresAdmin(%v, %v) = %v, want %v", c.principals, c.caps, got, c.admin)
		}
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
