// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

type issuesBody struct {
	Issues []modelIssue `json:"issues"`
}

func TestModelIssues_REST(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root = "root-tok"
	const path = "/v1/catalog/accounts/claude-work/models"
	ctx := context.Background()
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "claude-work", "kind": "claude-acp", "credential_ref": "claude-work"})
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*domain.Agent{
		{ID: "a-own", Name: "a-own", TeamID: e.teamA.ID},
		{ID: "a-inh1", Name: "a-inh1", TeamID: e.teamA.ID},
		{ID: "a-inh2", Name: "a-inh2", TeamID: e.teamA.ID},
		{ID: "b-own", Name: "b-own", TeamID: teamB.ID},
	} {
		if err := e.store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	issues := func(token string) []modelIssue {
		t.Helper()
		return decodeJSON[issuesBody](t, e.expect(http.StatusOK, http.MethodGet, "/v1/model-issues", token, nil)).Issues
	}
	report := func(complete bool, ids ...string) {
		ms := []map[string]any{}
		for _, id := range ids {
			ms = append(ms, map[string]any{"id": id, "display_name": "Name " + id})
		}
		e.expect(http.StatusOK, http.MethodPut, path, root, map[string]any{"models": ms, "complete": complete})
	}
	profile := func(url, model string) {
		e.expect(http.StatusOK, http.MethodPut, url, root, map[string]any{"account": "claude-work", "model": model})
	}

	report(false, "m-old", "m-new", "m-hid")
	profile("/v1/teams/"+e.teamA.ID+"/profile", "m-old")
	profile("/v1/teams/"+teamB.ID+"/profile", "m-old")
	profile("/v1/agents/a-own/profile", "m-old")
	profile("/v1/agents/b-own/profile", "m-new")
	if got := issues(root); len(got) != 0 {
		t.Fatalf("no issue yet, got %+v", got)
	}

	// Retired model: team default (twice) and an own agent. Inherited agents are counted.
	report(true, "m-new", "m-hid")
	got := issues(root)
	if len(got) != 1 {
		t.Fatalf("issues = %+v", got)
	}
	is := got[0]
	if is.Account != "claude-work" || is.Model != "m-old" || is.Reason != "unavailable" || is.DisplayName != "Name m-old" ||
		is.Since.IsZero() || !strings.HasPrefix(is.ID, "mi_") || is.URL != "" {
		t.Errorf("issue = %+v", is)
	}
	if len(is.Teams) != 2 || len(is.Agents) != 1 || is.Agents[0].ID != "a-own" {
		t.Fatalf("who = %+v", is)
	}
	inh := map[string]int{}
	for _, tm := range is.Teams {
		inh[tm.ID] = tm.InheritingAgents
	}
	// a-own overrides its own model; the other four agents of team A inherit.
	if inh[e.teamA.ID] != 4 || inh[teamB.ID] != 0 {
		t.Errorf("inheriting = %v", inh)
	}
	if raw := string(e.expect(http.StatusOK, http.MethodGet, "/v1/model-issues", root, nil)); strings.Contains(raw, "credential_ref") || strings.Contains(raw, "base_url") {
		t.Errorf("leaks: %s", raw)
	}

	// With a public URL every issue links to the filtered list, on this issue.
	withURL, err := ModelIssues(ctx, e.store, func(string) bool { return true }, "https://hive.example/forts/main/hive")
	if err != nil || len(withURL) != 1 || withURL[0].URL != "https://hive.example/forts/main/hive/model-issues/"+is.ID {
		t.Fatalf("url = %+v, %v", withURL, err)
	}

	// Permissions: nothing -> 403; agent:read on team A -> that team only;
	// global profile:resolve -> all teams.
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/model-issues", "reader-tok", nil)
	e.grant("rita", e.teamA.Name, "agent:read")
	rita := issues("reader-tok")
	if len(rita) != 1 || len(rita[0].Teams) != 1 || rita[0].Teams[0].ID != e.teamA.ID || len(rita[0].Agents) != 1 {
		t.Fatalf("rita = %+v", rita)
	}
	e.grant(e.opsName, "*", "profile:resolve")
	if all := issues("ops-tok"); len(all) != 1 || len(all[0].Teams) != 2 {
		t.Fatalf("resolve = %+v", all)
	}

	// The id is stable when an agent is added or fixed.
	id := is.ID
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: "a-new", Name: "a-new", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	profile("/v1/agents/a-new/profile", "m-old")
	if got := issues(root); got[0].ID != id || len(got[0].Agents) != 2 {
		t.Fatalf("after add = %+v", got)
	}
	profile("/v1/agents/a-new/profile", "m-new")
	if got := issues(root); got[0].ID != id || len(got[0].Agents) != 1 {
		t.Fatalf("after fix = %+v", got)
	}

	// Hidden: reason hidden, since from the switch; edits don't move it; a
	// retired model that is also hidden is unavailable, with the earlier time.
	profile("/v1/agents/a-new/profile", "m-hid")
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/presets", root,
		map[string]any{"name": "hide", "provider_pattern": "*", "model_pattern": "m-hid", "hidden": true})
	var hid modelIssue
	for _, i := range issues(root) {
		if i.Model == "m-hid" {
			hid = i
		}
	}
	if hid.Reason != "hidden" || hid.Since.IsZero() || len(hid.Agents) != 1 {
		t.Fatalf("hidden = %+v", hid)
	}
	time.Sleep(5 * time.Millisecond)
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/presets/hide", root, map[string]any{"description": "edited"})
	for _, i := range issues(root) {
		if i.Model == "m-hid" && (i.ID != hid.ID || !i.Since.Equal(hid.Since)) {
			t.Errorf("edit moved the issue: %+v vs %+v", i, hid)
		}
	}
	report(true, "m-new")
	for _, i := range issues(root) {
		if i.Model == "m-hid" && (i.Reason != "unavailable" || i.Since.After(hid.Since)) {
			t.Errorf("both = %+v (hidden since %v)", i, hid.Since)
		}
	}
	// Un-hiding and the model coming back fix it; hiding again is a new issue.
	report(false, "m-hid")
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/presets/hide", root, map[string]any{"hidden": false})
	for _, i := range issues(root) {
		if i.Model == "m-hid" {
			t.Errorf("fixed issue still listed: %+v", i)
		}
	}
	time.Sleep(5 * time.Millisecond)
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/presets/hide", root, map[string]any{"hidden": true})
	for _, i := range issues(root) {
		if i.Model == "m-hid" && i.ID == hid.ID {
			t.Errorf("id reused after the model came back: %+v", i)
		}
	}

	// The old model came back: its issue is gone.
	report(false, "m-old")
	for _, i := range issues(root) {
		if i.Model == "m-old" {
			t.Errorf("m-old still listed: %+v", i)
		}
	}
}

func TestModelIssues_URL(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		bad      bool
	}{
		{"", "", false},
		{"https://workfort.example/forts/main/hive/", "https://workfort.example/forts/main/hive", false},
		{"http://localhost:8080", "http://localhost:8080", false},
		{"workfort.example/hive", "", true},
		{"ftp://x/hive", "", true},
		{"https://x/hive?a=b", "", true},
		{"https://x/hive#frag", "", true},
		{"https://", "", true},
	} {
		got, err := ValidatePublicURL(tc.in)
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("ValidatePublicURL(%q) = %q, %v", tc.in, got, err)
		}
	}
	id := ModelIssueID("a", "m", time.Unix(1, 0))
	if id != ModelIssueID("a", "m", time.Unix(1, 0).UTC()) || id == ModelIssueID("a", "m", time.Unix(2, 0)) {
		t.Error("id not derived from since")
	}
}
