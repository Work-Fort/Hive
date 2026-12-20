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
	// An empty complete report is refused and changes nothing.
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
	if len(prof.Warnings) != 1 || !strings.Contains(prof.Warnings[0], "no longer available") {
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
