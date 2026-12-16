// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

type createRolloutResp struct {
	Preview rolloutPreviewResponse `json:"preview"`
	Rollout *rolloutResponse       `json:"rollout"`
}

func TestREST_AccountRollouts(t *testing.T) {
	e := newReplaceEnv(t)
	ctx := context.Background()
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok", map[string]any{"name": "work", "kind": "claude-acp", "credential_ref": "work"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok", map[string]any{"name": "agy", "kind": "agy-acp"})
	if _, err := e.store.AddDiscoveredModels(ctx, "agy", []domain.DiscoveredModel{{ModelID: "gemini-pro"}}, 100); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{e.agentA.ID, e.opsName, "hive-lead"} {
		e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+id+"/profile", "root-tok", map[string]any{"account": "work", "model": "m1"})
	}
	e.grant(e.opsName, e.teamA.Name, "agent:manage")
	const path = "/v1/account-rollouts"
	dry := map[string]any{"all": true, "account": "agy", "dry_run": true}

	// agent:manage on every team is needed, even to preview.
	for _, tok := range []string{"reader-tok", "agent-tok", "lead-tok"} {
		e.expect(http.StatusForbidden, http.MethodPost, path, tok, dry)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, path, "carol-tok", map[string]any{"all": true, "account": "nope", "dry_run": true})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, path, "carol-tok", map[string]any{"all": true, "account": "agy", "model": "nope", "dry_run": true})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, path, "carol-tok", map[string]any{"account": "agy", "dry_run": true})

	res := decodeJSON[createRolloutResp](t, e.expect(http.StatusOK, http.MethodPost, path, "carol-tok", dry))
	p := res.Preview
	if res.Rollout != nil || p.Switch != 1 || p.Update != 2 || p.Skip != 0 || p.DefaultModel != "gemini-pro" || !p.RequiresConfirmation || p.Danger == "" {
		t.Errorf("preview = %+v", p)
	}
	// The infrastructure agent goes last and is offered as a fallback.
	if last := p.Agents[len(p.Agents)-1]; last.AgentID != e.opsName || len(p.FallbackCandidates) != 1 || p.FallbackCandidates[0] != e.opsName {
		t.Errorf("fallback = %v, last = %+v", p.FallbackCandidates, last)
	}

	// The caller itself is skipped, which leaves a fallback.
	res = decodeJSON[createRolloutResp](t, e.expect(http.StatusOK, http.MethodPost, path, "ops-tok", dry))
	if p := res.Preview; p.RequiresConfirmation || p.Skip != 1 {
		t.Errorf("preview by an agent = %+v", p)
	}

	start := map[string]any{"all": true, "account": "agy"}
	if raw := string(e.expect(http.StatusUnprocessableEntity, http.MethodPost, path, "carol-tok", start)); !strings.Contains(raw, "Confirm") {
		t.Errorf("unconfirmed = %s", raw)
	}
	start["confirm_all_agents"] = true
	res = decodeJSON[createRolloutResp](t, e.expect(http.StatusCreated, http.MethodPost, path, "carol-tok", start))
	r := res.Rollout
	if r == nil || r.State != "running" || r.Total != 3 || r.Switched != 0 || r.Actor != "carol" || !r.Confirmed || len(r.Agents) != 3 {
		t.Fatalf("rollout = %+v", r)
	}

	// One at a time; dry runs stay allowed.
	if raw := string(e.expect(http.StatusConflict, http.MethodPost, path, "root-tok", start)); !strings.Contains(raw, r.ID) {
		t.Errorf("second rollout = %s", raw)
	}
	e.expect(http.StatusOK, http.MethodPost, path, "root-tok", dry)

	got := decodeJSON[rolloutResponse](t, e.expect(http.StatusOK, http.MethodGet, path+"/active", "reader-tok", nil))
	if got.ID != r.ID || len(got.Agents) != 3 || got.Agents[0].Status != "waiting" {
		t.Errorf("active = %+v", got)
	}
	e.expect(http.StatusForbidden, http.MethodGet, path+"/active", "agent-tok", nil)
	if list := decodeJSON[[]rolloutResponse](t, e.expect(http.StatusOK, http.MethodGet, path, "reader-tok", nil)); len(list) != 1 || list[0].Agents != nil {
		t.Errorf("list = %+v", list)
	}

	e.expect(http.StatusForbidden, http.MethodPost, path+"/active/pause", "reader-tok", nil)
	if got := decodeJSON[rolloutResponse](t, e.expect(http.StatusOK, http.MethodPost, path+"/active/pause", "carol-tok", nil)); got.State != "paused" {
		t.Errorf("paused = %+v", got)
	}
	got = decodeJSON[rolloutResponse](t, e.expect(http.StatusOK, http.MethodPost, path+"/"+r.ID+"/skip/hive-lead", "carol-tok", nil))
	skipped := false
	for _, a := range got.Agents {
		skipped = skipped || (a.AgentID == "hive-lead" && a.Status == "skipped")
	}
	if !skipped || got.State != "paused" {
		t.Errorf("skip = %+v", got)
	}
	e.expect(http.StatusNotFound, http.MethodPost, path+"/"+r.ID+"/skip/nope", "carol-tok", nil)
	if got := decodeJSON[rolloutResponse](t, e.expect(http.StatusOK, http.MethodPost, path+"/active/resume", "carol-tok", nil)); got.State != "running" {
		t.Errorf("resumed = %+v", got)
	}
	got = decodeJSON[rolloutResponse](t, e.expect(http.StatusOK, http.MethodPost, path+"/active/cancel", "carol-tok", nil))
	if got.State != "cancelled" || got.FinishedAt == nil || !strings.Contains(got.Message, "carol") {
		t.Errorf("cancelled = %+v", got)
	}
	e.expect(http.StatusNotFound, http.MethodGet, path+"/active", "reader-tok", nil)
	e.expect(http.StatusConflict, http.MethodPost, path+"/"+r.ID+"/resume", "carol-tok", nil)

	// Nothing was changed.
	if prof, err := e.store.GetAgentProfile(ctx, e.agentA.ID); err != nil || prof.Account != "work" {
		t.Errorf("profile = %+v, %v", prof, err)
	}
}
