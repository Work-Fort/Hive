// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"net/http"
	"strings"
	"testing"
)

// An agent cannot change or restart itself, whatever its permissions; it can
// still act on other agents, and people with the same rights are not affected.
func TestREST_AgentCannotChangeItself(t *testing.T) {
	e := newReplaceEnv(t)
	e.grant(e.agentA.ID, "*", "agent:manage", "team:manage")
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "work", "kind": "claude-acp", "credential_ref": "work"})
	self := "/v1/agents/" + e.agentA.ID
	other := "/v1/agents/hive-lead"
	profile := map[string]any{"account": "work", "model": "m1"}
	update := func(id, model string) map[string]any {
		body := map[string]any{"name": id, "team_id": e.teamA.ID, "model": model}
		if id == e.agentA.ID {
			body["name"], body["lead_id"], body["nexus_vm_id"] = e.agentA.Name, "hive-lead", "vm1"
		}
		return body
	}

	refused := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, self + "/replace", nil},
		{http.MethodPut, self + "/switch", map[string]any{"enabled": false}},
		{http.MethodPut, self + "/switch", map[string]any{"enabled": true}},
		{http.MethodPost, self + "/replacement-lock", map[string]any{}},
		{http.MethodDelete, self + "/replacement-lock", nil},
		{http.MethodDelete, self + "/replacement-lock?force=true", nil},
		{http.MethodPost, self + "/recover", nil},
		{http.MethodPut, self + "/verified-state", map[string]any{"image": "img:v1"}},
		{http.MethodPut, self + "/profile", profile},
		{http.MethodPut, self + "/profile", map[string]any{"account": "work", "model": "m1", "apply_immediately": true}},
		{http.MethodDelete, self + "/profile", nil},
		{http.MethodDelete, self + "/profile?apply_immediately=true", nil},
		{http.MethodPut, self, update(e.agentA.ID, "m2")},
		{http.MethodPut, self, map[string]any{"name": e.agentA.Name, "team_id": e.teamA.ID, "lead_id": "", "nexus_vm_id": "vm1"}},
		{http.MethodPut, self, map[string]any{"name": e.agentA.Name, "team_id": e.teamA.ID, "lead_id": "hive-lead", "nexus_vm_id": ""}},
		{http.MethodPut, self, map[string]any{"name": e.agentA.Name, "team_id": e.teamA.ID, "lead_id": "hive-lead", "nexus_vm_id": "vm1", "runtime": "go-adk"}},
		{http.MethodPut, self, map[string]any{"name": e.agentA.Name, "team_id": e.teamA.ID, "lead_id": "hive-lead", "nexus_vm_id": "vm1", "tool_set": "media"}},
		{http.MethodDelete, self, nil},
	}
	for _, c := range refused {
		raw := string(e.expect(http.StatusForbidden, c.method, c.path, "agent-tok", c.body))
		if !strings.Contains(raw, "another agent or a person has to do it") {
			t.Errorf("%s %s: %s", c.method, c.path, raw)
		}
	}

	// Reading and changes that do not touch its container still work.
	e.expect(http.StatusOK, http.MethodGet, self, "agent-tok", nil)
	e.expect(http.StatusOK, http.MethodGet, self+"/profile", "agent-tok", nil)
	e.expect(http.StatusOK, http.MethodGet, self+"/replacements", "agent-tok", nil)
	e.expect(http.StatusOK, http.MethodPut, self, "agent-tok", update(e.agentA.ID, ""))

	// The same agent may act on another agent.
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, other+"/replace", "agent-tok", nil) // no VM, but allowed
	e.expect(http.StatusOK, http.MethodPost, other+"/replacement-lock", "agent-tok", map[string]any{})
	e.expect(http.StatusNoContent, http.MethodDelete, other+"/replacement-lock?force=true", "agent-tok", nil)
	e.expect(http.StatusOK, http.MethodPut, other+"/profile", "agent-tok", profile)
	e.expect(http.StatusOK, http.MethodDelete, other+"/profile", "agent-tok", nil)
	e.expect(http.StatusOK, http.MethodPut, other, "agent-tok", update("hive-lead", "m2"))

	// A person with agent:manage still can.
	e.expect(http.StatusOK, http.MethodPost, self+"/replacement-lock", "carol-tok", map[string]any{})
	e.expect(http.StatusNoContent, http.MethodDelete, self+"/replacement-lock", "carol-tok", nil)
	e.expect(http.StatusOK, http.MethodPut, self+"/profile", "carol-tok", profile)
	e.expect(http.StatusAccepted, http.MethodPost, self+"/replace", "carol-tok", nil)
	e.expect(http.StatusOK, http.MethodPut, self, "carol-tok", update(e.agentA.ID, "m2"))
	e.expect(http.StatusNoContent, http.MethodDelete, other, "agent-tok", nil)
}
