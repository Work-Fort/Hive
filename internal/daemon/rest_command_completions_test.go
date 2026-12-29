// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
)

// complete reads a completions endpoint and checks what holds for every
// answer: at most limit items, each with an ID and a route below prefix.
func (e *dbPolicyEnv) complete(path, prefix, token, q string, limit int) []*commonv1.SlashCommandCompletion {
	e.t.Helper()
	raw := e.expect(http.StatusOK, http.MethodGet, fmt.Sprintf("%s?q=%s&limit=%d", path, url.QueryEscape(q), limit), token, nil)
	var resp commonv1.SlashCommandCompletionsResponse
	if err := wire.Unmarshal(raw, &resp); err != nil {
		e.t.Fatalf("not a SlashCommandCompletionsResponse: %v (%s)", err, raw)
	}
	if len(resp.GetItems()) > limit {
		e.t.Errorf("%d items, limit %d", len(resp.GetItems()), limit)
	}
	for _, it := range resp.GetItems() {
		rest, ok := strings.CutPrefix(it.GetRoute(), prefix)
		id, err := url.PathUnescape(rest)
		if !ok || err != nil || strings.Contains(rest, "/") || id != it.GetId() || id == "" || id == "." || id == ".." {
			e.t.Errorf("unsafe or wrong route %q of %q", it.GetRoute(), it.GetId())
		}
		if it.GetLabel() == "" || !slices.Contains([]string{"neutral", "success"}, it.GetTone()) {
			e.t.Errorf("item = %v", it)
		}
	}
	return resp.GetItems()
}

func completionIDs(items []*commonv1.SlashCommandCompletion) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.GetId())
	}
	return out
}

func TestREST_CompletionsInput(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	for _, path := range []string{docCompletionsPath, agentCompletionsPath} {
		e.expect(http.StatusUnauthorized, http.MethodGet, path, "", nil)
		for query, want := range map[string]int{
			"":                                     http.StatusOK,
			"?limit=1":                             http.StatusOK,
			"?limit=15":                            http.StatusOK,
			"?limit=0":                             http.StatusBadRequest,
			"?limit=-1":                            http.StatusBadRequest,
			"?limit=16":                            http.StatusBadRequest,
			"?q=" + strings.Repeat("a", 256):       http.StatusOK,
			"?q=" + strings.Repeat("a", 257):       http.StatusBadRequest,
			"?q=" + strings.Repeat("%C3%A9", 128):  http.StatusOK,
			"?q=" + strings.Repeat("%C3%A9", 129):  http.StatusBadRequest,
			"?q=%FF":                               http.StatusBadRequest,
			"?q=" + strings.Repeat("+", 257) + "a": http.StatusBadRequest,
		} {
			e.expect(want, http.MethodGet, path+query, "root-tok", nil)
		}
		// Nothing found is an empty answer, not an error.
		if raw := e.expect(http.StatusOK, http.MethodGet, path+"?q=no-such-thing", "root-tok", nil); strings.TrimSpace(string(raw)) != "{}" {
			t.Errorf("%s no match = %s", path, raw)
		}
	}
}

func TestREST_CompleteDocs(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	must(e.store.CreateTeam(ctx, teamB))
	agentB := &domain.Agent{ID: "agent-b", Name: "agent-b", TeamID: teamB.ID}
	must(e.store.CreateAgent(ctx, agentB))
	role := &domain.Role{ID: NewID("rl"), Name: "developer"}
	must(e.store.CreateRole(ctx, role))
	projB := &domain.Project{ID: NewID("pj"), Name: "proj-b", TeamID: teamB.ID}
	must(e.store.CreateProject(ctx, projB))
	add := func(d domain.Document) string {
		t.Helper()
		d.ID, d.Content = NewID("doc"), "secret-body"
		must(e.store.CreateDocument(ctx, &d, domain.ActorNamed("test")))
		return d.ID
	}
	exact := add(domain.Document{Kind: domain.DocumentKindTeamMemory, TeamID: e.teamA.ID, Title: "Rules"})
	prefix := add(domain.Document{Kind: domain.DocumentKindTeamMemory, TeamID: e.teamA.ID, Title: "Rules for\nreview"})
	org := add(domain.Document{Kind: domain.DocumentKindOrgMemory, Title: "Org rules"})
	teamBDoc := add(domain.Document{Kind: domain.DocumentKindTeamMemory, TeamID: teamB.ID, Title: "B team rules"})
	projBDoc := add(domain.Document{Kind: domain.DocumentKindProjectMemory, ProjectID: projB.ID, Title: "B project rules"})
	agentBDoc := add(domain.Document{Kind: domain.DocumentKindMemory, AgentID: agentB.ID, Title: "B agent rules"})
	roleDoc := add(domain.Document{Kind: domain.DocumentKindRole, RoleID: role.ID, Title: "Role rules"})

	get := func(token, q string, limit int) []*commonv1.SlashCommandCompletion {
		t.Helper()
		return e.complete(docCompletionsPath, "/documents/", token, q, limit)
	}
	same := func(what string, items []*commonv1.SlashCommandCompletion, want ...string) {
		t.Helper()
		got := completionIDs(items)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}

	// The exact title comes first though others were updated later.
	all := get("root-tok", "rules", 15)
	same("root", all, exact, prefix, org, teamBDoc, projBDoc, agentBDoc, roleDoc)
	if ids := completionIDs(all); ids[0] != exact || ids[1] != prefix {
		t.Errorf("order = %v", ids)
	}
	if it := all[0]; it.GetLabel() != "Rules" || it.GetSubtitle() != "Team: team-a" || it.GetBadge() != "team" ||
		it.GetTone() != "neutral" || it.GetRoute() != "/documents/"+exact {
		t.Errorf("item = %v", it)
	}
	if all[1].GetLabel() != "Rules for review" {
		t.Errorf("label = %q, want one line", all[1].GetLabel())
	}
	if one := get("root-tok", "rules", 1); len(one) != 1 || one[0].GetId() != exact {
		t.Errorf("limit 1 = %v", one)
	}
	same("by id", get("root-tok", " "+teamBDoc+" ", 15), teamBDoc)
	if raw := e.expect(http.StatusOK, http.MethodGet, docCompletionsPath, "root-tok", nil); strings.Contains(string(raw), "secret-body") {
		t.Errorf("content leaked: %s", raw)
	}

	// Nothing without grants, also not by exact ID.
	same("no grants", get("reader-tok", "", 15))
	same("no grants by id", get("reader-tok", exact, 15))
	// A team's reader sees that team only; role:read adds role documents.
	e.grant("rita", "team-b", "memory:read")
	rita := completionIDs(get("reader-tok", "rules", 15))
	if !slices.Contains(rita, agentBDoc) || slices.Contains(rita, exact) || slices.Contains(rita, prefix) || slices.Contains(rita, roleDoc) {
		t.Errorf("rita = %v", rita)
	}
	same("cross-team by id", get("reader-tok", exact, 15))
	e.grant("rita", "*", "role:read")
	same("role doc", get("reader-tok", roleDoc, 15), roleDoc)

	// Switched-off memory is hidden from everyone; role documents stay.
	off := map[string]any{"memory": "disabled"}
	e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+teamB.ID, "root-tok", off)
	same("team B off", get("root-tok", "rules", 15), exact, prefix, org, roleDoc)
	same("team B off by id", get("root-tok", teamBDoc, 15))
	// An agent whose own memory is off sees no memory, also not the organization's.
	if got := completionIDs(get("agent-tok", "rules", 15)); !slices.Contains(got, org) || !slices.Contains(got, exact) {
		t.Errorf("agent = %v", got)
	}
	e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "root-tok", off)
	for _, it := range get("agent-tok", "rules", 15) {
		if it.GetBadge() != "role" {
			t.Errorf("agent with memory off sees %v", it)
		}
	}
}

func TestREST_CompleteAgents(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b", DisplayName: "Flow Crew"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{
		"flow-dev-2": "a flow-dev copy", "flow-dev": "flow developer", "z": "flow-dev", "odd id?#%": "flow odd",
		"..": "flow dots", "a/../b": "flow slash", `a\b`: "flow backslash",
	} {
		if err := e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: name, TeamID: teamB.ID}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(token, q string, limit int) []*commonv1.SlashCommandCompletion {
		t.Helper()
		return e.complete(agentCompletionsPath, "/agents/", token, q, limit)
	}
	check := func(what string, items []*commonv1.SlashCommandCompletion, want ...string) {
		t.Helper()
		if got := completionIDs(items); !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", what, got, want)
		}
	}

	// Exact ID, exact name, ID prefix; IDs without a safe route are left out.
	items := get("root-tok", "flow-dev", 15)
	check("flow-dev", items, "flow-dev", "z", "flow-dev-2")
	if items[0].GetLabel() != "flow developer" || items[0].GetSubtitle() != "Flow Crew" || items[0].GetRoute() != "/agents/flow-dev" {
		t.Errorf("item = %v", items[0])
	}
	check("limit", get("root-tok", "flow-dev", 1), "flow-dev")
	check("other case", get("root-tok", "FLOW-DEV", 1), "flow-dev")
	check("unsafe", get("root-tok", "flow ", 15), "flow-dev-2", "flow-dev", "odd id?#%", "z")
	check("escaped", get("root-tok", "odd id?#%", 15), "odd id?#%")
	check("dots", get("root-tok", "..", 15))

	a := e.agentA
	// Viewer scoping, also for exact IDs.
	check("no grants", get("reader-tok", "", 15))
	check("no grants by id", get("reader-tok", "flow-dev", 15))
	e.grant("rita", e.teamA.Name, "agent:read")
	check("cross-team by id", get("reader-tok", "flow-dev", 15))
	check("own team", get("reader-tok", "agent-alpha", 15), a.ID)
	for _, capability := range []string{"agent:configure", "agent:manage"} {
		e.grant("carol", "team-b", capability)
		check(capability, get("carol-tok", "flow-dev", 1), "flow-dev")
		check(capability+" cross-team", get("carol-tok", a.ID, 15))
	}
}

// Hive must resolve every prefix it claims: POST /v1/refs accepts IDs of each.
func TestEntityPrefixesMatchRefs(t *testing.T) {
	prefixes := uiHealthManifest("", "").GetEntityPrefixes()
	if !slices.Equal(prefixes, []string{"doc_", "mi_"}) {
		t.Fatalf("prefixes = %v", prefixes)
	}
	for _, p := range prefixes {
		id := p + "0123456789abcdef"
		if !docRefIDPattern.MatchString(id) && !issueRefIDPattern.MatchString(id) {
			t.Errorf("POST /v1/refs ignores %s", id)
		}
	}
}
