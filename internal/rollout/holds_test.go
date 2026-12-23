// SPDX-License-Identifier: Apache-2.0
package rollout_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	flowv1 "github.com/Work-Fort/Proto/gen/go/workfort/flow/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flow"
	"github.com/Work-Fort/Hive/internal/rollout"
)

// fakeHolds answers hold lookups like Flow, per agent; agents without an
// answer are clear.
type fakeHolds struct {
	mu      sync.Mutex
	answers map[string]flow.HoldResult
	lookups []string
}

func (f *fakeHolds) ActiveHold(_ context.Context, agentID string) flow.HoldResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, agentID)
	if r, ok := f.answers[agentID]; ok {
		return r
	}
	return flow.HoldResult{State: flow.HoldClear}
}

func (f *fakeHolds) set(agentID string, r flow.HoldResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[agentID] = r
}

func (f *fakeHolds) looked(agentID string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, id := range f.lookups {
		if id == agentID {
			n++
		}
	}
	return n
}

var (
	holdClear = flow.HoldResult{State: flow.HoldClear}
	holdDown  = flow.HoldResult{State: flow.HoldUnavailable, Err: errors.New("Flow answered HTTP 503")}
)

func holdHeld(agentID, id string, gen uint32) flow.HoldResult {
	return flow.HoldResult{State: flow.HoldHeld, Hold: &flowv1.Hold{
		HoldId: id, Generation: gen, State: "holding", Reason: "check its work",
		Target: &flowv1.HoldTarget{Kind: "agent", Id: agentID},
	}}
}

// withHolds rebuilds the env's service with a hold lookup.
func (e *env) withHolds() *fakeHolds {
	h := &fakeHolds{answers: map[string]flow.HoldResult{}}
	n := 0
	e.svc = rollout.New(rollout.Config{Store: e.store, Profiles: e.profiles, Replace: e.repl, Holds: h,
		NewID: func() string { n++; return fmt.Sprintf("ro_h%d", n) }})
	return h
}

func (e *env) agent(r *domain.AccountRollout, id string) *domain.RolloutAgent {
	e.t.Helper()
	for _, a := range e.get(r.ID).Agents {
		if a.AgentID == id {
			return a
		}
	}
	e.t.Fatalf("agent %s not in rollout %s", id, r.ID)
	return nil
}

func (e *env) replacements(agentID string) int {
	e.t.Helper()
	list, err := e.store.ListAgentReplacements(e.ctx, agentID, 50)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(list)
}

// A held agent and one whose lookup fails are skipped, unchanged; the rest of
// the rollout goes on and finishes without pausing.
func TestRolloutSkipsHeldAndUnavailable(t *testing.T) {
	e := newEnv(t)
	h := e.withHolds()
	h.set("a1", holdHeld("a1", "hld_a1", 3))
	h.set("a2", holdDown)
	_, r, err := e.svc.Create(e.ctx, rollout.Request{All: true, Account: "agy", Actor: "kaz", Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	for e.step() {
	}
	if got := e.status(r); got != "a1=skipped a2=skipped a3=pending a4=updated ops=draining" {
		t.Fatalf("status: %s (%s)", got, e.get(r.ID).Message)
	}
	a1, a2 := e.agent(r, "a1"), e.agent(r, "a2")
	if a1.HoldCheck != domain.HoldCheckHeld || a1.HoldID != "hld_a1" || !strings.HasPrefix(a1.Reason, "Held: ") ||
		!strings.Contains(a1.Reason, "generation 3") || !strings.Contains(a1.Reason, "check its work") {
		t.Errorf("a1: %+v", a1)
	}
	if a2.HoldCheck != domain.HoldCheckUnavailable || a2.HoldID != "" || !strings.HasPrefix(a2.Reason, "Hold lookup unavailable: ") ||
		!strings.Contains(a2.Reason, "HTTP 503") {
		t.Errorf("a2: %+v", a2)
	}
	// Not mutated: same profile, no replacement queued.
	for _, id := range []string{"a1", "a2"} {
		if e.account(id) != "claude-work/opus" || e.replacements(id) != 0 {
			t.Errorf("%s changed: %s, %d replacements", id, e.account(id), e.replacements(id))
		}
	}
	if got := e.get(r.ID); got.State != domain.RolloutRunning {
		t.Errorf("a held agent paused the rollout: %s %q", got.State, got.Message)
	}
	e.finish("ops", domain.ReplacementApplied, "")
	for e.step() {
	}
	got := e.get(r.ID)
	if got.State != domain.RolloutDone || !strings.Contains(got.Message, "2 of 5 agents switched. 1 pending their next turn") ||
		!strings.Contains(got.Message, "1 held, 1 lookup unavailable") {
		t.Errorf("done: %s %q", got.State, got.Message)
	}
	// Each agent is looked up once, right before its own change.
	for _, id := range []string{"a1", "a2", "a3", "a4", "ops"} {
		if h.looked(id) != 1 {
			t.Errorf("%s looked up %d times", id, h.looked(id))
		}
	}
	// Resume never retries held agents (they are skipped, not failed).
	if _, err := e.svc.Resume(e.ctx, r.ID, "kaz"); !errors.Is(err, domain.ErrRolloutConflict) {
		t.Errorf("resume a done rollout: %v", err)
	}
}

// The hold changes generation mid-rollout: the agent passed its own check,
// then a new hold appeared while it drained, so its replacement left the VM
// alone (the replace service's recheck). The rollout skips it like one held at
// its start, gives it its previous profile back and goes on.
func TestRolloutHoldGenerationChangesMidRollout(t *testing.T) {
	e := newEnv(t)
	h := e.withHolds()
	h.set("a2", holdHeld("a2", "hld_a2", 1))
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1", "a2", "ops"}, Account: "agy", Actor: "kaz", Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	// a1 is clear at its start: profile saved, replacement queued.
	e.step()
	if e.account("a1") != "agy/gemini-pro" || e.agent(r, "a1").Status != domain.RolloutAgentDraining {
		t.Fatalf("a1 not started: %s %s", e.account("a1"), e.status(r))
	}
	// A hold (generation 2) appears during a1's drain; the replacement defers.
	h.set("a1", holdHeld("a1", "hld_a1", 2))
	list, _ := e.store.ListAgentReplacements(e.ctx, "a1", 1)
	list[0].State, list[0].HoldCheck, list[0].HoldID = domain.ReplacementFailed, domain.HoldCheckHeld, "hld_a1"
	list[0].Error = "Deferred (held): held by Flow hold hld_a1 (generation 2, state holding). The agent was not stopped."
	if err := e.store.UpdateAgentReplacement(e.ctx, list[0]); err != nil {
		t.Fatal(err)
	}
	// a2's hold was released and taken again with a new generation.
	h.set("a2", holdHeld("a2", "hld_a2", 5))
	for e.step() {
	}
	a1 := e.agent(r, "a1")
	if a1.Status != domain.RolloutAgentSkipped || a1.HoldCheck != domain.HoldCheckHeld || a1.HoldID != "hld_a1" ||
		!strings.Contains(a1.Reason, "generation 2") || e.account("a1") != "claude-work/opus" {
		t.Errorf("a1: %+v, profile %s", a1, e.account("a1"))
	}
	a2 := e.agent(r, "a2")
	if a2.Status != domain.RolloutAgentSkipped || !strings.Contains(a2.Reason, "generation 5") || e.replacements("a2") != 0 {
		t.Errorf("a2: %+v", a2)
	}
	if got := e.get(r.ID); got.State != domain.RolloutRunning || e.agent(r, "ops").Status != domain.RolloutAgentDraining {
		t.Errorf("rollout did not go on: %s %q %s", got.State, got.Message, e.status(r))
	}
	e.finish("ops", domain.ReplacementApplied, "")
	for e.step() {
	}
	if got := e.get(r.ID); got.State != domain.RolloutDone || !strings.Contains(got.Message, "2 held, 0 lookup unavailable") {
		t.Errorf("done: %s %q", got.State, got.Message)
	}
}

// A released agent is not picked up by the rollout that skipped it, only by a
// fresh admission: the next rollout.
func TestRolloutReleasedAgentNeedsFreshRun(t *testing.T) {
	e := newEnv(t)
	h := e.withHolds()
	h.set("a1", holdHeld("a1", "hld_a1", 1))
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1", "a2"}, Account: "agy", Actor: "kaz", Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	for e.step() {
	}
	h.set("a1", holdClear) // released
	e.finish("a2", domain.ReplacementApplied, "")
	for e.step() {
	}
	if got := e.get(r.ID); got.State != domain.RolloutDone || e.status(r) != "a1=skipped a2=switched" || e.account("a1") != "claude-work/opus" {
		t.Fatalf("first: %s %s %s", got.State, e.status(r), e.account("a1"))
	}
	if e.step() || e.account("a1") != "claude-work/opus" {
		t.Error("a finished rollout came back to the released agent")
	}
	_, r2, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1"}, Account: "agy", Actor: "kaz", Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	e.step()
	if e.account("a1") != "agy/gemini-pro" || e.agent(r2, "a1").Status != domain.RolloutAgentDraining {
		t.Errorf("fresh run: %s %s", e.account("a1"), e.status(r2))
	}
}

// An automatic switch skips a held agent and switches the others.
func TestAutoSwitchSkipsHeldAgent(t *testing.T) {
	e := newEnv(t)
	h := e.withHolds()
	for _, id := range []string{"a1", "a2"} {
		e.autoSwitch(id, true, "agy")
	}
	h.set("a1", holdHeld("a1", "hld_a1", 7))
	r, err := e.svc.CreateAutoSwitch(e.ctx, rollout.AutoSwitchRequest{Account: "agy", Agents: []string{"a1", "a2"}, Actor: "flow"})
	if err != nil {
		t.Fatal(err)
	}
	for e.step() {
	}
	e.finish("a2", domain.ReplacementApplied, "")
	for e.step() {
	}
	got := e.get(r.ID)
	if got.State != domain.RolloutDone || e.status(r) != "a1=skipped a2=switched" {
		t.Fatalf("auto: %s %s", got.State, e.status(r))
	}
	if a1 := e.agent(r, "a1"); a1.HoldCheck != domain.HoldCheckHeld || a1.HoldID != "hld_a1" || e.account("a1") != "claude-work/opus" || e.replacements("a1") != 0 {
		t.Errorf("a1: %+v %s", a1, e.account("a1"))
	}
	// Once released, the next auto switch admits it.
	h.set("a1", holdClear)
	if _, err := e.svc.CreateAutoSwitch(e.ctx, rollout.AutoSwitchRequest{Account: "agy", Agents: []string{"a1"}, Actor: "flow"}); err != nil {
		t.Fatal(err)
	}
	e.step()
	if e.account("a1") != "agy/gemini-pro" {
		t.Errorf("released agent not switched: %s", e.account("a1"))
	}
}

// Without a hold lookup nothing changes.
func TestRolloutWithoutHolds(t *testing.T) {
	e := newEnv(t)
	_, r, err := e.svc.Create(e.ctx, rollout.Request{AgentIDs: []string{"a1"}, Account: "agy", Actor: "kaz", Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	e.step()
	if e.agent(r, "a1").Status != domain.RolloutAgentDraining {
		t.Errorf("a1: %s", e.status(r))
	}
}
