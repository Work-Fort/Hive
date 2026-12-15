// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const myHandoff = "/v1/agents/me/handoff"

// newHandoffEnv has a "writer" and a read-only "reader" on team-a, and an
// "outsider" with the writer's capabilities on team-b.
func newHandoffEnv(t *testing.T) *dbPolicyEnv {
	t.Helper()
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	for id, team := range map[string]string{"writer": e.teamA.ID, "reader": e.teamA.ID, "outsider": teamB.ID} {
		if err := e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: team}); err != nil {
			t.Fatal(err)
		}
		e.tokens[id] = hiveauth.Identity{Subject: id, Username: id, AuthMethod: "mtls"}
	}
	e.tokens["writer-read-scope"] = hiveauth.Identity{Subject: "writer", Username: "writer", AuthMethod: "apikey", Scopes: []string{"memory:read"}}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok", map[string]any{
		"team": "self", "principals": []string{"writer", "outsider"}, "capabilities": []string{"role:read", "memory:read", "memory:write"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok", map[string]any{
		"team": "self", "principals": []string{"reader"}, "capabilities": []string{"role:read", "memory:read"}})
	return e
}

func TestHandoff_CRUD(t *testing.T) {
	e := newHandoffEnv(t)
	body := func(s string) map[string]any { return map[string]any{"content": s} }

	e.expect(http.StatusNotFound, http.MethodGet, myHandoff, "writer", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, myHandoff, "writer", nil)

	put := decodeJSON[handoffResponse](t, e.expect(http.StatusOK, http.MethodPut, myHandoff, "writer", body("  # Next\n- run tests \n")))
	if put.AgentID != "writer" || put.Content != "# Next\n- run tests" || put.UpdatedAt.IsZero() {
		t.Fatalf("put = %+v", put)
	}
	// Both paths address the same slot, and reading keeps it.
	for _, path := range []string{myHandoff, "/v1/agents/writer/handoff", myHandoff} {
		got := decodeJSON[handoffResponse](t, e.expect(http.StatusOK, http.MethodGet, path, "writer", nil))
		if got != put {
			t.Fatalf("GET %s = %+v, want %+v", path, got, put)
		}
	}

	// Content limits: the size applies to the trimmed bytes.
	limit := strings.Repeat("x", domain.MaxHandoffBytes)
	for _, path := range []string{myHandoff, "/v1/agents/writer/handoff"} {
		for _, bad := range []any{body(""), body(" \n\t"), body(limit + "x"), body(strings.Repeat("é", domain.MaxHandoffBytes/2+1)), body("a\x00b"), map[string]any{}} {
			e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, "writer", bad)
		}
	}
	if got := decodeJSON[handoffResponse](t, e.expect(http.StatusOK, http.MethodGet, myHandoff, "writer", nil)); got != put {
		t.Fatalf("rejected puts changed the handoff: %+v", got)
	}
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/writer/handoff", "writer", body(limit+"\n"))

	for range 2 {
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/agents/writer/handoff", "writer", nil)
	}
	e.expect(http.StatusNotFound, http.MethodGet, myHandoff, "writer", nil)
}

func TestHandoff_Authz(t *testing.T) {
	e := newHandoffEnv(t)
	body := map[string]any{"content": "note"}
	const target = "/v1/agents/writer/handoff"
	e.expect(http.StatusOK, http.MethodPut, myHandoff, "writer", body)

	for _, tc := range []struct {
		token, path   string
		get, put, del int
	}{
		{"", target, 401, 401, 401},
		{"", myHandoff, 401, 401, 401},
		{"outsider", target, 403, 403, 403},
		{"reader", target, 200, 403, 403},
		{"reader", myHandoff, 404, 403, 403},
		{"agent-tok", target, 403, 403, 403},
		{"writer-read-scope", myHandoff, 200, 403, 403},
		{"root-tok", target, 200, 200, 204},
		// An authenticated caller without an agent record.
		{"root-tok", myHandoff, 404, 404, 404},
		{"root-tok", "/v1/agents/missing/handoff", 404, 404, 404},
		// Unprivileged callers cannot probe which agents exist.
		{"outsider", "/v1/agents/missing/handoff", 403, 403, 403},
	} {
		e.expect(tc.get, http.MethodGet, tc.path, tc.token, nil)
		e.expect(tc.put, http.MethodPut, tc.path, tc.token, body)
		e.expect(tc.del, http.MethodDelete, tc.path, tc.token, nil)
	}
}

func TestHandoff_Provisioning(t *testing.T) {
	e := newHandoffEnv(t)
	const path = "/v1/agents/me/provisioning"
	const promptPath = "/v1/base-prompts/" + domain.ShutdownHandoffPromptID
	provision := func() (map[string]any, *domain.ProvisioningResponse) {
		t.Helper()
		raw := e.expect(http.StatusOK, http.MethodGet, path, "writer", nil)
		resp := decodeJSON[domain.ProvisioningResponse](t, raw)
		for _, b := range resp.BasePrompts {
			if b.ID == domain.ShutdownHandoffPromptID {
				t.Error("shutdown prompt leaked into base_prompts")
			}
		}
		if len(resp.Memory) != 0 {
			t.Errorf("memory = %+v, want none", resp.Memory)
		}
		return decodeJSON[map[string]any](t, raw), &resp
	}

	fields, resp := provision()
	if _, ok := fields["handoff"]; ok {
		t.Error("handoff present without a saved handoff")
	}
	if !strings.Contains(resp.ShutdownHandoffPrompt, "hive handoff set --content-file -") {
		t.Errorf("seeded shutdown prompt = %q", resp.ShutdownHandoffPrompt)
	}

	e.expect(http.StatusOK, http.MethodPut, myHandoff, "writer", map[string]any{"content": "resume here"})
	for range 2 {
		if _, resp = provision(); resp.Handoff == nil || resp.Handoff.Content != "resume here" || resp.Handoff.UpdatedAt.IsZero() {
			t.Fatalf("handoff = %+v", resp.Handoff)
		}
	}

	// The prompt can be edited and disabled live.
	e.expect(http.StatusOK, http.MethodPatch, promptPath, "root-tok", map[string]any{"content": "custom"})
	if _, resp = provision(); resp.ShutdownHandoffPrompt != "custom" {
		t.Errorf("edited prompt = %q", resp.ShutdownHandoffPrompt)
	}
	e.expect(http.StatusOK, http.MethodPatch, promptPath, "root-tok", map[string]any{"enabled": false})
	if fields, _ = provision(); fields["shutdown_handoff_prompt"] != nil {
		t.Errorf("disabled prompt = %v", fields["shutdown_handoff_prompt"])
	}
	e.expect(http.StatusNoContent, http.MethodDelete, promptPath, "root-tok", nil)
	if fields, _ = provision(); fields["shutdown_handoff_prompt"] != nil {
		t.Errorf("deleted prompt = %v", fields["shutdown_handoff_prompt"])
	}
}
