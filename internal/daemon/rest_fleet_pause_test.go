// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/client"
	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/replace"
)

const (
	pausePath   = "/v1/fleet/pause"
	resumePath  = "/v1/fleet/resume"
	afterTurn   = "AGENT_PAUSE_MODE_AFTER_TURN"
	immediately = "AGENT_PAUSE_MODE_IMMEDIATE"
)

// pauseEnv has team-a with agent-alpha and team-b with agent-beta. root-admin
// may do everything, carol manages team-a, rita reads team-b, and the service
// flow reads every team.
type pauseEnv struct {
	*dbPolicyEnv
	teamB  *domain.Team
	agentB *domain.Agent
}

func newPauseEnv(t *testing.T, store domain.Store) *pauseEnv {
	t.Helper()
	e := &pauseEnv{dbPolicyEnv: newDBPolicyEnvOn(t, store, []string{"root-admin"})}
	ctx := context.Background()
	e.teamB = &domain.Team{ID: NewID("tm"), Name: "team-b"}
	must(t, store.CreateTeam(ctx, e.teamB))
	e.agentB = &domain.Agent{ID: "agent-beta", Name: "agent-beta", TeamID: e.teamB.ID}
	must(t, store.CreateAgent(ctx, e.agentB))
	e.tokens["beta-tok"] = hiveauth.Identity{Subject: e.agentB.ID, Username: e.agentB.ID, AuthMethod: "mtls"}
	e.tokens["flow-tok"] = hiveauth.Identity{Subject: "flow", Username: "flow", AuthMethod: "mtls"}
	e.tokens["nobody-tok"] = hiveauth.Identity{Subject: "sub-nobody", Username: "nobody", AuthMethod: "oidc"}
	e.grant("carol", "team-a", "agent:manage")
	e.grant("rita", "team-b", "agent:read")
	e.grant("flow", "*", "agent:read")
	return e
}

func (e *pauseEnv) snapshot(want int, method, path, token string, body any) *hivev1.FleetPauseSnapshot {
	e.t.Helper()
	raw := e.expect(want, method, path, token, body)
	s := &hivev1.FleetPauseSnapshot{}
	if want == http.StatusOK {
		must(e.t, wire.Unmarshal(raw, s))
	}
	return s
}

func (e *pauseEnv) pause(want int, token string, body map[string]any) *hivev1.FleetPauseSnapshot {
	e.t.Helper()
	return e.snapshot(want, http.MethodPost, pausePath, token, body)
}

func (e *pauseEnv) resume(want int, token string, body map[string]any) *hivev1.FleetPauseSnapshot {
	e.t.Helper()
	return e.snapshot(want, http.MethodPost, resumePath, token, body)
}

// mine is the state that the agent's runner sees. Its revision is above 0, or
// the watch would wait.
func (e *pauseEnv) mine(token string) *hivev1.AgentPauseState {
	e.t.Helper()
	s := &hivev1.AgentPauseState{}
	must(e.t, wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/pause/watch", token, nil), s))
	return s
}

func pauseTargets(list []*hivev1.ScopedAgentPause) []string {
	ids := []string{}
	for _, p := range list {
		ids = append(ids, p.GetTargetId())
	}
	return ids
}

func TestStaleResumeCannotClearNewStop(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newPauseEnv(t, store)
		seen := e.pause(http.StatusOK, "root-tok", map[string]any{"all": true, "mode": afterTurn}).GetRevision()
		stopped := e.pause(http.StatusOK, "root-tok", map[string]any{"all": true, "mode": immediately, "expected_revision": seen, "reason": "stop"})
		if stopped.GetRevision() != seen+1 {
			t.Fatalf("stop = %v", stopped)
		}
		e.resume(http.StatusConflict, "root-tok", map[string]any{"all": true, "expected_revision": seen})
		e.pause(http.StatusConflict, "root-tok", map[string]any{"all": true, "mode": afterTurn, "expected_revision": "0"})
		if s := e.mine("agent-tok"); !s.GetPaused() || s.GetMode() != hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE || s.GetRevision() != seen+1 {
			t.Errorf("after the stale resume = %v", s)
		}
		// A direct call may leave the revision out.
		if s := e.resume(http.StatusOK, "root-tok", map[string]any{"all": true}); s.GetFort().GetPaused() || s.GetRevision() != seen+2 {
			t.Errorf("resumed = %v", s)
		}
	})
}

func TestScopedPauseBlocksOnlyTargetedTeamOrAgentsAndRejectsEmptyRequest(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newPauseEnv(t, store)
		a, b := e.teamA.ID, e.teamB.ID

		for _, body := range []map[string]any{
			{},
			{"all": false, "team_ids": []string{}, "agent_ids": []string{}},
			{"all": true, "team_ids": []string{a}},
			{"all": true, "agent_ids": []string{e.agentA.ID}},
			{"team_ids": []string{""}},
		} {
			e.resume(http.StatusBadRequest, "root-tok", body)
			body["mode"] = immediately
			e.pause(http.StatusBadRequest, "root-tok", body)
		}
		for _, mode := range []any{nil, "AGENT_PAUSE_MODE_UNSPECIFIED", 7} {
			body := map[string]any{"all": true}
			if mode != nil {
				body["mode"] = mode
			}
			e.pause(http.StatusBadRequest, "root-tok", body)
		}

		// One bad target and nothing changes, whichever comes first.
		for _, c := range []struct {
			want   int
			token  string
			teams  []string
			agents []string
		}{
			{http.StatusForbidden, "carol-tok", []string{a, b}, nil},
			{http.StatusForbidden, "carol-tok", []string{a}, []string{e.agentB.ID}},
			{http.StatusNotFound, "carol-tok", []string{a, "tm_nope"}, nil},
			{http.StatusNotFound, "root-tok", []string{a, b}, []string{e.agentA.ID, "nope"}},
			{http.StatusForbidden, "reader-tok", nil, []string{e.agentB.ID}},
			{http.StatusForbidden, "reader-tok", nil, []string{"nope"}},
			{http.StatusForbidden, "agent-tok", nil, []string{e.agentA.ID}},
			{http.StatusForbidden, "flow-tok", []string{a}, nil},
		} {
			e.pause(c.want, c.token, map[string]any{"mode": immediately, "team_ids": c.teams, "agent_ids": c.agents})
			e.resume(c.want, c.token, map[string]any{"team_ids": c.teams, "agent_ids": c.agents})
		}
		if s := e.snapshot(http.StatusOK, http.MethodGet, pausePath, "root-tok", nil); s.GetRevision() != 0 || s.GetFort().GetPaused() || len(s.GetTeams())+len(s.GetAgents()) != 0 {
			t.Fatalf("after refusals = %v", s)
		}

		// Carol pauses her team: only its agents stop.
		if s := e.pause(http.StatusOK, "carol-tok", map[string]any{"mode": immediately, "team_ids": []string{a, a}, "reason": "team"}); !slices.Equal(pauseTargets(s.GetTeams()), []string{a}) ||
			s.GetTeams()[0].GetState().GetUpdatedBy() != "carol" || s.GetTeams()[0].GetState().GetPausedAt() == nil {
			t.Errorf("team pause = %v", s)
		}
		if s := e.mine("agent-tok"); !s.GetPaused() || s.GetReason() != "team" {
			t.Errorf("agent of the team = %v", s)
		}
		// Nothing about it reaches an agent of another team.
		if s := e.mine("beta-tok"); s.GetPaused() || s.GetRevision() != 1 || s.GetLastStopRevision() != 0 || s.GetReason() != "" || s.GetUpdatedBy() != "" {
			t.Errorf("agent of another team = %v", s)
		}
		e.pause(http.StatusOK, "root-tok", map[string]any{"mode": afterTurn, "agent_ids": []string{e.agentB.ID, e.agentA.ID}})

		// Everybody sees what they may list.
		for _, c := range []struct {
			token         string
			teams, agents []string
		}{
			{"root-tok", []string{a}, []string{e.agentA.ID, e.agentB.ID}},
			{"flow-tok", []string{a}, []string{e.agentA.ID, e.agentB.ID}},
			{"carol-tok", []string{a}, []string{e.agentA.ID}},
			{"reader-tok", []string{}, []string{e.agentB.ID}},
			{"nobody-tok", []string{}, []string{}},
			{"beta-tok", []string{}, []string{}},
		} {
			for _, path := range []string{pausePath, pausePath + "/watch?after_revision=1"} {
				s := e.snapshot(http.StatusOK, http.MethodGet, path, c.token, nil)
				if s.GetRevision() != 2 || s.GetFort() == nil || !slices.Equal(pauseTargets(s.GetTeams()), c.teams) || !slices.Equal(pauseTargets(s.GetAgents()), c.agents) {
					t.Errorf("%s as %s = %v", path, c.token, s)
				}
			}
		}
		e.expect(http.StatusUnauthorized, http.MethodGet, pausePath, "", nil)
		e.expect(http.StatusNotFound, http.MethodGet, "/v1/agents/me/pause/watch", "root-tok", nil)
	})
}

func TestScopedResumeDoesNotBypassBroaderFortOrTeamPause(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newPauseEnv(t, store)
		agent, team := []string{e.agentA.ID}, []string{e.teamA.ID}
		e.pause(http.StatusOK, "root-tok", map[string]any{"mode": afterTurn, "all": true})
		e.pause(http.StatusOK, "root-tok", map[string]any{"mode": immediately, "team_ids": team})
		e.pause(http.StatusOK, "root-tok", map[string]any{"mode": afterTurn, "agent_ids": agent})

		if s := e.resume(http.StatusOK, "carol-tok", map[string]any{"agent_ids": agent}); !s.GetFort().GetPaused() || len(s.GetTeams()) != 1 || len(s.GetAgents()) != 0 {
			t.Errorf("agent resumed = %v", s)
		}
		if s := e.mine("agent-tok"); !s.GetPaused() || s.GetMode() != hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE {
			t.Errorf("agent under the pauses of its team and the Fort = %v", s)
		}
		if s := e.resume(http.StatusOK, "root-tok", map[string]any{"all": true}); s.GetFort().GetPaused() || len(s.GetTeams()) != 1 {
			t.Errorf("Fort resumed = %v", s)
		}
		if s := e.mine("agent-tok"); !s.GetPaused() {
			t.Errorf("agent under the pause of its team = %v", s)
		}
		if s := e.mine("beta-tok"); s.GetPaused() {
			t.Errorf("agent of another team = %v", s)
		}
		e.pause(http.StatusOK, "root-tok", map[string]any{"mode": afterTurn, "all": true})
		e.resume(http.StatusOK, "carol-tok", map[string]any{"team_ids": team})
		if s := e.mine("agent-tok"); !s.GetPaused() || s.GetMode() != hivev1.AgentPauseMode_AGENT_PAUSE_MODE_AFTER_TURN || s.GetLastStopRevision() != 2 {
			t.Errorf("agent under the pause of the Fort = %v", s)
		}
	})
}

// bootPause is agent_pause of GET /v1/agents/me/provisioning, read with its
// Proto type and with the client's.
func (e *pauseEnv) bootPause(token string) *hivev1.AgentPauseState {
	e.t.Helper()
	raw := e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", token, nil)
	var body struct {
		AgentPause json.RawMessage `json:"agent_pause"`
	}
	must(e.t, json.Unmarshal(raw, &body))
	s := &hivev1.AgentPauseState{}
	must(e.t, wire.Unmarshal(body.AgentPause, s))
	var c client.ProvisioningResponse
	must(e.t, json.Unmarshal(raw, &c))
	if c.AgentPause == nil || c.AgentPause.Paused != s.GetPaused() || c.AgentPause.Revision != s.GetRevision() || c.AgentPause.LastStopRevision != s.GetLastStopRevision() {
		e.t.Errorf("client reads %+v from %s", c.AgentPause, body.AgentPause)
	}
	return s
}

func TestFleetPauseEscalationAndProvisioning(t *testing.T) {
	path := sqlitetest.Path(t)
	store, err := sqlite.Open(path)
	must(t, err)
	e := newPauseEnv(t, store)
	for _, id := range []string{e.agentA.ID, e.agentB.ID} {
		e.grant(id, "self", "role:read", "memory:read", "agent:manage")
	}
	check := func(what string, s *hivev1.AgentPauseState, mode hivev1.AgentPauseMode, revision, stop uint64) {
		t.Helper()
		if s.GetPaused() != (mode != 0) || s.GetMode() != mode || s.GetRevision() != revision || s.GetLastStopRevision() != stop || (s.GetPausedAt() != nil) != s.GetPaused() {
			t.Errorf("%s = %v, want mode %s, revision %d, last stop %d", what, s, mode, revision, stop)
		}
	}
	const (
		running  = hivev1.AgentPauseMode_AGENT_PAUSE_MODE_UNSPECIFIED
		graceful = hivev1.AgentPauseMode_AGENT_PAUSE_MODE_AFTER_TURN
		stopped  = hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE
	)
	check("never paused", e.bootPause("agent-tok"), running, 0, 0)

	// Only admins of the Fort; an agent never, whatever it holds.
	e.grant(e.agentB.ID, "*", "agent:manage", "policy:admin")
	for _, tok := range []string{"agent-tok", "beta-tok", "carol-tok", "reader-tok", "flow-tok", "nobody-tok"} {
		e.pause(http.StatusForbidden, tok, map[string]any{"mode": immediately, "all": true})
		e.resume(http.StatusForbidden, tok, map[string]any{"all": true})
	}
	e.grant("nobody", "*", "policy:manage")
	check("after refusals", e.bootPause("agent-tok"), running, 0, 0)

	check("graceful", e.pause(http.StatusOK, "nobody-tok", map[string]any{"mode": afterTurn, "all": true}).GetFort(), graceful, 1, 0)
	check("escalated", e.pause(http.StatusOK, "root-tok", map[string]any{"mode": immediately, "all": true}).GetFort(), stopped, 2, 2)
	check("provisioning", e.bootPause("agent-tok"), stopped, 2, 2)
	e.resume(http.StatusOK, "root-tok", map[string]any{"all": true})
	check("the Fort's quick stop and resume", e.bootPause("agent-tok"), running, 3, 2)

	e.pause(http.StatusOK, "root-tok", map[string]any{"mode": immediately, "team_ids": []string{e.teamA.ID}})
	e.resume(http.StatusOK, "root-tok", map[string]any{"team_ids": []string{e.teamA.ID}})
	check("the team's quick stop and resume", e.bootPause("agent-tok"), running, 5, 4)
	check("another team", e.bootPause("beta-tok"), running, 5, 2)
	e.pause(http.StatusOK, "root-tok", map[string]any{"mode": afterTurn, "agent_ids": []string{e.agentA.ID}, "reason": "look"})

	// All of it survives a restart.
	must(t, store.Close())
	again, err := sqlite.Open(path)
	must(t, err)
	t.Cleanup(func() { again.Close() })
	p, err := again.GetAgentPause(context.Background(), e.agentA.ID)
	must(t, err)
	check("after a restart", agentPauseProto(p), graceful, 6, 4)
	fleet, err := again.GetFleetPause(context.Background())
	if err != nil || fleet.Revision != 6 || fleet.Fort.LastStopRevision != 2 || len(fleet.Scopes) != 1 || fleet.Scopes[0].Reason != "look" {
		t.Errorf("fleet after a restart = %+v, %v", fleet, err)
	}
}

func TestFleetPauseWatchWakesOnRevision(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newPauseEnv(t, store)
		serve := func(wait time.Duration) string {
			health := NewHealthService()
			srv := NewServer(ServerConfig{
				OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"}, Health: health, Store: store,
				Provisioning: NewProvisioningService(store, health, 10), pauseWait: wait,
			})
			ts := httptest.NewServer(srv.Handler)
			t.Cleanup(ts.Close)
			return ts.URL
		}
		ctx := context.Background()
		url := serve(time.Minute)
		type answer struct {
			who      string
			revision uint64
			paused   bool
			err      error
		}
		answers := make(chan answer, 3)
		start := func(revision uint64) {
			for _, tok := range []string{"agent-tok", "beta-tok"} {
				go func() {
					s, err := client.New(url, tok).WatchMyPause(ctx, revision)
					answers <- answer{tok, s.GetRevision(), s.GetPaused(), err}
				}()
			}
			go func() {
				s, err := client.New(url, "flow-tok").WatchFleetPause(ctx, revision)
				answers <- answer{"flow-tok", s.GetRevision(), len(s.GetTeams()) > 0, err}
			}()
		}
		admin := client.New(url, "root-tok")
		for revision, paused := range []bool{true, false} {
			start(uint64(revision))
			select {
			case a := <-answers:
				t.Fatalf("answered without a change: %+v", a)
			case <-time.After(150 * time.Millisecond):
			}
			changed := time.Now()
			var err error
			if paused {
				_, err = admin.PauseFleet(ctx, &hivev1.PauseAgentsRequest{Mode: hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE, TeamIds: []string{e.teamA.ID}})
			} else {
				_, err = admin.ResumeFleet(ctx, &hivev1.ResumeAgentsRequest{TeamIds: []string{e.teamA.ID}})
			}
			must(t, err)
			for range 3 {
				select {
				case a := <-answers:
					// Every watch wakes, also of agents that aren't affected.
					if a.err != nil || a.revision != uint64(revision)+1 || a.paused != (paused && a.who != "beta-tok") {
						t.Errorf("revision %d: %+v", revision+1, a)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("a watch did not wake")
				}
			}
			if d := time.Since(changed); d > 3*time.Second {
				t.Errorf("woke after %s", d)
			}
		}

		// Without a change: the current state, after the wait.
		short := serve(50 * time.Millisecond)
		if s, err := client.New(short, "agent-tok").WatchMyPause(ctx, 2); err != nil || s.GetRevision() != 2 || s.GetPaused() || s.GetLastStopRevision() != 1 {
			t.Errorf("timed out = %v, %v", s, err)
		}
		if s, err := client.New(short, "flow-tok").WatchFleetPause(ctx, 2); err != nil || s.GetRevision() != 2 {
			t.Errorf("fleet timed out = %v, %v", s, err)
		}
	})
}

// A paused agent is neither woken nor replaced; others are.
func TestPausedAgentIsNotWokenOrReplaced(t *testing.T) {
	e, n := newWakeRESTEnv(t)
	ctx := context.Background()
	other := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	must(t, e.store.CreateTeam(ctx, other))
	n.vm.State, n.vm.ExitReason = "stopped", "stopped"
	wakePath := "/v1/agents/" + e.agentA.ID + "/wake"

	for _, target := range []map[string]any{{"all": true}, {"team_ids": []string{e.teamA.ID}}, {"agent_ids": []string{e.agentA.ID}}} {
		pause := map[string]any{"mode": afterTurn, "reason": "maintenance"}
		for k, v := range target {
			pause[k] = v
		}
		e.expect(http.StatusOK, http.MethodPost, pausePath, "root-tok", pause)
		m := wakeBody(t, e.expect(http.StatusConflict, http.MethodPost, wakePath, "flow-tok", nil), "held", "error", "hold_check")
		if m["hold_check"] != "paused" || !strings.Contains(m["error"].(string), "maintenance") {
			t.Errorf("wake while paused by %v = %v", target, m)
		}
		e.expect(http.StatusAccepted, http.MethodPost, "/v1/agents/"+e.agentA.ID+"/replace", "root-tok", nil)
		e.svc.RunPending(ctx)
		list, err := e.store.ListAgentReplacements(ctx, e.agentA.ID, 1)
		if err != nil || len(list) != 1 || list[0].State != domain.ReplacementFailed || list[0].HoldCheck != replace.HoldCheckPaused {
			t.Errorf("replacement while paused by %v = %+v, %v", target, list, err)
		}
		e.expect(http.StatusOK, http.MethodPost, resumePath, "root-tok", target)
	}
	if len(n.calls) != 0 {
		t.Errorf("the VM was touched: %v", n.calls)
	}

	e.expect(http.StatusOK, http.MethodPost, pausePath, "root-tok", map[string]any{"mode": immediately, "team_ids": []string{other.ID}})
	wakeBody(t, e.expect(http.StatusAccepted, http.MethodPost, wakePath, "flow-tok", nil), "waking", "agent_id", "nexus_vm_id", "recreated")
}

// The cases of Proto's contract-tests/hive_agent_pause.json for the requests.
func TestFleetPauseVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/hive_agent_pause.json")
	must(t, err)
	type vector struct {
		ID     string
		Status int
		Body   json.RawMessage
	}
	var v struct{ Pauses, Resumes []vector }
	must(t, json.Unmarshal(raw, &v))
	if len(v.Pauses) == 0 || len(v.Resumes) == 0 {
		t.Fatal("no vectors")
	}
	for path, vectors := range map[string][]vector{pausePath: v.Pauses, resumePath: v.Resumes} {
		for _, c := range vectors {
			t.Run(path+"/"+c.ID, func(t *testing.T) {
				store, err := openTestStore(t)
				must(t, err)
				t.Cleanup(func() { store.Close() })
				e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
				ctx := context.Background()
				for _, id := range []string{"team_1", "team_2"} {
					must(t, store.CreateTeam(ctx, &domain.Team{ID: id, Name: strings.ReplaceAll(id, "_", "-")}))
				}
				for _, id := range []string{"agt_1", "agt_2"} {
					must(t, store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "team_1"}))
				}
				// Bring the Fort to the revision that the case expects.
				var in struct {
					Expected uint64 `json:"expected_revision,string"`
				}
				must(t, json.Unmarshal(c.Body, &in))
				for range in.Expected {
					_, err := store.ChangeFleetPause(ctx, domain.FleetPauseChange{All: true, Mode: domain.PauseAfterTurn})
					must(t, err)
				}
				e.expect(c.Status, http.MethodPost, path, "root-tok", c.Body)
			})
		}
	}
}
