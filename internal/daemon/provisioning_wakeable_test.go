// SPDX-License-Identifier: Apache-2.0
package daemon_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

// Provisioning tells the agent whether Hive can wake it again, from the same
// helper the wake uses (see replace.WakeBlocker).
func TestResolve_Wakeable(t *testing.T) {
	store, ps := testSetup(t, 10)
	ctx := context.Background()
	team := seedTeam(t, ctx, store, "t")
	if err := store.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: team}); err != nil {
		t.Fatal(err)
	}
	check := func(wantBlocker string) {
		t.Helper()
		resp, err := ps.Resolve(ctx, "a1")
		if err != nil {
			t.Fatal(err)
		}
		if resp.Wakeable != (wantBlocker == "") || resp.WakeBlocker != wantBlocker {
			t.Fatalf("wakeable = %t, wake_blocker = %q, want %q", resp.Wakeable, resp.WakeBlocker, wantBlocker)
		}
		raw, _ := json.Marshal(resp)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		if _, ok := m["wakeable"]; !ok {
			t.Fatalf("wakeable missing from JSON: %s", raw)
		}
		if _, ok := m["wake_blocker"]; !ok {
			t.Fatalf("wake_blocker missing from JSON: %s", raw)
		}
	}

	// Never set: the nexus backend without --nexus-url.
	check(replace.WakeBlockerNoWakeSpec)
	spec := &domain.AgentWakeSpec{AgentID: "a1", NodeURL: "https://node-1:8377", StateDrive: "a1-state", Cores: 1, MemoryGiB: 1, Tags: []string{"agent"}}
	if err := spec.Normalize(); err != nil {
		t.Fatal(err)
	}
	if err := store.PutAgentWakeSpec(ctx, spec); err != nil {
		t.Fatal(err)
	}
	check(replace.WakeBlockerBackendUnconfigured)

	ps.SetWake(replace.New(replace.Config{Store: store, Node: func(string) (replace.WakeVMs, error) { return nil, nil }}))
	check("")
}
