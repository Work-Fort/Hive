// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	leadRule    = `, {"team": "team-a", "principals": ["user:person-1", "user:person-2"], "capabilities": ["project:lead:manage"]}`
	devRule     = `, {"team": "team-a", "principals": ["agent:dev-1"], "capabilities": ["agent:manage", "team:manage"]}`
	devLeadRule = `, {"team": "team-a", "principals": ["agent:dev-1"], "capabilities": ["project:lead:manage"]}`
)

// givenLeads makes project prj_1 (orbit) of team-a with the Leads ids at
// revision rev, and agents of team-a that may be assigned.
func givenLeads(rev int64, ids ...string) func(*provEnv) {
	return func(e *provEnv) {
		e.t.Helper()
		ctx := context.Background()
		e.policy.p = parsePolicy(e.t, leadRule)
		must(e.t, e.store.CreateProject(ctx, &domain.Project{ID: "prj_1", Name: "orbit", TeamID: "team-a"}))
		for _, id := range append([]string{"dev-1", "lead-1", "lead-2"}, ids...) {
			if _, err := e.store.GetAgent(ctx, id); err != nil {
				must(e.t, e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "team-a"}))
			}
		}
		// Alternate until only the last change is left.
		for at := int64(1); at < rev; at++ {
			next := ids
			if (rev-at)%2 == 0 {
				next = []string{"lead-2"}
			}
			_, err := e.store.SetProjectLeads(ctx, domain.ProjectLeadsChange{ProjectID: "prj_1", TeamID: "team-a", AgentIDs: next, ExpectedRevision: at})
			must(e.t, err)
		}
	}
}

func (e *provEnv) leadAgent() {
	e.t.Helper()
	c := execCtx("run-1")
	c["step_id"] = "agent-lead"
	out := e.ok("agents", obj{"context": c, "idempotency_key": "k-lead", "project_id": "prj_1", "is_project_lead": true,
		"agent": obj{"id": "orbit-lead", "name": "orbit-lead", "team_id": "team-a"}})
	if out["project_lead_assigned"] != true || out["revision"] != "1" {
		e.t.Fatalf("answer = %v", out)
	}
}

func givenRemovedLead(e *provEnv) {
	givenLeads(1)(e)
	e.leadAgent()
	e.setLeads("user:person-2", 200, obj{"expected_revision": "2", "clear_all": true})
}

func givenRunWithLead(e *provEnv) {
	e.policy.p = parsePolicy(e.t, leadRule)
	must(e.t, e.store.CreateAgent(context.Background(), &domain.Agent{ID: "lead-1", Name: "lead-1", TeamID: "team-a"}))
	e.project("k-project", "orbit")
	e.leadAgent()
}

func (e *provEnv) projectID() string {
	if id := e.ids["prj_1"]; id != "" {
		return id
	}
	return "prj_1"
}

func wantLeads(ids ...string) func(*provEnv) {
	return func(e *provEnv) {
		e.t.Helper()
		l, err := e.store.GetProjectLeads(context.Background(), e.projectID())
		must(e.t, err)
		if !slices.Equal(l.AgentIDs, ids) {
			e.t.Errorf("leads = %v, want %v", l.AgentIDs, ids)
		}
		dir, err := e.store.GetTeamDirectory(context.Background())
		must(e.t, err)
		for _, team := range dir.Teams {
			for _, p := range team.Projects {
				if p.ID == e.projectID() && !slices.Equal(p.Leads, ids) {
					e.t.Errorf("directory leads = %v, want %v", p.Leads, ids)
				}
			}
		}
	}
}

func noLeadAgent(e *provEnv) {
	wantLeads()(e)
	if _, err := e.store.GetAgent(context.Background(), "orbit-lead"); err == nil {
		e.t.Error("the refused call left an agent")
	}
}

func moveProject(e *provEnv) {
	_, err := e.store.UpdateProject(context.Background(), "prj_1", "", []string{"team-b", "team-a"}[e.events-1])
	must(e.t, err)
}

func (e *provEnv) setAgentTeam(id, team string) {
	e.t.Helper()
	a, err := e.store.GetAgent(context.Background(), id)
	must(e.t, err)
	a.TeamID = team
	must(e.t, e.store.UpdateAgent(context.Background(), a))
}

func leaveTeam(e *provEnv) { e.setAgentTeam("orbit-lead", []string{"team-b", "team-a"}[e.events-1]) }

func (e *provEnv) setEnabled(id string, on bool) {
	e.t.Helper()
	a, err := e.store.GetAgent(context.Background(), id)
	must(e.t, err)
	a.Switch.Enabled = on
	must(e.t, e.store.UpdateAgentSwitch(context.Background(), id, &a.Switch))
}

func switchLead(e *provEnv) { e.setEnabled("orbit-lead", e.events > 1) }

func reuseName(e *provEnv) {
	ctx := context.Background()
	_, err := e.store.UpdateProject(ctx, "prj_1", "orbit-old", "")
	must(e.t, err)
	must(e.t, e.store.CreateProject(ctx, &domain.Project{ID: "prj_9", Name: "orbit", TeamID: "team-a"}))
}

// setLeads puts body to the Leads of prj_1 and checks the status.
func (e *provEnv) setLeads(caller string, status int, body obj) map[string]any {
	e.t.Helper()
	got, out := e.call(caller, http.MethodPut, "/v1/projects/prj_1/leads", body)
	if got != status {
		e.t.Fatalf("%s %v: HTTP %d %v, want %d", caller, body, got, out, status)
	}
	return out
}

func (e *provEnv) leads(project string) *domain.ProjectLeads {
	e.t.Helper()
	l, err := e.store.GetProjectLeads(context.Background(), project)
	must(e.t, err)
	return l
}

// directory returns the ETag and the lead_agent_ids by project ID.
func (e *provEnv) directory() (string, map[string]string) {
	e.t.Helper()
	status, dir := e.call("user:admin", http.MethodGet, "/v1/directory/teams", nil)
	if status != http.StatusOK {
		e.t.Fatalf("directory: HTTP %d", status)
	}
	leads := map[string]string{}
	for _, team := range dir["teams"].([]any) {
		for _, p := range team.(map[string]any)["projects"].([]any) {
			p := p.(map[string]any)
			leads[p["id"].(string)] = fmt.Sprint(p["lead_agent_ids"])
		}
	}
	return dir["etag"].(string), leads
}

func TestProjectLeads_API(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		ctx := context.Background()
		givenLeads(1)(e)
		must(t, store.CreateProject(ctx, &domain.Project{ID: "prj_2", Name: "comet", TeamID: "team-a"}))
		must(t, store.CreateAgent(ctx, &domain.Agent{ID: "foreign", Name: "foreign", TeamID: "team-b"}))
		must(t, store.CreateAgent(ctx, &domain.Agent{ID: "guest", Name: "guest", TeamID: "team-b"}))
		must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "team-a", Kind: domain.MemberKindAgent, Principal: "guest"}))
		must(t, store.CreateAgent(ctx, &domain.Agent{ID: "off", Name: "off", TeamID: "team-a"}))
		e.setEnabled("off", false)

		before, _ := e.directory()
		out := e.setLeads("user:person-1", 200, obj{"lead_agent_ids": []string{"lead-1", "guest", "lead-1"}, "expected_revision": 1})
		if out["project_id"] != "prj_1" || fmt.Sprint(out["lead_agent_ids"]) != "[guest lead-1]" || out["revision"] != "2" {
			t.Errorf("answer = %v", out)
		}
		after, leads := e.directory()
		if before == after || leads["prj_1"] != "[guest lead-1]" || leads["prj_2"] != "<nil>" {
			t.Errorf("etag %s -> %s, leads %v", before, after, leads)
		}
		status, byName := e.call("user:person-1", http.MethodGet, "/v1/projects/orbit/leads", nil)
		if status != 200 || fmt.Sprint(byName) != fmt.Sprint(out) {
			t.Errorf("GET by name = %d %v", status, byName)
		}

		// The same set changes nothing.
		out = e.setLeads("user:person-1", 200, obj{"lead_agent_ids": []string{"guest", "lead-1"}, "expected_revision": "2"})
		if etag, _ := e.directory(); out["revision"] != "2" || etag != after {
			t.Errorf("unchanged set: %v, etag %s -> %s", out, after, etag)
		}

		for name, c := range map[string]struct {
			status int
			body   obj
		}{
			"stale":         {409, obj{"lead_agent_ids": []string{"lead-2"}, "expected_revision": "1"}},
			"future":        {409, obj{"lead_agent_ids": []string{"lead-2"}, "expected_revision": "3"}},
			"no revision":   {400, obj{"lead_agent_ids": []string{"lead-2"}}},
			"zero":          {400, obj{"lead_agent_ids": []string{"lead-2"}, "expected_revision": "0"}},
			"empty":         {400, obj{"lead_agent_ids": []string{}, "expected_revision": "2"}},
			"missing list":  {400, obj{"expected_revision": "2", "clear_all": false}},
			"contradiction": {400, obj{"lead_agent_ids": []string{"lead-1"}, "expected_revision": "2", "clear_all": true}},
			"clear, no rev": {400, obj{"clear_all": true}},
			"other team":    {422, obj{"lead_agent_ids": []string{"lead-1", "foreign"}, "expected_revision": "2"}},
			"disabled":      {422, obj{"lead_agent_ids": []string{"off"}, "expected_revision": "2"}},
			"person":        {422, obj{"lead_agent_ids": []string{"person-1"}, "expected_revision": "2"}},
			"unknown agent": {422, obj{"lead_agent_ids": []string{"nobody"}, "expected_revision": "2"}},
		} {
			t.Log(name)
			e.setLeads("user:person-1", c.status, c.body)
		}
		if l := e.leads("prj_1"); l.Revision != 2 || !slices.Equal(l.AgentIDs, []string{"guest", "lead-1"}) {
			t.Errorf("after refusals: %+v", l)
		}
		for path, want := range map[string]int{"orbit": 400, "comet": 400, "gone": 400, "prj_none": 403} {
			if status, out := e.call("user:person-1", http.MethodPut, "/v1/projects/"+path+"/leads", obj{"lead_agent_ids": []string{"lead-1"}, "expected_revision": "1"}); status != want {
				t.Errorf("PUT %s: %d %v, want %d", path, status, out, want)
			}
		}
		if status, _ := e.call("user:admin", http.MethodPut, "/v1/projects/prj_none/leads", obj{"lead_agent_ids": []string{"lead-1"}, "expected_revision": "1"}); status != 404 {
			t.Errorf("unknown project: %d", status)
		}

		// A sibling project of the same team is apart.
		if l := e.leads("prj_2"); l.Revision != 1 || len(l.AgentIDs) != 0 {
			t.Errorf("sibling = %+v", l)
		}
		out = e.setLeads("user:person-1", 200, obj{"expected_revision": "2", "clear_all": true})
		if out["revision"] != "3" || out["lead_agent_ids"] != nil {
			t.Errorf("cleared = %v", out)
		}
	})
}

func TestProjectLeads_Rights(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		givenLeads(1)(e)
		assign := func(rev string, ids ...string) obj { return obj{"lead_agent_ids": ids, "expected_revision": rev} }

		// agent:manage and team:manage don't include it, for people and agents.
		e.policy.p = parsePolicy(t, devRule)
		e.setLeads("user:person-1", 403, assign("1", "lead-1"))
		e.setLeads("dev-1", 403, assign("1", "lead-1"))
		// A grant for another team doesn't count.
		e.policy.p = parsePolicy(t, `, {"team": "team-b", "principals": ["user:person-1"], "capabilities": ["project:lead:manage"]}`)
		e.setLeads("user:person-1", 403, assign("1", "lead-1"))

		// An agent with the right may assign others, never itself.
		e.policy.p = parsePolicy(t, devLeadRule)
		e.setLeads("dev-1", 403, assign("1", "dev-1"))
		e.setLeads("dev-1", 403, assign("1", "dev-1", "lead-1"))
		e.setLeads("dev-1", 200, assign("1", "lead-1"))
		if status, _ := e.call("dev-1", http.MethodGet, "/v1/projects/prj_1/leads", nil); status != 200 {
			t.Errorf("GET with project:lead:manage only: %d", status)
		}
		// Somebody else assigned it: it may keep itself, not come back.
		e.policy.p = parsePolicy(t, leadRule+devLeadRule)
		e.setLeads("user:person-1", 200, assign("2", "dev-1"))
		e.setLeads("dev-1", 200, assign("3", "dev-1", "lead-2"))
		e.setLeads("dev-1", 200, assign("4", "lead-2"))
		e.setLeads("dev-1", 403, assign("5", "dev-1", "lead-2"))
		wantLeads("lead-2")(e)
	})
}

// What makes an agent ineligible ends its assignments for good.
func TestProjectLeads_EndForGood(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct{ end, undo func(*provEnv) }{
		"disabled": {func(e *provEnv) { e.setEnabled("guest", false) }, func(e *provEnv) { e.setEnabled("guest", true) }},
		"membership removed": {func(e *provEnv) {
			must(e.t, e.store.RemoveTeamMember(ctx, "team-a", domain.MemberKindAgent, "guest"))
		}, func(e *provEnv) {
			must(e.t, e.store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "team-a", Kind: domain.MemberKindAgent, Principal: "guest"}))
		}},
		"deleted": {func(e *provEnv) { must(e.t, e.store.DeleteAgent(ctx, "guest", domain.Actor{})) }, func(e *provEnv) {
			must(e.t, e.store.CreateAgent(ctx, &domain.Agent{ID: "guest", Name: "guest", TeamID: "team-a"}))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				e := newProvEnv(t, store)
				givenLeads(1)(e)
				must(t, store.CreateAgent(ctx, &domain.Agent{ID: "guest", Name: "guest", TeamID: "team-b"}))
				must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "team-a", Kind: domain.MemberKindAgent, Principal: "guest"}))
				must(t, store.CreateProject(ctx, &domain.Project{ID: "prj_2", Name: "comet", TeamID: "team-a"}))
				must(t, store.CreateProject(ctx, &domain.Project{ID: "prj_3", Name: "other", TeamID: "team-a"}))
				for id, leads := range map[string][]string{"prj_1": {"guest", "lead-1"}, "prj_2": {"guest"}, "prj_3": {"lead-1"}} {
					_, err := store.SetProjectLeads(ctx, domain.ProjectLeadsChange{ProjectID: id, TeamID: "team-a", AgentIDs: leads, ExpectedRevision: 1})
					must(t, err)
				}
				before, _ := e.directory()
				c.end(e)
				after, leads := e.directory()
				if before == after || leads["prj_1"] != "[lead-1]" || leads["prj_2"] != "<nil>" || leads["prj_3"] != "[lead-1]" {
					t.Errorf("etag %s -> %s, leads %v", before, after, leads)
				}
				c.undo(e)
				for id, want := range map[string]int64{"prj_1": 3, "prj_2": 3, "prj_3": 2} {
					if l := e.leads(id); l.Revision != want || slices.Contains(l.AgentIDs, "guest") {
						t.Errorf("%s = %+v, want revision %d without guest", id, l, want)
					}
				}
				e.setLeads("user:person-1", 409, obj{"lead_agent_ids": []string{"guest", "lead-1"}, "expected_revision": "2"})
			})
		})
	}
}

// Membership that the agent keeps another way keeps the assignment.
func TestProjectLeads_StillMember(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		ctx := context.Background()
		givenLeads(2, "lead-1")(e)
		member := &domain.TeamMember{TeamID: "team-a", Kind: domain.MemberKindAgent, Principal: "lead-1"}
		must(t, store.UpsertTeamMember(ctx, member))
		must(t, store.RemoveTeamMember(ctx, "team-a", domain.MemberKindAgent, "lead-1"))
		wantLeads("lead-1")(e)
		must(t, store.UpsertTeamMember(ctx, member))
		e.setAgentTeam("lead-1", "team-b")
		wantLeads("lead-1")(e)
		must(t, store.RemoveTeamMember(ctx, "team-a", domain.MemberKindAgent, "lead-1"))
		wantLeads()(e)
		if l := e.leads("prj_1"); l.Revision != 3 {
			t.Errorf("revision = %d, want 3", l.Revision)
		}
	})
}

func TestProjectLeads_Move(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		ctx := context.Background()
		givenLeads(1)(e)
		patch := func(body obj) {
			t.Helper()
			if status, out := e.call("user:person-1", http.MethodPatch, "/v1/projects/prj_1", body); status != 200 {
				t.Fatalf("PATCH %v: %d %v", body, status, out)
			}
		}
		patch(obj{"name": "orbit-two"})
		patch(obj{"team_id": "team-a"})
		if l := e.leads("prj_1"); l.Revision != 1 {
			t.Errorf("no move: revision %d", l.Revision)
		}
		before, _ := e.directory()
		patch(obj{"team_id": "team-b"})
		if etag, _ := e.directory(); etag == before || e.leads("prj_1").Revision != 2 {
			t.Errorf("empty move: etag %s -> %s, leads %+v", before, etag, e.leads("prj_1"))
		}
		patch(obj{"team_id": "team-a"})
		// An agent in both teams loses it too.
		must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "team-b", Kind: domain.MemberKindAgent, Principal: "lead-1"}))
		e.setLeads("user:person-1", 200, obj{"lead_agent_ids": []string{"lead-1"}, "expected_revision": "3"})
		patch(obj{"team_id": "team-b"})
		wantLeads()(e)
		if l := e.leads("prj_1"); l.Revision != 5 {
			t.Errorf("move: revision %d, want 5", l.Revision)
		}
		// The caller was authorized for the team before the move.
		if _, err := store.SetProjectLeads(ctx, domain.ProjectLeadsChange{ProjectID: "prj_1", TeamID: "team-a", AgentIDs: []string{"lead-1"}, ExpectedRevision: 5}); err == nil {
			t.Error("an edit authorized for the old team passed")
		}
	})
}

func TestProjectLeads_Provisioning(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		e.project("k-project", "orbit")
		body := func(key string, lead bool) obj {
			return obj{"idempotency_key": key, "project_id": "prj_1", "is_project_lead": lead, "agent": obj{"id": "orbit-lead", "name": "orbit-lead", "team_id": "team-a"}}
		}
		preview := func() string {
			out := e.ok("preview", obj{"context": obj{"actor_issuer": testIssuer, "actor_subject": "person-1", "team_id": "team-a"},
				"project_name": "comet", "requested_audience": "AUDIENCE_SCOPE_TEAM", "agents": []obj{{"agent_id": "x", "name": "x", "is_project_lead": true}}})
			if out["project_lead_assignment_supported"] != true {
				t.Errorf("preview = %v", out)
			}
			return fmt.Sprint(out["blocked_reasons"])
		}
		// An ordinary project creator.
		e.refused(403, "DELEGATION_DENIED", "agents", body("k", true))
		noLeadAgent(e)
		if got := preview(); !strings.Contains(got, "agents[0].is_project_lead") || !strings.Contains(got, "missing_right") {
			t.Errorf("blocked = %s", got)
		}
		// The rights of the calling service don't count.
		e.policy.p = parsePolicy(t, `, {"team": "*", "principals": ["agent:service-flow"], "capabilities": ["project:lead:manage"]}`)
		e.refused(403, "DELEGATION_DENIED", "agents", body("k", true))
		// Nor does the right to manage Leads include creating agents.
		only := parsePolicy(t, leadRule)
		only.Hive = append(only.Hive[:2:2], only.Hive[3:]...)
		e.policy.p = only
		e.refused(403, "DELEGATION_DENIED", "agents", body("k", true))

		e.policy.p = parsePolicy(t, leadRule)
		if got := preview(); got != "<nil>" {
			t.Errorf("blocked = %s", got)
		}
		b := body("k", true)
		delete(b, "project_id")
		e.refused(400, "INVALID_CONTEXT", "agents", b)
		self := body("k-self", true)
		self["agent"] = obj{"id": "service-flow", "name": "service-flow", "team_id": "team-a"}
		e.refused(403, "DELEGATION_DENIED", "agents", self)

		first := e.ok("agents", body("k", true))
		if first["project_lead_assigned"] != true || e.leads(e.projectID()).Revision != 2 {
			t.Errorf("answer = %v, leads %+v", first, e.leads(e.projectID()))
		}
		e.refused(409, "IDEMPOTENCY_CONFLICT", "agents", body("k", false))
		e.setEnabled("orbit-lead", false)
		if again := e.ok("agents", body("k", true)); fmt.Sprint(again) != fmt.Sprint(first) {
			t.Errorf("replay = %v, want %v", again, first)
		}
		wantLeads()(e)
	})
}

// Being named in a PUT is a use of a run's agent for good, in any project,
// also when it is cleared again. Only being left out isn't.
func TestProjectLeads_CleanupAfterEdit(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		ctx := context.Background()
		givenRunWithLead(e)
		e.agent("k-dev", "orbit-dev", nil)
		must(t, store.CreateProject(ctx, &domain.Project{ID: "prj_2", Name: "comet", TeamID: "team-a"}))
		for rev, body := range []obj{{"lead_agent_ids": []string{"orbit-dev"}}, {"clear_all": true}} {
			body["expected_revision"] = rev + 1
			if status, out := e.call("user:person-1", http.MethodPut, "/v1/projects/prj_2/leads", body); status != 200 {
				t.Fatalf("PUT %v: %d %v", body, status, out)
			}
		}
		e.refused(409, "RESOURCE_IN_USE", "agents/orbit-dev/conditional-delete", e.cleanAgent("c-dev", "orbit-dev", "k-dev"))
		// The refusal left no fence.
		must(t, store.MarkAgentUsed(ctx, "orbit-dev"))

		// A refused PUT is no use of the agents it names.
		e.setLeads("user:person-1", 409, obj{"lead_agent_ids": []string{"orbit-lead"}, "expected_revision": "1"})
		e.setLeads("user:person-1", 422, obj{"lead_agent_ids": []string{"orbit-lead", "nobody"}, "expected_revision": "2"})

		// Replaced without being named: orbit-lead is still unused, the
		// project isn't.
		e.setLeads("user:person-1", 200, obj{"lead_agent_ids": []string{"lead-1"}, "expected_revision": "2"})
		e.ok("agents/orbit-lead/conditional-delete", e.cleanAgent("c-lead", "orbit-lead", "k-lead"))
		e.setLeads("user:person-1", 200, obj{"clear_all": true, "expected_revision": "3"})
		e.refused(409, "RESOURCE_IN_USE", "projects/prj_1/conditional-delete",
			obj{"idempotency_key": "c", "project_id": "prj_1", "expected_idempotency_key": "k-project", "expected_revision": "1"})
	})
}

// The assignment ends when the agent is fenced, not only when it is gone.
func TestProjectLeads_EndWithFence(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		enroll := &fakeEnrollments{}
		e := newProvEnv(t, store, func(c *ServerConfig) { c.Enrollments = enroll })
		givenRunWithLead(e)
		before, _ := e.directory()
		if out := e.ok("agents/orbit-lead/conditional-delete", e.cleanAgent("c", "orbit-lead", "k-lead")); out["state"] != "PROVISIONING_STEP_STATE_RUNNING" {
			t.Fatalf("cleanup = %v", out)
		}
		if etag, _ := e.directory(); etag == before {
			t.Error("the ETag didn't change")
		}
		wantLeads()(e)
		e.setLeads("user:person-1", 422, obj{"lead_agent_ids": []string{"orbit-lead"}, "expected_revision": "3"})
	})
}
