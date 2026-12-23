// SPDX-License-Identifier: Apache-2.0
package rollout_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/rollout"
)

// fakeReplacer queues replacements like replace.Service, without Nexus.
type fakeReplacer struct {
	store domain.Store
	n     int
}

func (f *fakeReplacer) Request(ctx context.Context, agent *domain.Agent, actor, source string) (*domain.AgentReplacement, error) {
	f.n++
	return f.store.CreateAgentReplacement(ctx, &domain.AgentReplacement{
		ID: fmt.Sprintf("rp_%d", f.n), AgentID: agent.ID, NexusVMID: agent.NexusVMID, Actor: actor, Source: source,
	})
}

func (f *fakeReplacer) RequestWithPrevProfile(ctx context.Context, agent *domain.Agent, actor, source string, prev *domain.ProfileSpec) (*domain.AgentReplacement, error) {
	f.n++
	return f.store.CreateAgentReplacement(ctx, &domain.AgentReplacement{
		ID: fmt.Sprintf("rp_%d", f.n), AgentID: agent.ID, NexusVMID: agent.NexusVMID, Actor: actor, Source: source,
		PrevProfile: prev, PrevProfileSaved: true,
	})
}

type env struct {
	t        *testing.T
	ctx      context.Context
	store    domain.Store
	profiles *daemon.ProfileService
	svc      *rollout.Service
	repl     *fakeReplacer
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	e := &env{t: t, ctx: ctx, store: store, profiles: daemon.NewProfileService(store), repl: &fakeReplacer{store: store}}
	n := 0
	e.svc = rollout.New(rollout.Config{Store: store, Profiles: e.profiles, Replace: e.repl, NewID: func() string { n++; return fmt.Sprintf("ro_%d", n) }})

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.CreateTeam(ctx, &domain.Team{ID: "tm_a", Name: "team-a"}))
	must(store.CreateTeam(ctx, &domain.Team{ID: "tm_infra", Name: "infrastructure"}))
	must(store.CreateProviderAccount(ctx, &domain.ProviderAccount{Name: "claude-work", Kind: domain.AccountKindClaudeACP, CredentialRef: "work"}))
	must(store.CreateProviderAccount(ctx, &domain.ProviderAccount{Name: "agy", Kind: domain.AccountKindAgyACP}))
	must(store.CreateProviderAccount(ctx, &domain.ProviderAccount{Name: "agy2", Kind: domain.AccountKindAgyACP}))
	for acct, models := range map[string][]string{"claude-work": {"opus"}, "agy": {"gemini-pro"}, "agy2": {"g1", "g2"}} {
		var list []domain.DiscoveredModel
		for _, m := range models {
			list = append(list, domain.DiscoveredModel{ModelID: m})
		}
		_, err := store.AddDiscoveredModels(ctx, acct, list, 100)
		must(err)
	}
	for _, a := range []*domain.Agent{
		{ID: "a1", Name: "a1", TeamID: "tm_a", NexusVMID: "vm1"},
		{ID: "a2", Name: "a2", TeamID: "tm_a", NexusVMID: "vm2"},
		{ID: "a3", Name: "a3-dev", TeamID: "tm_a"},
		{ID: "a4", Name: "a4", TeamID: "tm_a", NexusVMID: "vm4"},
		{ID: "ops", Name: "ops", TeamID: "tm_infra", NexusVMID: "vm5"},
	} {
		must(store.CreateAgent(ctx, a))
		_, err := e.profiles.SaveAgentProfile(ctx, a, domain.ProfileSpec{Account: "claude-work", Model: "opus", Settings: map[string]any{"temperature": 0.5}}, false)
		must(err)
	}
	a4, err := store.GetAgent(ctx, "a4")
	must(err)
	a4.Switch.Enabled, a4.Switch.Step = false, domain.SwitchOff
	must(store.UpdateAgentSwitch(ctx, "a4", &a4.Switch))
	return e
}

func (e *env) account(agentID string) string {
	e.t.Helper()
	p, err := e.store.GetAgentProfile(e.ctx, agentID)
	if err != nil {
		e.t.Fatal(err)
	}
	return p.Account + "/" + p.Model
}

func (e *env) step() bool {
	e.t.Helper()
	busy, err := e.svc.Step(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return busy
}

func (e *env) get(id string) *domain.AccountRollout {
	e.t.Helper()
	r, err := e.svc.Get(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) status(r *domain.AccountRollout) string {
	var parts []string
	for _, a := range e.get(r.ID).Agents {
		parts = append(parts, a.AgentID+"="+string(a.Status))
	}
	return strings.Join(parts, " ")
}

// finish ends the replacement of agentID.
func (e *env) finish(agentID string, state domain.ReplacementState, msg string) {
	e.t.Helper()
	list, err := e.store.ListAgentReplacements(e.ctx, agentID, 1)
	if err != nil || len(list) == 0 {
		e.t.Fatalf("replacements of %s = %v, %v", agentID, list, err)
	}
	list[0].State, list[0].Error = state, msg
	if err := e.store.UpdateAgentReplacement(e.ctx, list[0]); err != nil {
		e.t.Fatal(err)
	}
}

func TestPlan(t *testing.T) {
	e := newEnv(t)
	plan := func(req rollout.Request) (*rollout.Plan, error) { return e.svc.Plan(e.ctx, req) }

	for name, req := range map[string]rollout.Request{
		"no account":       {All: true},
		"unknown account":  {All: true, Account: "nope"},
		"unknown model":    {All: true, Account: "agy", Model: "nope"},
		"unknown preset":   {All: true, Account: "agy", Preset: "nope"},
		"no selection":     {Account: "agy"},
		"two selections":   {All: true, TeamID: "tm_a", Account: "agy"},
		"no default model": {All: true, Account: "agy2"},
	} {
		if _, err := plan(req); !errors.Is(err, domain.ErrInvalidProfile) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := plan(rollout.Request{AgentIDs: []string{"nope"}, Account: "agy"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent: err = %v", err)
	}
	denied := errors.New("denied")
	var asked []string
	if _, err := plan(rollout.Request{All: true, Account: "agy", Authorize: func(team string) error {
		asked = append(asked, team)
		if team == "tm_infra" {
			return denied
		}
		return nil
	}}); !errors.Is(err, denied) || len(asked) != 2 {
		t.Errorf("authorize: err = %v, asked %v", err, asked)
	}

	p, err := plan(rollout.Request{All: true, Account: "agy", CallerID: "a2"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range p.Agents {
		got = append(got, fmt.Sprintf("%s:%s:%s>%s", a.AgentID, a.Action, a.FromModel, a.ToModel))
	}
	// Helpers go last; the caller is skipped.
	want := "a1:switch:opus>gemini-pro a2:skip:opus>gemini-pro a3:update:opus>gemini-pro a4:update:opus>gemini-pro ops:switch:opus>gemini-pro"
	if strings.Join(got, " ") != want {
		t.Errorf("plan = %v", got)
	}
	if p.DefaultModel != "gemini-pro" || p.AccountKind != domain.AccountKindAgyACP || p.Harness != "agy" {
		t.Errorf("plan = %+v", p)
	}
	if !strings.Contains(p.Agents[1].Reason, "cannot switch itself") || !strings.Contains(p.Agents[2].Reason, "next turn") ||
		!strings.Contains(p.Agents[3].Reason, "switched on") {
		t.Errorf("reasons = %q / %q / %q", p.Agents[1].Reason, p.Agents[2].Reason, p.Agents[3].Reason)
	}
	// The caller stays on claude-work, so there is a fallback.
	if p.AllOnOneAccount || len(p.FallbackCandidates) != 1 || p.FallbackCandidates[0] != "ops" {
		t.Errorf("fallback = %v %v", p.AllOnOneAccount, p.FallbackCandidates)
	}

	p, err = plan(rollout.Request{All: true, Account: "agy"})
	if err != nil || !p.AllOnOneAccount || !strings.Contains(p.DangerMessage(), "fallback") {
		t.Errorf("all agents: %v, %+v", err, p)
	}
	// The switched-off agent is no fallback.
	if p, err = plan(rollout.Request{All: true, Account: "agy", Exclude: []string{"a4"}}); err != nil || !p.AllOnOneAccount {
		t.Errorf("exclude switched-off: %v %v", err, p.AllOnOneAccount)
	}
	if p, err = plan(rollout.Request{All: true, Account: "agy", Exclude: []string{"ops"}}); err != nil || p.AllOnOneAccount {
		t.Errorf("keep ops: %v %v", err, p.AllOnOneAccount)
	}

	// Already on the account; the team is found by name.
	p, err = plan(rollout.Request{TeamID: "team-a", Account: "claude-work"})
	if err != nil || p.TeamID != "tm_a" || len(p.Agents) != 4 {
		t.Fatalf("team plan: %v %+v", err, p)
	}
	for _, a := range p.Agents {
		if a.Action != domain.RolloutActionSkip || !strings.Contains(a.Reason, "Already on") {
			t.Errorf("%s: %s %s", a.AgentID, a.Action, a.Reason)
		}
	}
	if _, _, err := e.svc.Create(e.ctx, rollout.Request{TeamID: "tm_a", Account: "claude-work"}); !errors.Is(err, domain.ErrInvalidProfile) {
		t.Errorf("nothing to do: %v", err)
	}

	// An explicit model must be offered; a model is kept where offered.
	p, err = plan(rollout.Request{AgentIDs: []string{"a1"}, Account: "agy2", Model: "g2"})
	if err != nil || p.Agents[0].ToModel != "g2" {
		t.Errorf("explicit model: %v %+v", err, p)
	}
}

func TestRolloutRun(t *testing.T) {
	e := newEnv(t)
	req := rollout.Request{All: true, Account: "agy", Actor: "kaz"}
	p, _, err := e.svc.Create(e.ctx, req)
	if !errors.Is(err, rollout.ErrConfirmationRequired) || p == nil || !p.AllOnOneAccount {
		t.Fatalf("unconfirmed: %v", err)
	}
	req.Confirm = true
	_, r, err := e.svc.Create(e.ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if done, total := r.Counts(); done != 0 || total != 5 || !r.Confirmed {
		t.Errorf("counts = %d of %d", done, total)
	}
	if _, _, err := e.svc.Create(e.ctx, req); !errors.Is(err, domain.ErrRolloutActive) {
		t.Errorf("second rollout: %v", err)
	}
	if _, err := e.svc.Plan(e.ctx, req); err != nil {
		t.Errorf("dry run while active: %v", err)
	}

	// a1: profile saved, replacement queued, then it is verified.
	if !e.step() || e.account("a1") != "agy/gemini-pro" || e.account("a2") != "claude-work/opus" {
		t.Fatalf("after first step: %s, %s", e.account("a1"), e.status(r))
	}
	if p, _ := e.store.GetAgentProfile(e.ctx, "a1"); p.Settings["temperature"] != 0.5 {
		t.Errorf("settings = %v", p.Settings)
	}
	if e.step() || e.status(r) != "a1=draining a2=waiting a3=waiting a4=waiting ops=waiting" {
		t.Errorf("waiting for a1: %s", e.status(r))
	}
	e.finish("a1", domain.ReplacementApplied, "")
	e.step()
	e.step()
	if e.status(r) != "a1=switched a2=draining a3=waiting a4=waiting ops=waiting" {
		t.Errorf("a1 switched: %s", e.status(r))
	}

	// a2 fails: back to its profile, the rollout pauses.
	e.finish("a2", domain.ReplacementFailed, "The agent was not ready.")
	e.step()
	got := e.get(r.ID)
	if got.State != domain.RolloutPaused || !strings.Contains(got.Message, "a2 failed") || e.account("a2") != "claude-work/opus" {
		t.Errorf("after failure: %s %q %s", got.State, got.Message, e.account("a2"))
	}
	if e.step() {
		t.Error("a paused rollout went on")
	}
	if _, err := e.svc.Skip(e.ctx, r.ID, "a1", "kaz"); !errors.Is(err, domain.ErrRolloutConflict) {
		t.Errorf("skip a switched agent: %v", err)
	}
	if _, err := e.svc.Skip(e.ctx, "active", "a2", "kaz"); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Resume(e.ctx, r.ID, "kaz"); err != nil || got.State != domain.RolloutRunning {
		t.Fatalf("resume: %v", err)
	}

	// a3 (no VM) gets the profile and waits for its next turn, a4 (switched
	// off) only gets the profile; ops goes last.
	for e.step() {
	}
	if e.status(r) != "a1=switched a2=skipped a3=pending a4=updated ops=draining" || e.account("a3") != "agy/gemini-pro" {
		t.Errorf("profile only: %s", e.status(r))
	}
	if rev, _ := e.store.GetProfileRevision(e.ctx, "a4"); rev.RestartRequestedRevision != 0 {
		t.Errorf("a switched-off agent got a restart request: %+v", rev)
	}
	if rev, _ := e.store.GetProfileRevision(e.ctx, "a3"); rev.RestartRequestedRevision != rev.ProfileRevision {
		t.Errorf("an agent without VM got no restart request: %+v", rev)
	}
	e.finish("ops", domain.ReplacementApplied, "")
	for e.step() {
	}
	got = e.get(r.ID)
	// a3 is still pending: the rollout does not wait for it.
	if done, total := got.Counts(); got.State != domain.RolloutDone || done != 3 || total != 5 || got.FinishedAt.IsZero() ||
		!strings.Contains(got.Message, "1 pending their next turn") {
		t.Errorf("done: %s %d of %d (%s)", got.State, done, total, got.Message)
	}
	if _, err := e.svc.Get(e.ctx, "active"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("active after done: %v", err)
	}
	if _, err := e.svc.Pause(e.ctx, r.ID, "kaz"); !errors.Is(err, domain.ErrRolloutConflict) {
		t.Errorf("pause when done: %v", err)
	}
	if e.repl.n != 3 {
		t.Errorf("replacements requested = %d, want 3", e.repl.n)
	}
}

func TestRolloutCancelAndRollBack(t *testing.T) {
	e := newEnv(t)
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1", "a2", "a3"}, Account: "agy"})
	if err != nil {
		t.Fatal(err)
	}
	e.step()

	// The replacement rolls back: a1 gets its profile before it starts again.
	list, _ := e.store.ListAgentReplacements(e.ctx, "a1", 1)
	e.svc.RolledBack(e.ctx, list[0])
	if e.account("a1") != "claude-work/opus" {
		t.Errorf("rolled back to %s", e.account("a1"))
	}

	// Cancel waits for a1.
	got, err := e.svc.Cancel(e.ctx, "", "kaz")
	if err != nil || got.State != domain.RolloutCancelling {
		t.Fatalf("cancel: %v %v", err, got)
	}
	if _, _, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a2"}, Account: "agy"}); !errors.Is(err, domain.ErrRolloutActive) {
		t.Errorf("create while cancelling: %v", err)
	}
	e.finish("a1", domain.ReplacementApplied, "")
	for e.step() {
	}
	e.step()
	got = e.get(r.ID)
	if got.State != domain.RolloutCancelled || e.status(r) != "a1=switched a2=cancelled a3=cancelled" || e.account("a2") != "claude-work/opus" {
		t.Errorf("cancelled: %s %s", got.State, e.status(r))
	}

	// Without an agent in progress, cancel ends it at once; a new one may start.
	_, r, err = e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a2"}, Account: "agy"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Pause(e.ctx, r.ID, "kaz"); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Cancel(e.ctx, r.ID, "kaz"); err != nil || got.State != domain.RolloutCancelled {
		t.Errorf("cancel paused: %v %v", err, got.State)
	}
}

func TestRolloutWithoutNexus(t *testing.T) {
	e := newEnv(t)
	svc := rollout.New(rollout.Config{Store: e.store, Profiles: e.profiles, NewID: func() string { return "ro_x" }})
	_, r, err := svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1"}, Account: "agy"})
	if err != nil || r.Agents[0].Action != domain.RolloutActionUpdate {
		t.Fatalf("create: %v %+v", err, r)
	}
	for busy := true; busy; {
		if busy, err = svc.Step(e.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := svc.Get(e.ctx, r.ID); got.State != domain.RolloutDone || got.Agents[0].Status != domain.RolloutAgentUpdated {
		t.Errorf("done = %+v", got)
	}
}

// brokenRestore cannot restore profiles, e.g. because the old account was
// deleted during the rollout.
type brokenRestore struct{ *daemon.ProfileService }

func (brokenRestore) RestoreAgentProfile(context.Context, *domain.Agent, *domain.ProfileSpec) error {
	return errors.New("account claude-work not found")
}

// A failed restore still fails the agent, so the rollout pauses and can be
// cancelled.
func TestRolloutRestoreFails(t *testing.T) {
	for _, cancelFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelling=%t", cancelFirst), func(t *testing.T) {
			e := newEnv(t)
			e.svc = rollout.New(rollout.Config{Store: e.store, Profiles: brokenRestore{e.profiles}, Replace: e.repl, NewID: func() string { return "ro_x" }})
			_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1", "a2"}, Account: "agy"})
			if err != nil {
				t.Fatal(err)
			}
			e.step()
			if cancelFirst {
				if _, err := e.svc.Cancel(e.ctx, r.ID, "kaz"); err != nil {
					t.Fatal(err)
				}
			}
			e.finish("a1", domain.ReplacementFailed, "The agent was not ready.")
			for e.step() {
			}
			e.step()
			got := e.get(r.ID)
			a := got.Agents[0]
			if !strings.Contains(a.Reason, "The agent was not ready.") || !strings.Contains(a.Reason, "account claude-work not found") ||
				!strings.Contains(a.Reason, "by hand") {
				t.Errorf("reason = %q", a.Reason)
			}
			if cancelFirst {
				if got.State != domain.RolloutCancelled || e.status(r) != "a1=cancelled a2=cancelled" {
					t.Errorf("cancel: %s %s", got.State, e.status(r))
				}
				return
			}
			if got.State != domain.RolloutPaused || e.status(r) != "a1=failed a2=waiting" {
				t.Fatalf("paused: %s %s", got.State, e.status(r))
			}
			if got, err := e.svc.Cancel(e.ctx, r.ID, "kaz"); err != nil || got.State != domain.RolloutCancelled {
				t.Errorf("cancel: %v %v", err, got)
			}
		})
	}
}

// lossyStore loses the next stored replacement ID, as if Hive stopped right
// after queuing the replacement.
type lossyStore struct {
	rollout.Store
	lose bool
}

func (s *lossyStore) UpdateRolloutAgent(ctx context.Context, a *domain.RolloutAgent) error {
	if s.lose && a.ReplacementID != "" {
		s.lose = false
		return errors.New("hive stopped")
	}
	return s.Store.UpdateRolloutAgent(ctx, a)
}

func TestRolloutAdoptsQueuedReplacement(t *testing.T) {
	e := newEnv(t)
	store := &lossyStore{Store: e.store, lose: true}
	e.svc = rollout.New(rollout.Config{Store: store, Profiles: e.profiles, Replace: e.repl, NewID: func() string { return "ro_x" }})
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1"}, Account: "agy"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Step(e.ctx); err == nil {
		t.Fatal("the lost update did not fail the step")
	}
	if a := e.get(r.ID).Agents[0]; a.Status != domain.RolloutAgentDraining || a.ReplacementID != "" {
		t.Fatalf("after the stop: %+v", a)
	}
	e.step()
	if a := e.get(r.ID).Agents[0]; a.ReplacementID != "rp_1" || e.repl.n != 1 {
		t.Fatalf("replacement = %q, requested %d times", a.ReplacementID, e.repl.n)
	}
	e.finish("a1", domain.ReplacementApplied, "")
	for e.step() {
	}
	if got := e.get(r.ID); got.State != domain.RolloutDone || e.status(r) != "a1=switched" {
		t.Errorf("done: %s %s", got.State, e.status(r))
	}
}

// A deleted agent stays in the rollout's history.
func TestRolloutKeepsDeletedAgents(t *testing.T) {
	e := newEnv(t)
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1", "a3"}, Account: "agy"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.DeleteAgent(e.ctx, "a3", domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	if _, total := e.get(r.ID).Counts(); total != 2 {
		t.Errorf("total = %d after the delete", total)
	}
	e.step()
	e.finish("a1", domain.ReplacementApplied, "")
	for e.step() {
	}
	got := e.get(r.ID)
	if got.State != domain.RolloutDone || e.status(r) != "a1=switched a3=skipped" || !strings.Contains(got.Agents[1].Reason, "deleted") {
		t.Errorf("done: %s %s %q", got.State, e.status(r), got.Agents[1].Reason)
	}
}

// fakeCredentials reports the refs that are not mounted.
type fakeCredentials struct {
	missing map[string]bool
	checked []string
}

func (f *fakeCredentials) PreflightCredential(_ context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error {
	f.checked = append(f.checked, agent.ID+":"+prof.CredentialRef)
	if f.missing[prof.CredentialRef] {
		return fmt.Errorf("%w: credential_ref %q is not mounted in VM %s (expected /run/workfort-auth/%s)",
			domain.ErrCredentialNotMounted, prof.CredentialRef, agent.NexusVMID, prof.CredentialRef)
	}
	return nil
}

// A missing credential leaves the agent's profile alone, queues nothing and
// pauses the rollout.
func TestRolloutCredentialPreflight(t *testing.T) {
	e := newEnv(t)
	creds := &fakeCredentials{missing: map[string]bool{"two": true}}
	e.svc.Credentials = creds
	if err := e.store.CreateProviderAccount(e.ctx, &domain.ProviderAccount{Name: "claude-two", Kind: domain.AccountKindClaudeACP, CredentialRef: "two"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AddDiscoveredModels(e.ctx, "claude-two", []domain.DiscoveredModel{{ModelID: "opus"}}, 100); err != nil {
		t.Fatal(err)
	}
	before, err := e.store.GetProfileRevision(e.ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1", "a4"}, Account: "claude-two", Model: "opus", Actor: "kaz"})
	if err != nil {
		t.Fatal(err)
	}
	e.step()
	got := e.get(r.ID)
	if got.State != domain.RolloutPaused || e.status(r) != "a1=failed a4=waiting" {
		t.Fatalf("after preflight: %s %s", got.State, e.status(r))
	}
	if reason := got.Agents[0].Reason; !strings.Contains(reason, `"two"`) || !strings.Contains(reason, "/run/workfort-auth/two") || !strings.Contains(reason, "vm1") {
		t.Errorf("reason = %q", reason)
	}
	if e.account("a1") != "claude-work/opus" || e.repl.n != 0 {
		t.Errorf("profile %s, replacements %d", e.account("a1"), e.repl.n)
	}
	if after, _ := e.store.GetProfileRevision(e.ctx, "a1"); *after != *before {
		t.Errorf("revision changed: %+v -> %+v", before, after)
	}

	// Mounted now: resuming switches it. The switched-off a4 is not checked.
	creds.missing = nil
	if _, err := e.svc.Resume(e.ctx, r.ID, "kaz"); err != nil {
		t.Fatal(err)
	}
	for e.step() {
	}
	if e.status(r) != "a1=draining a4=waiting" || e.account("a1") != "claude-two/opus" || e.repl.n != 1 {
		t.Errorf("after resume: %s %s %d", e.status(r), e.account("a1"), e.repl.n)
	}
	e.finish("a1", domain.ReplacementApplied, "")
	for e.step() {
	}
	if e.status(r) != "a1=switched a4=updated" || strings.Join(creds.checked, ",") != "a1:two,a1:two" {
		t.Errorf("end: %s, checked %v", e.status(r), creds.checked)
	}
}

type fakeSleeper map[string]bool

func (f fakeSleeper) Asleep(_ context.Context, a *domain.Agent) bool { return f[a.ID] }

// A sleeping agent is previewed as asleep and counted as switched once its
// replacement ends, with the note; a running one is unchanged.
func TestRolloutAsleepAgent(t *testing.T) {
	e := newEnv(t)
	e.svc.Sleep = fakeSleeper{"a2": true}
	plan, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1", "a2"}, Account: "agy", Model: "gemini-pro", Actor: "kaz"})
	if err != nil {
		t.Fatal(err)
	}
	for _, pa := range plan.Agents {
		asleep := false
		for _, w := range pa.Warnings {
			asleep = asleep || strings.Contains(w, "asleep")
		}
		if asleep != (pa.AgentID == "a2") || pa.Action != domain.RolloutActionSwitch {
			t.Errorf("%s: action %s warnings %v", pa.AgentID, pa.Action, pa.Warnings)
		}
	}
	for e.step() {
	}
	e.finish("a1", domain.ReplacementApplied, "")
	for e.step() {
	}
	e.finish("a2", domain.ReplacementApplied, "Switched while asleep; it starts on the new account at its next wake (not verified).")
	for e.step() {
	}
	got := e.get(r.ID)
	if got.State != domain.RolloutDone || e.status(r) != "a1=switched a2=switched" {
		t.Fatalf("%s %s", got.State, e.status(r))
	}
	if got.Agents[0].Reason != "" || !strings.Contains(got.Agents[1].Reason, "while asleep") {
		t.Errorf("reasons %q %q", got.Agents[0].Reason, got.Agents[1].Reason)
	}
}
