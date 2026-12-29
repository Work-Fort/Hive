// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
)

type commandsManifestBody struct {
	Version  int `json:"version"`
	Commands []struct {
		Name           string   `json:"name"`
		Aliases        []string `json:"aliases"`
		Description    string   `json:"description"`
		Usage          string   `json:"usage"`
		ArgPlaceholder string   `json:"arg_placeholder"`
		RequiresArg    *bool    `json:"requires_arg"`
		Shareable      *bool    `json:"shareable"`
		Action         struct {
			Kind       string `json:"kind"`
			Endpoint   string `json:"endpoint"`
			Route      string `json:"route"`
			EmptyRoute string `json:"empty_route"`
		} `json:"action"`
		CompletionsEndpoint *string `json:"completions_endpoint"`
	} `json:"commands"`
}

type rosterBody struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	Shareable bool   `json:"shareable"`
}

func TestREST_CommandsManifest(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/commands", "", nil)

	// Any authenticated caller reads it, even one with no grants.
	for _, tok := range []string{"root-tok", "reader-tok", "agent-tok"} {
		r := httptest.NewRequest(http.MethodGet, "/v1/commands", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		e.srv.Handler.ServeHTTP(rr, r)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: status = %d (%s)", tok, rr.Code, rr.Body.String())
		}
		if cc := rr.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s: Cache-Control = %q, want no-cache", tok, cc)
		}
		m := decode[commandsManifestBody](t, rr.Body.Bytes())
		if m.Version != 1 || len(m.Commands) != 4 {
			t.Fatalf("manifest = %+v", m)
		}
		reserved := map[string]bool{"job": true, "vm": true,
			"workitem": true, "milestone": true, "repo": true, "pr": true}
		byName := map[string]int{}
		for i, c := range m.Commands {
			byName[c.Name] = i
			if reserved[c.Name] {
				t.Errorf("manifest declares another service's command /%s", c.Name)
			}
			if c.Description == "" || !strings.HasPrefix(c.Usage, "/"+c.Name) || c.RequiresArg == nil || c.Shareable == nil {
				t.Errorf("command %+v missing v1 fields", c)
			}
		}
		roster := m.Commands[byName["roster"]]
		if roster.Name != "roster" || roster.Action.Kind != "markdown" || roster.Action.Endpoint != "/v1/commands/roster?q={arg}" ||
			roster.ArgPlaceholder != "team or agent" || *roster.RequiresArg || !*roster.Shareable {
			t.Errorf("roster = %+v", roster)
		}
		if roster.CompletionsEndpoint != nil {
			t.Errorf("roster has completions %q", *roster.CompletionsEndpoint)
		}
		teams := m.Commands[byName["teams"]]
		if teams.Name != "teams" || teams.Action.Kind != "navigate" || teams.Action.Route != "/teams" ||
			teams.Action.Endpoint != "" || *teams.Shareable {
			t.Errorf("teams = %+v", teams)
		}
		if teams.CompletionsEndpoint != nil {
			t.Errorf("teams has completions %q", *teams.CompletionsEndpoint)
		}
		for name, want := range map[string][4]string{
			"doc":   {"/documents/{arg}", "/memory", "/v1/commands/docs/completions", "memory"},
			"agent": {"/agents/{arg}", "/agents", "/v1/commands/agents/completions", ""},
		} {
			c := m.Commands[byName[name]]
			if c.Name != name || c.Action.Kind != "navigate" || c.Action.Route != want[0] || c.Action.EmptyRoute != want[1] ||
				c.CompletionsEndpoint == nil || *c.CompletionsEndpoint != want[2] || strings.Join(c.Aliases, ",") != want[3] || *c.Shareable {
				t.Errorf("%s = %+v", name, c)
			}
		}
		var msg commonv1.SlashCommandManifest
		if err := wire.Unmarshal(rr.Body.Bytes(), &msg); err != nil {
			t.Fatalf("not a SlashCommandManifest: %v", err)
		}
		if msg.GetVersion() != 1 || len(msg.GetCommands()) != 4 || msg.GetCommands()[byName["doc"]].GetCompletionsEndpoint() != docCompletionsPath {
			t.Errorf("proto manifest = %v", &msg)
		}
	}
}

func TestREST_CommandRoster(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b", Slug: "flow-crew", DisplayName: "Flow Crew"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	for _, a := range []*domain.Agent{
		{ID: "flow-dev", Name: "flow-dev", TeamID: teamB.ID, Runtime: "claude-cli", Model: "opus"},
		{ID: "pipe-agent", Name: "pipe|agent\nx", TeamID: teamB.ID},
	} {
		if err := e.store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "local", "kind": "openai-compatible", "base_url": "http://10.1.2.3:8000/v1", "credential_ref": "super-secret-ref"})
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", "root-tok",
		map[string]any{"account": "local", "model": "kimi"})

	roster := func(token, q string, want int) rosterBody {
		t.Helper()
		raw := e.expect(want, http.MethodGet, "/v1/commands/roster"+q, token, nil)
		if want != http.StatusOK {
			return rosterBody{}
		}
		if len(raw) >= 32*1024 {
			t.Errorf("roster response %d bytes, want < 32 KiB", len(raw))
		}
		for _, leak := range []string{"super-secret-ref", "10.1.2.3", "base_url", "credential"} {
			if strings.Contains(string(raw), leak) {
				t.Errorf("roster leaks %q: %s", leak, raw)
			}
		}
		b := decode[rosterBody](t, raw)
		if !b.Shareable {
			t.Errorf("shareable = false")
		}
		return b
	}

	e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/commands/roster", "", nil)
	roster("reader-tok", "", http.StatusForbidden)

	// Admin sees both teams, sorted by team label then agent name.
	all := roster("root-tok", "", http.StatusOK)
	if all.Title != "Hive Agent Roster" {
		t.Errorf("title = %q", all.Title)
	}
	for _, want := range []string{"**4 agents**", "| Agent | Team | Status | Runtime | Model |", "flow-dev", "agent-alpha", "Flow Crew", "| kimi |", "| claude-cli | opus |"} {
		if !strings.Contains(all.Body, want) {
			t.Errorf("admin body lacks %q:\n%s", want, all.Body)
		}
	}
	if strings.Index(all.Body, "Flow Crew") > strings.Index(all.Body, "team-a") {
		t.Errorf("rows not sorted by team label:\n%s", all.Body)
	}
	if !strings.Contains(all.Body, `pipe\|agent x`) {
		t.Errorf("cell not escaped:\n%s", all.Body)
	}
	for _, line := range strings.Split(all.Body, "\n") {
		if strings.HasPrefix(line, "|") && strings.Count(strings.ReplaceAll(line, `\|`, ""), "|") != 6 {
			t.Errorf("malformed table row %q", line)
		}
	}

	// Viewer scoping: a team-a reader never sees team-b.
	e.grant("rita", e.teamA.Name, "agent:read")
	scoped := roster("reader-tok", "", http.StatusOK)
	if strings.Contains(scoped.Body, "flow-dev") || strings.Contains(scoped.Body, "Flow Crew") || !strings.Contains(scoped.Body, "agent-alpha") {
		t.Errorf("reader body:\n%s", scoped.Body)
	}
	roster("reader-tok", "?q=flow", http.StatusNotFound)

	// q filters case-insensitively by team slug / display name / agent.
	for _, q := range []string{"FLOW-CREW", "flow+crew", "Flow-Dev"} {
		b := roster("root-tok", "?q="+q, http.StatusOK)
		if !strings.Contains(b.Body, "flow-dev") || strings.Contains(b.Body, "agent-alpha") {
			t.Errorf("q=%s body:\n%s", q, b.Body)
		}
	}
	b := roster("root-tok", "?q=+agent-alpha-claude+", http.StatusOK)
	if b.Title != "Hive Agent Roster — agent-alpha-claude" || !strings.Contains(b.Body, "**1 agent**") {
		t.Errorf("q by id = %+v", b)
	}
	roster("root-tok", "?q=nomatch", http.StatusNotFound)
	if b := roster("root-tok", "?q="+strings.Repeat("a", 200), http.StatusNotFound); b.Title != "" {
		t.Errorf("unexpected body %+v", b)
	}
}

func TestREST_CommandRosterEmptyAndCapped(t *testing.T) {
	store, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	health := NewHealthService()
	srv := NewServer(ServerConfig{
		OIDCValidator: mapTokenValidator{"tok": {Subject: "sub", Username: "u", AuthMethod: "oidc"}},
		Health:        health,
		Store:         store,
		Provisioning:  NewProvisioningService(store, health, 10),
	})
	get := func(q string) (int, rosterBody) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/commands/roster"+q, nil)
		r.Header.Set("Authorization", "Bearer tok")
		rr := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rr, r)
		if rr.Code != http.StatusOK {
			return rr.Code, rosterBody{}
		}
		if rr.Body.Len() >= 32*1024 {
			t.Errorf("body %d bytes", rr.Body.Len())
		}
		return rr.Code, decode[rosterBody](t, rr.Body.Bytes())
	}

	if code, b := get(""); code != http.StatusOK || b.Body != "No agents registered." || !b.Shareable {
		t.Fatalf("empty fleet = %d %+v", code, b)
	}
	if code, _ := get("?q=x"); code != http.StatusNotFound {
		t.Fatalf("empty fleet q = %d, want 404", code)
	}

	ctx := context.Background()
	tm := &domain.Team{ID: NewID("tm"), Name: "big"}
	if err := store.CreateTeam(ctx, tm); err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		name := fmt.Sprintf("agent-%02d-%s", i, strings.Repeat("x", 150))
		if err := store.CreateAgent(ctx, &domain.Agent{ID: fmt.Sprintf("a-%02d", i), Name: name, TeamID: tm.ID}); err != nil {
			t.Fatal(err)
		}
	}
	_, b := get("")
	if !strings.HasSuffix(b.Body, "_...and 10 more agents._") || strings.Count(b.Body, "\n| agent-") != 50 {
		t.Errorf("capped body:\n%s", b.Body)
	}
	if !strings.Contains(b.Body, "| agent-00-") || strings.Contains(b.Body, "| agent-50-") {
		t.Errorf("wrong rows kept")
	}
}
