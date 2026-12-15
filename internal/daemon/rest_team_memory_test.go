// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

func decode[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return v
}

func TestREST_TeamMemory(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	outsider := &domain.Agent{ID: "outsider", Name: "Out Sider (boxite)", TeamID: teamB.ID}
	for _, err := range []error{e.store.CreateTeam(ctx, teamB), e.store.CreateAgent(ctx, outsider)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	e.tokens["out-tok"] = hiveauth.Identity{Subject: "outsider", Username: "outsider", AuthMethod: "mtls"}
	e.tokens["scoped-tok"] = hiveauth.Identity{Subject: e.agentA.ID, Username: e.agentA.ID, AuthMethod: "api_key", Scopes: []string{"task:read"}}
	e.tokens["memkey-tok"] = hiveauth.Identity{Subject: e.agentA.ID, Username: e.agentA.ID, AuthMethod: "api_key", Scopes: []string{"memory:read"}}
	e.tokens["fake-tok"] = hiveauth.Identity{Subject: "sub-rita", Username: "sub-rita", AuthMethod: "api_key"}
	e.grant(e.opsName, "self", "team:memory:write")
	e.grant("carol", "team-a", "team:manage")

	path := "/v1/teams/" + e.teamA.ID + "/memory"
	body := map[string]any{"title": "Conventions", "content": "be nice"}
	for _, tok := range []string{"agent-tok", "out-tok", "reader-tok"} {
		e.expect(http.StatusForbidden, http.MethodPost, path, tok, body)
	}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/teams/"+teamB.ID+"/memory", "ops-tok", body)
	doc := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, path, "ops-tok", body))
	if doc.Kind != "team_memory" || doc.TeamID != e.teamA.ID || doc.AuthorID != e.opsName || doc.UpdatedBy != e.opsName {
		t.Fatalf("created = %+v", doc)
	}
	e.expect(http.StatusNotFound, http.MethodPost, "/v1/teams/nope/memory", "root-tok", body)

	// Reads: members without any rule, through every endpoint.
	reads := []string{path, "/v1/memory/" + doc.ID, "/v1/documents/" + doc.ID}
	for _, p := range reads {
		for _, tok := range []string{"agent-tok", "memkey-tok", "carol-tok", "root-tok"} {
			e.expect(http.StatusOK, http.MethodGet, p, tok, nil)
		}
		for _, tok := range []string{"out-tok", "reader-tok", "scoped-tok", "fake-tok"} {
			e.expect(http.StatusForbidden, http.MethodGet, p, tok, nil)
		}
	}
	for _, m := range []domain.TeamMember{
		{TeamID: e.teamA.ID, Kind: domain.MemberKindUser, Principal: "sub-rita", Username: "rita"},
		{TeamID: e.teamA.ID, Kind: domain.MemberKindAgent, Principal: "outsider"},
	} {
		if err := e.store.UpsertTeamMember(ctx, &m); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range reads {
		e.expect(http.StatusOK, http.MethodGet, p, "reader-tok", nil)
		e.expect(http.StatusOK, http.MethodGet, p, "out-tok", nil)
		e.expect(http.StatusForbidden, http.MethodGet, p, "fake-tok", nil)
	}

	// Updates record the editor, also through /v1/documents.
	edit := map[string]any{"title": "Conventions", "content": "v2"}
	e.expect(http.StatusForbidden, http.MethodPut, path+"/"+doc.ID, "agent-tok", edit)
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/documents/"+doc.ID, "agent-tok", edit)
	for _, p := range []string{path + "/" + doc.ID, "/v1/documents/" + doc.ID} {
		got := decode[documentResponse](t, e.expect(http.StatusOK, http.MethodPut, p, "carol-tok", edit))
		if got.AuthorID != e.opsName || got.UpdatedBy != "carol" || got.Content != "v2" {
			t.Errorf("updated via %s = %+v", p, got)
		}
		e.expect(http.StatusOK, http.MethodPut, path+"/"+doc.ID, "ops-tok", edit)
	}

	// Another team's path never reaches the document.
	other := "/v1/teams/" + teamB.ID + "/memory/" + doc.ID
	e.expect(http.StatusNotFound, http.MethodPut, other, "root-tok", edit)
	e.expect(http.StatusNotFound, http.MethodDelete, other, "root-tok", nil)

	// Provisioning carries the memory of the primary team only.
	ps := NewProvisioningService(e.store, NewHealthService(), 10)
	if p, err := ps.Resolve(ctx, e.agentA.ID); err != nil || len(p.TeamMemory) != 1 || p.TeamMemory[0].Content != "v2" || len(p.Memory) != 0 {
		t.Errorf("member provisioning = %+v, %v", p, err)
	}
	if p, err := ps.Resolve(ctx, "outsider"); err != nil || len(p.TeamMemory) != 0 {
		t.Errorf("outsider provisioning = %+v, %v", p, err)
	}

	e.expect(http.StatusForbidden, http.MethodDelete, path+"/"+doc.ID, "agent-tok", nil)
	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/documents/"+doc.ID, "agent-tok", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, path+"/"+doc.ID, "ops-tok", nil)
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/memory/"+doc.ID, "root-tok", nil)
}

func TestREST_TeamBasePrompts(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	e.grant("carol", "team-a", "team:manage")
	create := func(want int, tok, name, team string) basePromptResponse {
		t.Helper()
		out := e.expect(want, http.MethodPost, "/v1/base-prompts", tok,
			map[string]any{"name": name, "content": "c", "team_id": team, "priority": -10})
		return decode[basePromptResponse](t, out)
	}
	create(http.StatusForbidden, "carol-tok", "sys", "")
	create(http.StatusForbidden, "carol-tok", "b", teamB.ID)
	create(http.StatusForbidden, "agent-tok", "a", e.teamA.ID)
	create(http.StatusNotFound, "root-tok", "x", "nope")
	a := create(http.StatusCreated, "carol-tok", "a", e.teamA.ID)
	b := create(http.StatusCreated, "root-tok", "b", teamB.ID)
	if a.TeamID != e.teamA.ID {
		t.Fatalf("created = %+v", a)
	}

	// carol can list and read only her team's prompts.
	list := decode[[]basePromptResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/base-prompts?team_id="+e.teamA.ID, "carol-tok", nil))
	if len(list) != 1 || list[0].ID != a.ID {
		t.Errorf("team list = %+v", list)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/base-prompts", "carol-tok", nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/base-prompts/"+a.ID, "carol-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/base-prompts/"+b.ID, "carol-tok", nil)

	// She can edit hers, but not move it out of the team or touch others.
	patch := func(want int, tok, id string, body map[string]any) {
		t.Helper()
		e.expect(want, http.MethodPatch, "/v1/base-prompts/"+id, tok, body)
	}
	patch(http.StatusOK, "carol-tok", a.ID, map[string]any{"content": "v2"})
	patch(http.StatusForbidden, "carol-tok", a.ID, map[string]any{"team_id": ""})
	patch(http.StatusForbidden, "carol-tok", a.ID, map[string]any{"team_id": teamB.ID})
	patch(http.StatusForbidden, "carol-tok", b.ID, map[string]any{"team_id": e.teamA.ID})
	patch(http.StatusForbidden, "carol-tok", "bp_global_bounded", map[string]any{"enabled": false})
	patch(http.StatusUnprocessableEntity, "root-tok", domain.ShutdownHandoffPromptID, map[string]any{"team_id": e.teamA.ID})

	// Team prompts come after system ones, for members only.
	ps := NewProvisioningService(e.store, NewHealthService(), 10)
	names := func() []string {
		t.Helper()
		p, err := ps.Resolve(ctx, e.agentA.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for i, bp := range p.BasePrompts {
			if i > 0 && bp.Priority <= p.BasePrompts[i-1].Priority {
				t.Errorf("priorities not increasing: %+v", p.BasePrompts)
			}
			out = append(out, bp.Name)
		}
		return out
	}
	if got := names(); len(got) != 2 || got[0] != "global-bounded-execution" || got[1] != "a" {
		t.Errorf("prompts = %v", got)
	}
	if err := e.store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: teamB.ID, Kind: domain.MemberKindAgent, Principal: e.agentA.ID}); err != nil {
		t.Fatal(err)
	}
	if got := names(); len(got) != 3 || got[1] != "a" || got[2] != "b" {
		t.Errorf("prompts with second team = %v", got)
	}

	e.expect(http.StatusForbidden, http.MethodDelete, "/v1/base-prompts/"+b.ID, "carol-tok", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/base-prompts/"+a.ID, "carol-tok", nil)
}
