// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestRetiredModels_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root = "root-tok"
	const path = "/v1/catalog/accounts/claude-work/models"
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "claude-work", "kind": "claude-acp", "credential_ref": "claude-work"})
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	models := func(ids ...string) map[string]any {
		ms := []map[string]any{}
		for _, id := range ids {
			ms = append(ms, map[string]any{"id": id})
		}
		return map[string]any{"models": ms}
	}
	complete := func(ids ...string) map[string]any {
		b := models(ids...)
		b["complete"] = true
		return b
	}
	list := func() map[string]discoveredModelResponse {
		t.Helper()
		cat := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodGet, path, root, nil))
		out := map[string]discoveredModelResponse{}
		for _, m := range cat.Models {
			out[m.ID] = m
		}
		return out
	}

	e.expect(http.StatusOK, http.MethodPut, path, root, models("claude-opus-4-6", "claude-opus-5-5", "claude-sonnet-5-5"))
	// Empty partial reports are no-ops; empty complete reports are refused.
	e.expect(http.StatusOK, http.MethodPut, path, root, models())
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, root, complete())
	if got := list(); len(got) != 3 || got["claude-opus-4-6"].UnavailableSince != nil {
		t.Fatalf("after refused = %+v", got)
	}

	// A model used by an agent profile before it is retired.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "claude-opus-4-6"})

	e.expect(http.StatusOK, http.MethodPut, path, root, complete("claude-opus-5-5", "claude-sonnet-5-5"))
	got := list()
	if got["claude-opus-4-6"].UnavailableSince == nil || got["claude-opus-5-5"].UnavailableSince != nil || len(got) != 3 {
		t.Fatalf("after complete = %+v", got)
	}

	// The pinned profile still resolves; saving other fields works and warns;
	// newly selecting the retired model is refused.
	prof := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "claude-opus-4-6", "settings": map[string]any{"temperature": 0.5}}))
	if len(prof.Warnings) != 1 || !strings.Contains(prof.Warnings[0], "no longer offered") {
		t.Errorf("warnings = %v", prof.Warnings)
	}
	if prof.Effective == nil || !prof.Effective.ModelUnavailable {
		t.Errorf("effective = %+v, want model_unavailable", prof.Effective)
	}
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "claude-sonnet-5-5"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "claude-opus-4-6"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", root,
		map[string]any{"account": "claude-work", "model": "claude-opus-4-6"})

	// resolve-candidates skips it.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root, map[string]any{
		"account": "claude-work", "model": "claude-sonnet-5-5", "canonical_model": "claude-opus-4-6"})
	e.expect(http.StatusOK, http.MethodPut, path, root, map[string]any{"models": []map[string]any{
		{"id": "native-old", "canonical_model": "claude-opus-4-6"}}})
	res := decodeJSON[candidatesBody](t, e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", root,
		map[string]any{"agent": "hive-dev"}))
	if candidateIDs(res) != "claude-work:native-old" {
		t.Fatalf("candidates = %v", candidateIDs(res))
	}
	e.expect(http.StatusOK, http.MethodPut, path, root, complete("claude-sonnet-5-5", "claude-opus-5-5"))
	res = decodeJSON[candidatesBody](t, e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", root,
		map[string]any{"agent": "hive-dev"}))
	if candidateIDs(res) != "" {
		t.Fatalf("candidates after retire = %v", candidateIDs(res))
	}

	// A model that is reported again is offered again.
	e.expect(http.StatusOK, http.MethodPut, path, root, models("claude-opus-4-6"))
	if got := list(); got["claude-opus-4-6"].UnavailableSince != nil || got["native-old"].UnavailableSince == nil {
		t.Fatalf("after return = %+v", got)
	}
}

func TestHiddenModels_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root = "root-tok"
	const path = "/v1/catalog/accounts/claude-work/models"
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "claude-work", "kind": "claude-acp", "credential_ref": "claude-work"})
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	report := func(complete bool, ms ...map[string]any) {
		e.expect(http.StatusOK, http.MethodPut, path, root, map[string]any{"models": ms, "complete": complete})
	}
	list := func() map[string]discoveredModelResponse {
		t.Helper()
		cat := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodGet, path, root, nil))
		out := map[string]discoveredModelResponse{}
		for _, m := range cat.Models {
			out[m.ID] = m
		}
		return out
	}

	// Metadata survives a complete report that omits it; an additive report
	// still replaces it.
	report(false, map[string]any{"id": "m-old", "display_name": "Old", "context_window": 200000,
		"default_settings": map[string]any{"temperature": 0.5}, "features": []string{"vision"}}, map[string]any{"id": "m-new"})
	report(true, map[string]any{"id": "m-old"}, map[string]any{"id": "m-new", "display_name": "New"})
	got := list()["m-old"]
	if got.DisplayName != "Old" || got.ContextWindow != 200000 || got.DefaultSettings["temperature"] != 0.5 || len(got.Features) != 1 {
		t.Fatalf("complete wiped metadata: %+v", got)
	}
	report(true, map[string]any{"id": "m-old", "display_name": "Older"}, map[string]any{"id": "m-new"})
	if g := list(); g["m-old"].DisplayName != "Older" || g["m-old"].ContextWindow != 200000 || g["m-new"].DisplayName != "New" {
		t.Fatalf("complete metadata = %+v", g)
	}
	report(false, map[string]any{"id": "m-old"})
	if g := list()["m-old"]; g.DisplayName != "" || g.ContextWindow != 0 {
		t.Fatalf("additive kept metadata: %+v", g)
	}

	// A model of the team's default profile and one of an agent.
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", root,
		map[string]any{"account": "claude-work", "model": "m-old"})
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "m-new"})

	// Hidden presets: a low-ranked one still hides; any priority.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
		map[string]any{"name": "all", "provider_pattern": "*", "model_pattern": "m-*", "priority": 1, "settings": map[string]any{}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
		map[string]any{"name": "hide-old", "provider_pattern": "*", "model_pattern": "m-old|m-ghost", "priority": 900, "hidden": true})
	g := list()
	if !g["m-old"].Hidden || g["m-new"].Hidden || g["m-old"].Preset != "all" {
		t.Fatalf("hidden = %+v", g)
	}
	// A complete report brings it back as reported, but it stays hidden.
	report(true, map[string]any{"id": "m-old"}, map[string]any{"id": "m-new"})
	if g := list(); !g["m-old"].Hidden || g["m-old"].UnavailableSince != nil {
		t.Fatalf("after report = %+v", g["m-old"])
	}

	// The team is flagged and warned; a newly chosen hidden model is refused.
	team := decodeJSON[teamProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/teams/"+e.teamA.ID+"/profile", root, nil))
	if !team.ModelUnavailable {
		t.Errorf("team not flagged: %+v", team)
	}
	saved := decodeJSON[teamProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", root,
		map[string]any{"account": "claude-work", "model": "m-old", "settings": map[string]any{"temperature": 0.2}}))
	if len(saved.Warnings) != 1 || !strings.Contains(saved.Warnings[0], "no longer offered") {
		t.Errorf("team warnings = %v", saved.Warnings)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "m-old"})
	// A hidden model is refused even when the account does not list it; any
	// other unlisted ID can still be typed.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "m-ghost"})
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "m-unlisted"})

	// resolve-candidates skips it.
	e.expect(http.StatusOK, http.MethodPut, path, root, map[string]any{"models": []map[string]any{
		{"id": "m-old", "canonical_model": "canon"}, {"id": "m-new", "canonical_model": "canon"}}})
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "m-new", "canonical_model": "canon"})
	res := decodeJSON[candidatesBody](t, e.expect(http.StatusOK, http.MethodPost, "/v1/profiles/resolve-candidates", root,
		map[string]any{"agent": "hive-dev"}))
	if candidateIDs(res) != "claude-work:m-new" {
		t.Fatalf("candidates = %v", candidateIDs(res))
	}

	// Un-hiding brings it back.
	p := decodeJSON[modelPresetResponse](t, e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/presets/hide-old", root, map[string]any{"hidden": false}))
	if p.Hidden {
		t.Fatalf("preset still hidden: %+v", p)
	}
	if g := list(); g["m-old"].Hidden {
		t.Fatalf("still hidden: %+v", g["m-old"])
	}
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-dev/profile", root,
		map[string]any{"account": "claude-work", "model": "m-old", "canonical_model": "canon"})
}
