// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestParse_SharedAndStrict(t *testing.T) {
	// Unknown top-level keys (channels, acls) must be ignored.
	raw := []byte(`// shared policy
	{
	  "groups": {
	    "admin": ["alice"],
	    "agent-build": ["agent-builder-claude"],
	  },
	  "channels": [
	    {"channel": "*", "read": ["group:admin"]},
	  ],
	  "acls": [],
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["group:agent-build"], "capabilities": ["role:read", "memory:read", "memory:write"]},
	  ],
	}`)
	pol, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse shared policy: %v", err)
	}
	if len(pol.Groups) != 2 || len(pol.Hive) != 2 {
		t.Fatalf("unexpected parsed counts: groups=%d hive=%d", len(pol.Groups), len(pol.Hive))
	}

	// Unknown field inside a hive rule must still fail strictly.
	badRule := []byte(`{"hive": [{"team": "*", "principals": ["alice"], "capabilities": ["*"], "extra": true}]}`)
	if _, err := Parse(badRule); err == nil {
		t.Fatal("expected unknown field inside hive rule to fail")
	}

	// Unknown capability must fail.
	badCap := []byte(`{"hive": [{"team": "*", "principals": ["alice"], "capabilities": ["bogus:cap"]}]}`)
	if _, err := Parse(badCap); err == nil {
		t.Fatal("expected unknown capability to fail")
	}
}

func TestPolicy_CanAndSelfSemantics(t *testing.T) {
	pol, err := Parse([]byte(`{
	  "groups": {
	    "agent-ops": ["agent-hive-antigravity", "agent-unassigned"],
	  },
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["group:agent-ops"], "capabilities": ["role:read", "memory:read", "memory:write", "task:read", "task:write"]},
	    {"team": "ops-*", "principals": ["svc-flow"], "capabilities": ["agent:manage", "task:read"]},
	  ],
	}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	// OIDC admin group (delivered from LLDAP/OIDC groups claim, not listed in policy groups).
	if !pol.Can("sub-1", "bob", []string{"admin"}, "team:manage", "", "") {
		t.Error("OIDC group:admin should be allowed global team:manage")
	}

	// mTLS agent gets group from policy groups and matches team: "self" on its own team.
	if !pol.Can("agent-hive-antigravity", "agent-hive-antigravity", nil, "task:write", "core", "core") {
		t.Error("agent should be allowed task:write on own team")
	}
	if pol.Can("agent-hive-antigravity", "agent-hive-antigravity", nil, "task:write", "other", "core") {
		t.Error("agent should be denied task:write on other team")
	}
	if pol.Can("agent-hive-antigravity", "agent-hive-antigravity", nil, "team:manage", "core", "core") {
		t.Error("agent should be denied ungranted capability on own team")
	}

	// Unassigned agent (callerTeam == "") gets NO team rights from team: "self".
	if pol.Can("agent-unassigned", "agent-unassigned", nil, "task:read", "core", "") {
		t.Error("unassigned agent must be denied team:self on core")
	}
	if pol.Can("agent-unassigned", "agent-unassigned", nil, "role:read", "", "") {
		t.Error("unassigned agent must be denied team:self when targetTeam is empty")
	}

	// Glob team match.
	if !pol.Can("svc-flow", "svc-flow", nil, "agent:manage", "ops-alpha", "") {
		t.Error("svc-flow should match ops-* glob")
	}
	if pol.Can("svc-flow", "svc-flow", nil, "agent:manage", "eng-beta", "") {
		t.Error("svc-flow should not match eng-beta")
	}

	// Default deny for unknown caller.
	if pol.Can("stranger", "stranger", nil, "role:read", "core", "core") {
		t.Error("stranger should be denied")
	}

	// EffectiveGroups merges token + policy groups sorted and deduplicated.
	eff := pol.EffectiveGroups("agent-hive-antigravity", "agent-hive-antigravity", []string{"extra", "agent-ops"})
	if !slices.Equal(eff, []string{"agent-ops", "extra"}) {
		t.Errorf("EffectiveGroups = %v, want [agent-ops extra]", eff)
	}
}

func TestReloader_AtomicRenameAndInvalidRetention(t *testing.T) {
	dir := t.TempDir()
	polPath := filepath.Join(dir, "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{"hive": [{"team": "*", "principals": ["alice"], "capabilities": ["role:read"]}]}`), 0o600); err != nil {
		t.Fatalf("write initial policy: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rel, err := NewReloader(ctx, polPath, 20*time.Millisecond)
	if err != nil {
		t.Fatalf("NewReloader: %v", err)
	}
	defer rel.Close()
	changes := make(chan bool, 10)
	rel.OnChange(func() { changes <- rel.Current().Can("bob", "bob", nil, "task:read", "t", "") })

	if !rel.Current().Can("alice", "alice", nil, "role:read", "", "") {
		t.Fatal("initial policy should allow alice")
	}

	// Atomic rename swap.
	tmpPath := filepath.Join(dir, "permissions.hujson.tmp")
	if err := os.WriteFile(tmpPath, []byte(`{"hive": [{"team": "*", "principals": ["bob"], "capabilities": ["task:read"]}]}`), 0o600); err != nil {
		t.Fatalf("write tmp policy: %v", err)
	}
	if err := os.Rename(tmpPath, polPath); err != nil {
		t.Fatalf("rename policy: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rel.Current().Can("bob", "bob", nil, "task:read", "t", "") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !rel.Current().Can("bob", "bob", nil, "task:read", "t", "") {
		t.Fatal("policy did not hot-reload after atomic rename")
	}

	// Invalid update must retain previous valid policy.
	if err := os.WriteFile(polPath, []byte(`{invalid`), 0o600); err != nil {
		t.Fatalf("write invalid policy: %v", err)
	}
	if err := rel.Reload(); err == nil {
		t.Fatal("expected Reload on invalid policy to return error")
	}
	if !rel.Current().Can("bob", "bob", nil, "task:read", "t", "") {
		t.Fatal("previous valid policy must remain active after failed reload")
	}
	// Told once, after the swap, and not of the invalid file.
	select {
	case active := <-changes:
		if !active || len(changes) != 0 {
			t.Errorf("told with the new policy active: %v, %d more times", active, len(changes))
		}
	case <-time.After(2 * time.Second):
		t.Error("not told of the change")
	}
}

func TestRunTests(t *testing.T) {
	pol, err := Parse([]byte(`{
	  "groups": {"admin": ["alice"]},
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["agent-a"], "capabilities": ["memory:read"]},
	  ],
	}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	results, err := RunTests(pol, []byte(`{
	  "tests": [
	    {"name": "admin allowed", "username": "alice", "team": "any", "capability": "team:manage", "expect": "allow"},
	    {"name": "self allowed", "username": "agent-a", "caller_team": "t1", "team": "t1", "capability": "memory:read", "expect": "allow"},
	    {"name": "unassigned denied", "username": "agent-a", "team": "t1", "capability": "memory:read", "expect": "deny"},
	  ]
	}`))
	if err != nil {
		t.Fatalf("RunTests: %v", err)
	}
	for _, r := range results {
		if !r.Passed {
			t.Errorf("test %q failed: got %s want %s", r.Name, r.Got, r.Want)
		}
	}
}

func TestAgentReadCapability_KnownAndNonPrivileged(t *testing.T) {
	if _, ok := KnownCapabilities["agent:read"]; !ok {
		t.Fatal("agent:read must be a known capability")
	}
	if IsPrivilegedCapability("agent:read") {
		t.Fatal("agent:read must not be privileged")
	}
	pol, err := Parse([]byte(`{"hive": [{"team": "self", "principals": ["sharkfin"], "capabilities": ["agent:read"]}]}`))
	if err != nil {
		t.Fatalf("Parse agent:read rule: %v", err)
	}
	if len(pol.Hive) != 1 {
		t.Fatalf("unexpected rules: %+v", pol.Hive)
	}
}

func TestUsageReadCapability(t *testing.T) {
	pol, err := Parse([]byte(`{"hive": [
		{"team": "*", "principals": ["pylon"], "capabilities": ["usage:read"]},
		{"team": "*", "principals": ["pylon-alias"], "capabilities": ["hive:usage:read"]},
		{"team": "*", "principals": ["admin"], "capabilities": ["*"]},
		{"team": "*", "principals": ["reader"], "capabilities": ["agent:read", "team:read"]},
		{"team": "team-a", "principals": ["scoped"], "capabilities": ["usage:read"]},
		{"team": "self", "principals": ["scoped"], "capabilities": ["usage:read"]}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		who, capability string
		want            bool
	}{
		{"pylon", "usage:read", true},
		{"pylon-alias", "usage:read", true},
		{"admin", "usage:read", true},
		{"reader", "usage:read", false},
		{"scoped", "usage:read", false},
		{"nobody", "usage:read", false},
		// usage:read gives nothing else.
		{"pylon", "agent:read", false},
		{"pylon", "team:read", false},
		{"reader", "agent:read", true},
	} {
		// The snapshot is Fort-wide: no target team, whatever the caller's.
		if got := pol.Can(c.who, c.who, nil, c.capability, "", "team-a"); got != c.want {
			t.Errorf("%s %s = %v, want %v", c.who, c.capability, got, c.want)
		}
	}
	if IsPrivilegedCapability("usage:read") {
		t.Error("usage:read must not be privileged")
	}
}
