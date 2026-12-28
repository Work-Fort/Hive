// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// listAgentIDs lists agents as token and returns their sorted IDs.
func (e *dbPolicyEnv) listAgentIDs(token, query string) []string {
	e.t.Helper()
	raw := e.expect(http.StatusOK, http.MethodGet, "/v1/agents"+query, token, nil)
	if strings.TrimSpace(string(raw)) == "null" {
		e.t.Errorf("GET /v1/agents%s = null, want an array", query)
	}
	ids := []string{}
	for _, a := range decodeJSON[[]agentResponse](e.t, raw) {
		ids = append(ids, a.ID)
	}
	slices.Sort(ids)
	return ids
}

func (e *dbPolicyEnv) wantAgents(token, query string, want ...string) {
	e.t.Helper()
	slices.Sort(want)
	if got := e.listAgentIDs(token, query); !slices.Equal(got, want) {
		e.t.Errorf("GET /v1/agents%s as %s = %v, want %v", query, token, got, want)
	}
}

func TestListAgents_FiltersToReadableTeams(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	empty := &domain.Team{ID: NewID("tm"), Name: "team-empty"}
	// The schema wants a team for every agent; a row with an empty ID allows
	// agents whose TeamID is empty, which is how Hive reads "no team".
	for _, team := range []*domain.Team{teamB, empty, {Name: "no-team"}} {
		if err := e.store.CreateTeam(ctx, team); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []*domain.Agent{
		{ID: "beta-dev", Name: "beta-dev", TeamID: teamB.ID},
		{ID: "loner", Name: "loner"},
	} {
		if err := e.store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	// Claim every agent for one project, so that the filters match all teams.
	all := []string{e.agentA.ID, e.opsName, "beta-dev", "loner"}
	for _, id := range all {
		if _, err := e.store.ClaimAgent(ctx, "developer", "hive", "wf-"+id, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	filters := []string{"", "?project=hive", "?assigned=true", "?role=developer"}
	r := "reader-tok"

	// No grant at all: refused, never a silent empty list.
	for _, q := range append(filters, "?project=none", "?team_id="+e.teamA.ID) {
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents"+q, r, nil)
		e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/agents"+q, "", nil)
	}
	// Another capability on a team does not count.
	e.grant("rita", e.teamA.Name, "team:read")
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents", r, nil)

	// A grant on a team without agents gives an empty list.
	e.grant("rita", empty.Name, "agent:read")
	for _, q := range append(filters, "?team_id="+empty.ID) {
		e.wantAgents(r, q)
	}

	// A grant on team A: only its agents, without team B's or the teamless one.
	e.grant("rita", e.teamA.Name, "agent:read")
	for _, q := range append(filters, "?team_id="+e.teamA.ID) {
		e.wantAgents(r, q, e.agentA.ID, e.opsName)
	}
	e.wantAgents(r, "?project=none")
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents?team_id="+teamB.ID, r, nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents?project=hive&team_id="+teamB.ID, r, nil)

	// agent:manage on a team lists it too.
	e.grant("carol", teamB.Name, "agent:manage")
	e.wantAgents("carol-tok", "", "beta-dev")

	// A global grant sees everything, teamless agents included.
	e.grant("rita", "*", "agent:read")
	for _, q := range filters {
		e.wantAgents(r, q, all...)
	}
}

// TestListAgents_EmptyFort lists agents where there is no team and no agent.
func TestListAgents_EmptyFort(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	e.grant("rita", "*", "agent:read")
	for _, id := range []string{e.agentA.ID, e.opsName} {
		if err := e.store.DeleteAgent(ctx, id, domain.Actor{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.store.DeleteTeam(ctx, e.teamA.ID, domain.Actor{}); err != nil {
		t.Fatal(err)
	}
	e.wantAgents("reader-tok", "")
	e.wantAgents("reader-tok", "?project=hive")
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents", "carol-tok", nil)
	e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/agents", "", nil)
}
