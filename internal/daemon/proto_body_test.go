// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// Request bodies read with the generated types accept what the wire helpers
// write (Proto service-calls.md, "Adopting a type"): an integer as a JSON
// string, fields left out at their default, and fields Hive doesn't know.
func TestProtoBody_ReadsWireBodies(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	agent := "/v1/agents/" + e.agentA.ID

	// Wake spec: int32 fields as strings, an unknown field.
	e.expect(http.StatusOK, http.MethodPut, agent+"/wake-spec", "root-tok", map[string]any{
		"cores": "2", "memory_gib": 3, "drives": []any{map[string]any{"id": "ws", "read_only": true}},
		"field_from_a_newer_flow": map[string]any{"x": 1},
	})
	var spec struct {
		Cores     int `json:"cores"`
		MemoryGiB int `json:"memory_gib"`
		Drives    []struct {
			ID       string `json:"id"`
			ReadOnly bool   `json:"read_only"`
		} `json:"drives"`
		SecretsDriveReadOnly bool `json:"secrets_drive_read_only"`
	}
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, agent+"/wake-spec", "root-tok", nil), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Cores != 2 || spec.MemoryGiB != 3 || len(spec.Drives) != 1 || spec.Drives[0].ID != "ws" || !spec.Drives[0].ReadOnly {
		t.Errorf("wake spec = %+v", spec)
	}
	if !spec.SecretsDriveReadOnly {
		t.Error("secrets_drive_read_only left out must stay true")
	}
	e.expect(http.StatusOK, http.MethodPut, agent+"/wake-spec", "root-tok", map[string]any{
		"cores": 1, "memory_gib": 1, "secrets_drive_read_only": false,
	})
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, agent+"/wake-spec", "root-tok", nil), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.SecretsDriveReadOnly {
		t.Error("secrets_drive_read_only false must be kept")
	}
	// Still validated: a too long string, a wrong type.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, agent+"/wake-spec", "root-tok", map[string]any{
		"cores": 1, "memory_gib": 1, "root_size": "0123456789012345678901234567890123456789",
	})
	if code, out := e.do(http.MethodPut, agent+"/wake-spec", "root-tok", map[string]any{"cores": "many", "memory_gib": 1}); code < 400 || code > 499 {
		t.Errorf("cores many = %d %s", code, out)
	}

	// Claim and renew: lease_ttl_seconds as a string; the minimum stays.
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/agents/claim", "root-tok",
		map[string]any{"role": "r", "project": "p", "workflow_id": "wf", "lease_ttl_seconds": "0"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/agents/claim", "root-tok",
		map[string]any{"project": "p", "workflow_id": "wf", "lease_ttl_seconds": 60})
	if code, out := e.do(http.MethodPost, "/v1/agents/claim", "root-tok",
		map[string]any{"role": "r", "project": "p", "workflow_id": "wf", "lease_ttl_seconds": "60", "newer": true}); code == http.StatusBadRequest || code == http.StatusUnprocessableEntity {
		t.Errorf("claim with a string lease = %d %s", code, out)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, agent+"/renew", "root-tok",
		map[string]any{"workflow_id": "wf"})

	// API key: a ProtoJSON timestamp and an unknown field.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "root-tok", map[string]any{
		"name": "k", "principal": e.agentA.ID, "scopes": []string{"task:read"},
		"expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano), "newer": "x",
	})

	// Authz check: an unknown field, the resource type still checked.
	e.expect(http.StatusOK, http.MethodPost, "/v1/authz/check", "root-tok",
		map[string]any{"capability": "agent:read", "newer": 1})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/authz/check", "root-tok",
		map[string]any{"capability": "agent:read", "resource": map[string]any{"type": "planet"}})

	// Wake: every field optional; the body may be left out.
	if code, out := e.do(http.MethodPost, agent+"/wake", "root-tok", map[string]any{"reason": "r", "newer": 1}); code == http.StatusBadRequest || code == http.StatusUnprocessableEntity {
		t.Errorf("wake = %d %s", code, out)
	}
	if code, out := e.do(http.MethodPost, agent+"/wake", "root-tok", nil); code == http.StatusBadRequest || code == http.StatusUnprocessableEntity {
		t.Errorf("wake without a body = %d %s", code, out)
	}
}
