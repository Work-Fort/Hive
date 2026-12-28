// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// TestDBPolicy_AgentReadCapability verifies that agent:read grants read-only
// access to agent listing/lookup and nothing that mutates agents or mints keys.
func TestDBPolicy_AgentReadCapability(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()

	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	other := &domain.Agent{ID: "agent-beta-claude", Name: "agent-beta", TeamID: teamB.ID}
	if err := e.store.CreateAgent(ctx, other); err != nil {
		t.Fatal(err)
	}

	// rita: global agent:read only. agentA: agent:read scoped to its own team.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok",
		map[string]any{"team": "*", "principals": []string{"rita"}, "capabilities": []string{"agent:read"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok",
		map[string]any{"team": "self", "principals": []string{e.agentA.ID}, "capabilities": []string{"agent:read"}})

	r := "reader-tok"
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents", r, nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents?team_id="+teamB.ID, r, nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID, r, nil)
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/agents/no-such-agent", r, nil)

	// Every mutating agent endpoint stays agent:manage-only.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", r,
		map[string]any{"id": "x", "name": "x", "team_id": e.teamA.ID})
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/"+e.agentA.ID, r,
		map[string]any{"name": "renamed", "team_id": e.teamA.ID})
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/agents/"+other.ID, r, nil)
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/"+e.agentA.ID+"/roles", r,
		map[string]any{"roles": []any{}})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents/claim", r,
		map[string]any{"role": "r", "project": "p", "workflow_id": "wf", "lease_ttl_seconds": 60})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents/"+e.agentA.ID+"/release", r,
		map[string]any{"workflow_id": "wf"})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents/"+e.agentA.ID+"/renew", r,
		map[string]any{"workflow_id": "wf", "lease_ttl_seconds": 60})
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/"+e.agentA.ID+"/permissions", r,
		map[string]any{"permissions": []any{}})
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", r,
		map[string]any{"name": "k", "principal": "rita"})
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/api-keys", r, nil)

	// team:"self" scoping: agentA sees its own team only, and itself via /me.
	a := "agent-tok"
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents?team_id="+e.teamA.ID, a, nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents?team_id="+teamB.ID, a, nil)
	for _, got := range decodeJSON[[]agentResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents", a, nil)) {
		if got.TeamID != e.teamA.ID {
			t.Errorf("agentA's list has %s of team %q, want its own team only", got.ID, got.TeamID)
		}
	}
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.opsName, a, nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents/"+other.ID, a, nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me", a, nil)

	// agent:manage still has full read + write.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok",
		map[string]any{"team": "*", "principals": []string{e.opsName}, "capabilities": []string{"agent:manage"}})
	o := "ops-tok"
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents", o, nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+other.ID, o, nil)
	// Creating an agent also adds a team member, which needs team:manage.
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", o,
		map[string]any{"id": "agent-new", "name": "agent-new", "team_id": e.teamA.ID})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok",
		map[string]any{"team": "team-a", "principals": []string{e.opsName}, "capabilities": []string{"team:manage"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", o,
		map[string]any{"id": "agent-new", "name": "agent-new", "team_id": e.teamA.ID, "lead_id": other.ID})
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/agent-new", o,
		map[string]any{"name": "agent-new", "team_id": e.teamA.ID})
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/agents/agent-new", o, nil)
}

func TestREST_AgentLeadTriState(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	tok := "root-tok"
	teamA := e.teamA.ID

	getLead := func(id string) string {
		t.Helper()
		var out agentDetailResponse
		if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+id, tok, nil), &out); err != nil {
			t.Fatal(err)
		}
		return out.LeadID
	}

	// Create with lead_id; response carries LeadID.
	var created agentResponse
	_ = json.Unmarshal(e.expect(http.StatusCreated, http.MethodPost, "/v1/agents", tok,
		map[string]any{"id": "dev", "name": "dev", "team_id": teamA, "lead_id": e.agentA.ID}), &created)
	if created.LeadID != e.agentA.ID {
		t.Fatalf("create LeadID = %q, want %q", created.LeadID, e.agentA.ID)
	}
	e.expect(http.StatusNotFound, http.MethodPost, "/v1/agents", tok,
		map[string]any{"id": "dev2", "name": "dev2", "team_id": teamA, "lead_id": "ghost"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/agents", tok,
		map[string]any{"id": "dev3", "name": "dev3", "team_id": teamA, "lead_id": "dev3"})

	// Give dev a pool assignment; metadata PUTs must preserve it.
	// ClaimAgent picks the lowest free ID, so claim until dev is taken.
	var claimed *domain.Agent
	for i := 0; i < 3; i++ {
		a, err := e.store.ClaimAgent(ctx, "developer", "hive", "wf_keep_"+string(rune('a'+i)), time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if a.ID == "dev" {
			claimed = a
			break
		}
	}
	if claimed == nil {
		t.Fatal("dev was never claimed")
	}
	wantWF := claimed.CurrentWorkflowID

	// Omitted lead_id preserves the lead and the pool assignment.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/dev", tok,
		map[string]any{"name": "dev", "team_id": teamA, "model": "m2"})
	if got := getLead("dev"); got != e.agentA.ID {
		t.Errorf("after omitted lead_id, LeadID = %q, want %q", got, e.agentA.ID)
	}
	if a, _ := e.store.GetAgent(ctx, "dev"); a.CurrentWorkflowID != wantWF || wantWF == "" || a.Model != "m2" {
		t.Errorf("pool assignment/model after PUT = %+v, want workflow %q", a, wantWF)
	}

	// Cycle and missing lead are rejected and leave the lead unchanged.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/"+e.agentA.ID, tok,
		map[string]any{"name": e.agentA.Name, "team_id": teamA, "lead_id": "dev"})
	e.expect(http.StatusNotFound, http.MethodPut, "/v1/agents/dev", tok,
		map[string]any{"name": "dev", "team_id": teamA, "lead_id": "ghost"})
	if got := getLead("dev"); got != e.agentA.ID {
		t.Errorf("after rejected PUT, LeadID = %q", got)
	}

	// lead_id filter.
	var reports []agentResponse
	_ = json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agents?lead_id="+e.agentA.ID, tok, nil), &reports)
	if len(reports) != 1 || reports[0].ID != "dev" {
		t.Errorf("lead_id filter = %+v, want [dev]", reports)
	}

	// Empty string clears.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/dev", tok,
		map[string]any{"name": "dev", "team_id": teamA, "lead_id": ""})
	if got := getLead("dev"); got != "" {
		t.Errorf("after lead_id \"\", LeadID = %q, want empty", got)
	}

	// Provisioning identity carries lead_id.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/dev", tok,
		map[string]any{"name": "dev", "team_id": teamA, "lead_id": e.opsName})
	prov, err := NewProvisioningService(e.store, NewHealthService(), 10).Resolve(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if prov.Agent.LeadID != e.opsName {
		t.Errorf("provisioning Agent.LeadID = %q, want %q", prov.Agent.LeadID, e.opsName)
	}
}
