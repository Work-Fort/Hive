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

func TestREST_MemoryCounts(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	must := func(errs ...error) {
		t.Helper()
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	// counts reads the counts of every level as the caller of token.
	counts := func(token string) map[string]memoryLevelCount {
		t.Helper()
		out := e.expect(http.StatusOK, http.MethodGet, "/v1/memory/counts", token, nil)
		if strings.Contains(string(out), "secret") {
			t.Errorf("%s: counts carry titles or content: %s", token, out)
		}
		m := map[string]memoryLevelCount{}
		for _, l := range decode[memoryCountsResponse](t, out).Levels {
			m[l.Level] = l
		}
		if len(m) != 4 {
			t.Errorf("%s: levels = %s", token, out)
		}
		return m
	}
	check := func(token string, got memoryLevelCount, access string, always, reference int, owners ...memoryOwnerCount) {
		t.Helper()
		if got.Access != access || got.Always != always || got.Reference != reference || len(got.Owners) != len(owners) {
			t.Errorf("%s %s = %+v, want %s %d/%d %+v", token, got.Level, got, access, always, reference, owners)
			return
		}
		for _, want := range owners {
			found := false
			for _, o := range got.Owners {
				found = found || o == want
			}
			if !found {
				t.Errorf("%s %s owners = %+v, want %+v", token, got.Level, got.Owners, want)
			}
		}
	}

	// No documents at all: every readable owner is listed with zeros.
	c := counts("root-tok")
	check("root", c["org"], "all", 0, 0)
	check("root", c["team"], "all", 0, 0, memoryOwnerCount{ID: e.teamA.ID})
	check("root", c["project"], "all", 0, 0)
	check("root", c["agent"], "all", 0, 0, memoryOwnerCount{ID: e.agentA.ID}, memoryOwnerCount{ID: e.opsName})

	// An empty organization with populated teams, projects and agents.
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	must(e.store.CreateTeam(ctx, teamB),
		e.store.CreateProject(ctx, &domain.Project{ID: "prj_a", Name: "alpha", TeamID: e.teamA.ID}),
		e.store.CreateProject(ctx, &domain.Project{ID: "prj_b", Name: "beta", TeamID: teamB.ID}),
		e.store.CreateAgent(ctx, &domain.Agent{ID: "other-agent", Name: "other-agent", TeamID: teamB.ID, Project: "alpha"}))
	ref := domain.DocumentLoadReference
	for i, d := range []domain.Document{
		{Kind: domain.DocumentKindTeamMemory, TeamID: e.teamA.ID},
		{Kind: domain.DocumentKindTeamMemory, TeamID: e.teamA.ID},
		{Kind: domain.DocumentKindTeamMemory, TeamID: e.teamA.ID, Load: ref},
		{Kind: domain.DocumentKindTeamMemory, TeamID: teamB.ID, Load: ref},
		{Kind: domain.DocumentKindProjectMemory, ProjectID: "prj_a"},
		{Kind: domain.DocumentKindProjectMemory, ProjectID: "prj_b", Load: ref},
		{Kind: domain.DocumentKindMemory, AgentID: e.agentA.ID},
		{Kind: domain.DocumentKindMemory, AgentID: "other-agent"},
		{Kind: domain.DocumentKindMemory, AgentID: "other-agent", Load: ref},
	} {
		d.ID, d.Title, d.Content = NewID("doc"), "secret title", "secret content "+string(rune('a'+i))
		must(e.store.CreateDocument(ctx, &d, domain.ActorNamed("test")))
	}
	teamACount := memoryOwnerCount{ID: e.teamA.ID, Always: 2, Reference: 1}
	teamBCount := memoryOwnerCount{ID: teamB.ID, Reference: 1}
	alpha, beta := memoryOwnerCount{ID: "prj_a", Always: 1}, memoryOwnerCount{ID: "prj_b", Reference: 1}
	agentA, ops := memoryOwnerCount{ID: e.agentA.ID, Always: 1}, memoryOwnerCount{ID: e.opsName}
	other := memoryOwnerCount{ID: "other-agent", Always: 1, Reference: 1}

	c = counts("root-tok")
	check("root", c["org"], "all", 0, 0)
	check("root", c["team"], "all", 2, 2, teamACount, teamBCount)
	check("root", c["project"], "all", 1, 1, alpha, beta)
	check("root", c["agent"], "all", 2, 1, agentA, ops, other)

	// An agent reads its own team through membership, and with memory:read on
	// its team the agents of that team; nothing of team B is mentioned.
	e.grant(e.agentA.ID, "self", "memory:read")
	c = counts("agent-tok")
	check("agent", c["org"], "all", 0, 0)
	check("agent", c["team"], "some", 2, 1, teamACount)
	check("agent", c["project"], "some", 1, 0, alpha)
	check("agent", c["agent"], "some", 1, 0, agentA, ops)
	if out := string(e.expect(http.StatusOK, http.MethodGet, "/v1/memory/counts", "agent-tok", nil)); strings.Contains(out, teamB.ID) ||
		strings.Contains(out, "prj_b") || strings.Contains(out, "other-agent") {
		t.Errorf("agent sees owners it may not read: %s", out)
	}

	// An agent of another team reads the project it works on.
	e.tokens["other-tok"] = hiveauth.Identity{Subject: "other-agent", Username: "other-agent", AuthMethod: "mtls"}
	c = counts("other-tok")
	check("other", c["project"], "some", 1, 1, alpha, beta)
	check("other", c["agent"], "none", 0, 0)

	// A human with some levels only, one with none, and a scoped key.
	e.grant("carol", "*", "team:read")
	c = counts("carol-tok")
	check("carol", c["org"], "none", 0, 0)
	check("carol", c["team"], "all", 2, 2, teamACount, teamBCount)
	check("carol", c["project"], "all", 1, 1, alpha, beta)
	check("carol", c["agent"], "none", 0, 0)
	e.tokens["scoped-tok"] = hiveauth.Identity{Subject: e.agentA.ID, Username: e.agentA.ID, AuthMethod: "api_key", Scopes: []string{"task:read"}}
	for _, tok := range []string{"reader-tok", "scoped-tok"} {
		for _, l := range counts(tok) {
			check(tok, l, "none", 0, 0)
		}
	}
	e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/memory/counts", "", nil)
}
