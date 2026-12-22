// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	flowv1 "github.com/Work-Fort/Proto/gen/go/workfort/flow/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flow"
)

// agentHolds answers hold lookups like Flow, per agent; others are clear.
type agentHolds struct {
	mu      sync.Mutex
	answers map[string]flow.HoldResult
	lookups []string
}

func (h *agentHolds) ActiveHold(_ context.Context, agentID string) flow.HoldResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lookups = append(h.lookups, agentID)
	if r, ok := h.answers[agentID]; ok {
		return r
	}
	return flow.HoldResult{State: flow.HoldClear}
}

func (h *agentHolds) set(agentID string, r flow.HoldResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answers[agentID] = r
}

// A team profile change with apply_immediately restarts the team's agents,
// but not one that Flow holds or whose hold lookup fails: those are listed in
// held_agents, distinct from failures, and nothing is queued for them. Their
// peers are restarted as usual, and a later change picks a released agent up.
func TestREST_TeamProfileSkipsHeldAgents(t *testing.T) {
	e := newReplaceEnv(t)
	ctx := context.Background()
	holds := &agentHolds{answers: map[string]flow.HoldResult{}}
	e.svc.Holds = holds
	e.provisioning.Profiles().OnRestartHold(e.svc.RestartHoldSkip)

	beta := &domain.Agent{ID: "agent-beta", Name: "agent-beta", TeamID: e.teamA.ID, NexusVMID: "vm2"}
	gamma := &domain.Agent{ID: "agent-gamma", Name: "agent-gamma", TeamID: e.teamA.ID, NexusVMID: "vm3"}
	for _, a := range []*domain.Agent{beta, gamma} {
		if err := e.store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"claude-work", "claude-two"} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
			map[string]any{"name": name, "kind": "claude-acp", "credential_ref": "work"})
	}
	holds.set(e.agentA.ID, flow.HoldResult{State: flow.HoldHeld, Hold: &flowv1.Hold{
		HoldId: "hld_alpha", Generation: 2, State: "holding", Reason: "check its work",
		Target: &flowv1.HoldTarget{Kind: "agent", Id: e.agentA.ID},
	}})
	holds.set(beta.ID, flow.HoldResult{State: flow.HoldUnavailable, Err: errors.New("Flow answered HTTP 503")})

	path := "/v1/teams/" + e.teamA.ID + "/profile"
	out := decodeJSON[teamProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, path, "root-tok",
		map[string]any{"account": "claude-work", "model": "opus", "apply_immediately": true}))
	got := map[string]heldAgentResponse{}
	for _, h := range out.HeldAgents {
		got[h.AgentID] = h
	}
	if len(got) != 2 {
		t.Fatalf("held_agents = %+v", out.HeldAgents)
	}
	if a := got[e.agentA.ID]; a.HoldCheck != "held" || a.HoldID != "hld_alpha" || a.AgentName != "agent-alpha" || !strings.Contains(a.Detail, "generation 2") {
		t.Errorf("alpha = %+v", a)
	}
	if b := got[beta.ID]; b.HoldCheck != "unavailable" || b.HoldID != "" || !strings.Contains(b.Detail, "HTTP 503") {
		t.Errorf("beta = %+v", b)
	}
	replacements := func(id string) int {
		t.Helper()
		list, err := e.store.ListAgentReplacements(ctx, id, 50)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	if replacements(e.agentA.ID) != 0 || replacements(beta.ID) != 0 || replacements(gamma.ID) != 1 {
		t.Errorf("replacements alpha %d beta %d gamma %d, want 0 0 1", replacements(e.agentA.ID), replacements(beta.ID), replacements(gamma.ID))
	}
	// The held agents' revision moved (the team default changed for them),
	// but no restart was requested.
	for _, id := range []string{e.agentA.ID, beta.ID} {
		rev, err := e.store.GetProfileRevision(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if rev.ProfileRevision == 0 || rev.RestartRequestedRevision == rev.ProfileRevision {
			t.Errorf("%s revision = %+v", id, rev)
		}
	}
	// The lead has no VM: never looked up.
	for _, id := range holds.lookups {
		if id == "hive-lead" {
			t.Error("looked up an agent without a VM")
		}
	}

	// Released: the next change restarts alpha. Nothing restarted it before.
	holds.set(e.agentA.ID, flow.HoldResult{State: flow.HoldClear})
	if replacements(e.agentA.ID) != 0 {
		t.Fatal("a released agent was restarted without a fresh change")
	}
	out = decodeJSON[teamProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, path, "root-tok",
		map[string]any{"account": "claude-two", "model": "opus", "apply_immediately": true}))
	if len(out.HeldAgents) != 1 || out.HeldAgents[0].AgentID != beta.ID {
		t.Errorf("held_agents after release = %+v", out.HeldAgents)
	}
	if replacements(e.agentA.ID) != 1 {
		t.Errorf("released agent not restarted by the fresh change")
	}

	// Without apply_immediately nothing is restarted and nothing is looked up.
	n := len(holds.lookups)
	out = decodeJSON[teamProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, path, "root-tok",
		map[string]any{"account": "claude-work", "model": "opus"}))
	if len(out.HeldAgents) != 0 || len(holds.lookups) != n {
		t.Errorf("staged change: held %+v, lookups %d -> %d", out.HeldAgents, n, len(holds.lookups))
	}
}
