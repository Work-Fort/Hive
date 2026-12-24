// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestREST_MemorySwitch_Team(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.grant(e.opsName, "self", "team:memory:write")
	e.grant("carol", "team-a", "team:manage")
	e.grant(e.agentA.ID, "self", "memory:write", "role:read", "memory:read")

	agentMem := "/v1/agents/" + e.agentA.ID + "/memory"
	teamMem := "/v1/teams/" + e.teamA.ID + "/memory"
	body := map[string]any{"title": "Note", "content": "remember"}
	own := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, agentMem, "agent-tok", body))
	shared := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, teamMem, "ops-tok", body))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/org/memory", "root-tok", body)

	// Default on, and only team:manage flips it.
	team := decode[teamResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/teams/"+e.teamA.ID, "root-tok", nil))
	if team.Memory != "enabled" {
		t.Fatalf("default memory = %q", team.Memory)
	}
	off := map[string]any{"memory": "disabled"}
	e.expect(http.StatusForbidden, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "agent-tok", off)
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "carol-tok", map[string]any{"memory": "maybe"})
	team = decode[teamResponse](t, e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "carol-tok", off))
	if team.Memory != "disabled" {
		t.Fatalf("memory = %q", team.Memory)
	}

	// Provisioning: no memory at any level, flag set; roles stay.
	prov := decode[domain.ProvisioningResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", "agent-tok", nil))
	if !prov.MemoryDisabled || len(prov.Memory) != 0 || len(prov.TeamMemory) != 0 || len(prov.OrgMemory) != 0 ||
		len(prov.ProjectMemory) != 0 || prov.ReferenceCounts != (domain.ProvisioningReferenceCounts{}) {
		t.Fatalf("provisioning with memory off = %+v", prov)
	}

	// Writes from the agent, and into the team's memory, are refused.
	e.expect(http.StatusConflict, http.MethodPost, agentMem, "agent-tok", body)
	e.expect(http.StatusConflict, http.MethodPut, "/v1/documents/"+own.ID, "agent-tok", body)
	e.expect(http.StatusConflict, http.MethodDelete, "/v1/documents/"+own.ID, "agent-tok", nil)
	e.expect(http.StatusConflict, http.MethodPost, teamMem, "root-tok", body)
	e.expect(http.StatusConflict, http.MethodPut, teamMem+"/"+shared.ID, "root-tok", body)
	e.expect(http.StatusConflict, http.MethodDelete, teamMem+"/"+shared.ID, "root-tok", nil)
	// The agent's memory is refused even when a person writes it.
	e.expect(http.StatusConflict, http.MethodPost, agentMem, "root-tok", body)
	// Organization memory written by a person stays writable.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/org/memory", "root-tok", body)

	// Back on: everything works again.
	e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "carol-tok", map[string]any{"memory": "enabled"})
	prov = decode[domain.ProvisioningResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", "agent-tok", nil))
	if prov.MemoryDisabled || len(prov.Memory) != 1 || len(prov.TeamMemory) != 1 {
		t.Fatalf("provisioning with memory on = %+v", prov)
	}
	e.expect(http.StatusCreated, http.MethodPost, agentMem, "agent-tok", body)
	e.expect(http.StatusNoContent, http.MethodDelete, teamMem+"/"+shared.ID, "root-tok", nil)
}

func TestREST_MemorySwitch_Project(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	e.grant("carol", "team-a", "team:manage")
	e.grant(e.agentA.ID, "self", "memory:write", "role:read", "memory:read")

	p := decode[projectResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/projects", "root-tok",
		map[string]any{"name": "keploria", "team_id": e.teamA.ID}))
	if p.Memory != "enabled" {
		t.Fatalf("default project memory = %q", p.Memory)
	}
	projMem := "/v1/projects/keploria/memory"
	body := map[string]any{"title": "Note", "content": "remember"}
	doc := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, projMem, "root-tok", body))

	agent, err := e.store.GetAgent(ctx, e.agentA.ID)
	if err != nil {
		t.Fatal(err)
	}
	agent.Project = "keploria"
	if err := e.store.UpdateAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}

	off := map[string]any{"memory": "disabled"}
	e.expect(http.StatusForbidden, http.MethodPatch, "/v1/projects/keploria", "agent-tok", off)
	p = decode[projectResponse](t, e.expect(http.StatusOK, http.MethodPatch, "/v1/projects/keploria", "carol-tok", off))
	if p.Memory != "disabled" || p.Name != "keploria" {
		t.Fatalf("project = %+v", p)
	}

	prov := decode[domain.ProvisioningResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", "agent-tok", nil))
	if !prov.MemoryDisabled || len(prov.ProjectMemory) != 0 {
		t.Fatalf("provisioning with project memory off = %+v", prov)
	}
	e.expect(http.StatusConflict, http.MethodPost, "/v1/agents/"+e.agentA.ID+"/memory", "agent-tok", body)
	e.expect(http.StatusConflict, http.MethodPost, projMem, "root-tok", body)
	e.expect(http.StatusConflict, http.MethodDelete, projMem+"/"+doc.ID, "root-tok", nil)
	// The team's other agents keep their memory.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/teams/"+e.teamA.ID+"/memory", "root-tok", body)

	e.expect(http.StatusOK, http.MethodPatch, "/v1/projects/keploria", "carol-tok", map[string]any{"memory": "enabled"})
	e.expect(http.StatusNoContent, http.MethodDelete, projMem+"/"+doc.ID, "root-tok", nil)
}
