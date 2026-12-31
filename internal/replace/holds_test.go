// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flow"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// fakeHolds answers hold lookups like Flow. Each lookup gets the current
// answer; set changes it.
type fakeHolds struct {
	mu     sync.Mutex
	answer domain.HoldResult
	agents []string
}

func (f *fakeHolds) ActiveHold(_ context.Context, agentID string) domain.HoldResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.agents = append(f.agents, agentID)
	return f.answer
}

func (f *fakeHolds) set(r domain.HoldResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = r
}

func (f *fakeHolds) lookups() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.agents)
}

var (
	holdClear = domain.HoldResult{State: domain.HoldClear}
	holdDown  = domain.HoldResult{State: domain.HoldUnavailable, Err: errors.New("Flow answered HTTP 503")}
)

func holdHeld(gen uint32) domain.HoldResult {
	return domain.HoldResult{State: domain.HoldHeld, Hold: &domain.Hold{
		ID: "hld_1", Generation: gen, State: "holding", Reason: "check its work",
	}}
}

func (e *env) withHolds(answer domain.HoldResult) *fakeHolds {
	h := &fakeHolds{answer: answer}
	e.svc.Holds = h
	return h
}

// deferred runs the worker once and checks that r ended deferred, the lock is
// free and nothing leaked.
func (e *env) deferred(label, part string) *domain.AgentReplacement {
	e.t.Helper()
	e.svc.RunPending(context.Background())
	r := e.latest()
	if r.State != domain.ReplacementFailed || !strings.HasPrefix(r.Error, "Deferred ("+label+")") || !strings.Contains(r.Error, part) {
		e.t.Fatalf("state %s error %q, want deferred (%s) %q\ncalls %v", r.State, r.Error, label, part, e.vms.calls)
	}
	if _, err := e.store.GetReplacementLock(context.Background(), "dev"); !errors.Is(err, domain.ErrNotFound) {
		e.t.Errorf("lock not released: %v", err)
	}
	if !strings.Contains(e.logs.String(), "action=agent.replacement.deferred") {
		e.t.Error("no deferred audit entry")
	}
	// Recorded on the replacement (also through the store), so a rollout can
	// tell a deferral from a failure.
	if want := map[string]string{"held": HoldCheckHeld, "hold lookup unavailable": HoldCheckUnavailable}[label]; want != "" && r.HoldCheck != want && r.HoldCheck != HoldCheckNexusHeld {
		e.t.Errorf("hold_check = %q, want %q", r.HoldCheck, want)
	}
	for _, secret := range []string{oldSecret, newSecret, "unrelated-secret", "added-value"} {
		if strings.Contains(e.logs.String(), secret) || strings.Contains(r.Error, secret) {
			e.t.Errorf("%q leaked into the log or error", secret)
		}
	}
	return r
}

func TestHolds_ReplacementAdmission(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer domain.HoldResult
		label  string
		part   string
		check  string
	}{
		"held":        {holdHeld(3), "held", "hld_1", "hold_check=held"},
		"unavailable": {holdDown, "hold lookup unavailable", "HTTP 503", "hold_check=unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				h := e.withHolds(tc.answer)
				e.request(domain.ReplacementSourceManual)
				r := e.deferred(tc.label, tc.part)
				e.calls() // not even a drain
				if wantID := map[string]string{"held": "hld_1"}[name]; r.HoldID != wantID {
					t.Errorf("hold_id = %q, want %q", r.HoldID, wantID)
				}
				e.config(acpImage, oldSecret, false)
				if h.lookups() != 1 || h.agents[0] != "dev" {
					t.Errorf("lookups = %v", h.agents)
				}
				if !strings.Contains(e.logs.String(), tc.check) {
					t.Errorf("audit lacks %s", tc.check)
				}
			})
		})
	}
}

// A released hold admits the next replacement, and a new hold (with a new
// generation) is seen at once: nothing is cached.
func TestHolds_ReleasedAdmitsFreshAndGenerationChanges(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		h := e.withHolds(holdHeld(3))
		e.request(domain.ReplacementSourceManual)
		e.deferred("held", "generation 3")

		h.set(holdClear)
		e.vms.calls = nil
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "image "+openaiImage, "env", "start")

		h.set(holdHeld(4))
		e.vms.calls = nil
		e.request(domain.ReplacementSourceManual)
		e.deferred("held", "generation 4")
		e.calls()
	})
}

func TestHolds_AppearsMidDrain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer domain.HoldResult
		label  string
		calls  []string
	}{
		// A held agent keeps its drain: it must not take new work.
		"held": {holdHeld(3), "held", []string{"drain"}},
		// Otherwise the agent goes back to work as it was.
		"unavailable": {holdDown, "hold lookup unavailable", []string{"drain", "cancel"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				h := e.withHolds(holdClear)
				e.vms.hook = func(op string) {
					if op == "drain" {
						h.set(tc.answer)
					}
				}
				e.request(domain.ReplacementSourceManual)
				e.deferred(tc.label, "not stopped")
				e.calls(tc.calls...)
				if e.vms.state() != "running" {
					t.Errorf("the agent was left %s", e.vms.state())
				}
			})
		})
	}
}

// After a restart in the stopping step, the hold is checked again right
// before the stop.
func TestHolds_RecheckedBeforeStopAfterRestart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.withHolds(holdHeld(3))
		r := e.request(domain.ReplacementSourceManual)
		r.State, r.DrainedAt = domain.ReplacementStopping, time.Now()
		if err := e.store.UpdateAgentReplacement(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		e.vms.drain = "drained"
		e.deferred("held", "not stopped")
		e.calls()
	})
}

// A hold that appears while a failed start is retried stops the retries; the
// VM is not started again.
func TestHolds_StopsRetries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		h := e.withHolds(holdClear)
		e.vms.fail["start"], e.vms.failTimes["start"] = errState, 1
		e.vms.hook = func(op string) {
			if op == "start" {
				h.set(holdHeld(3))
			}
		}
		e.request(domain.ReplacementSourceManual)
		e.deferred("held", "did not start the VM")
		e.calls("drain", "stop", "image "+openaiImage, "env", "start")
		if e.vms.state() == "running" {
			t.Error("the held agent was started")
		}
	})
}

// A rollback does not start a VM that became held meanwhile.
func TestHolds_RollbackStart(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]domain.HoldResult{"held": holdHeld(3), "unavailable": holdDown} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				h := e.withHolds(holdClear)
				e.vms.fail["image "+openaiImage] = errState
				n := 0
				e.vms.hook = func(op string) {
					if op == "image "+openaiImage {
						if n++; n == maxAttempts {
							h.set(answer)
						}
					}
				}
				e.request(domain.ReplacementSourceManual)
				e.deferred(map[string]string{"held": "held", "unavailable": "hold lookup unavailable"}[name], "not rolled back")
				if slices.Contains(e.vms.calls, "start") || slices.Contains(e.vms.calls, "image "+acpImage) {
					t.Errorf("calls = %v", e.vms.calls)
				}
				if e.vms.state() == "running" {
					t.Error("the VM was started")
				}
			})
		})
	}
}

// A direct Nexus hold is never overridden, also when Flow says clear.
func TestHolds_NexusDenialDespiteFlowClear(t *testing.T) {
	t.Parallel()
	t.Run("VM reports a hold", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t)
			e.withHolds(holdClear)
			e.vms.vm.Hold = &domain.VMHold{Held: true, Generation: 7, HoldID: "hld_n"}
			e.request(domain.ReplacementSourceManual)
			e.deferred("held", "Nexus holds VM vm1 (hold hld_n)")
			e.calls()
		})
	})
	t.Run("start refused", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t)
			e.withHolds(holdClear)
			e.vms.fail["start"] = &nexus.APIError{Op: "start vm", Status: http.StatusConflict, Detail: "vm is held"}
			e.request(domain.ReplacementSourceManual)
			r := e.deferred("held", "Nexus refused to start the VM")
			// Refused once and not retried or rolled back.
			e.calls("drain", "stop", "image "+openaiImage, "env", "start")
			if !strings.Contains(e.logs.String(), "hold_check=nexus_held") || r.State != domain.ReplacementFailed {
				t.Error("no nexus_held audit")
			}
		})
	})
}

// Without a Flow URL, nothing is looked up and replacements run as before.
func TestHolds_OffWithoutFlow(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
	})
}

func (e *wakeEnv) stopped() {
	e.node.vms["vm1"].State, e.node.vms["vm1"].ExitReason = "stopped", "stopped"
}

func TestHolds_Wake(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		e := newWakeEnv(t)
		e.stopped()
		e.svc.Holds = &fakeHolds{answer: holdHeld(3)}
		_, err := e.wake()
		we := e.refused(err, WakeHeld)
		if we.HoldCheck != HoldCheckHeld || we.HoldID != "hld_1" || !strings.Contains(we.Error(), "hld_1") {
			t.Errorf("err = %+v", we)
		}
		e.calls()
		if !strings.Contains(e.logs.String(), "outcome=held") || !strings.Contains(e.logs.String(), "hold_id=hld_1") {
			t.Errorf("audit: %s", e.logs)
		}
	})
	t.Run("unavailable", func(t *testing.T) {
		e := newWakeEnv(t)
		e.stopped()
		e.svc.Holds = &fakeHolds{answer: holdDown}
		_, err := e.wake()
		if we := e.refused(err, WakeHoldUnavailable); we.HoldCheck != HoldCheckUnavailable {
			t.Errorf("err = %+v", we)
		}
		e.calls()
		if !strings.Contains(e.logs.String(), "outcome=hold_unavailable") {
			t.Errorf("audit: %s", e.logs)
		}
	})
	t.Run("released admits fresh", func(t *testing.T) {
		e := newWakeEnv(t)
		e.stopped()
		h := &fakeHolds{answer: holdHeld(3)}
		e.svc.Holds = h
		_, err := e.wake()
		e.refused(err, WakeHeld)
		h.set(holdClear)
		res, err := e.wake()
		if err != nil || res.Status != WakeWaking {
			t.Fatalf("wake = %+v, %v", res, err)
		}
	})
	t.Run("Nexus hold despite Flow clear", func(t *testing.T) {
		e := newWakeEnv(t)
		e.stopped()
		e.node.vms["vm1"].Hold = &domain.VMHold{Held: true, HoldID: "hld_n"}
		e.svc.Holds = &fakeHolds{answer: holdClear}
		_, err := e.wake()
		if we := e.refused(err, WakeHeld); we.HoldCheck != HoldCheckNexusHeld || we.HoldID != "hld_n" {
			t.Errorf("err = %+v", we)
		}
		e.calls()
	})
	t.Run("Nexus refuses the start despite Flow clear", func(t *testing.T) {
		e := newWakeEnv(t)
		e.stopped()
		e.node.fail["start"] = &nexus.APIError{Op: "start vm", Status: http.StatusConflict, Detail: "vm is held"}
		e.svc.Holds = &fakeHolds{answer: holdClear}
		_, err := e.wake()
		if we := e.refused(err, WakeHeld); we.HoldCheck != HoldCheckNexusHeld {
			t.Errorf("err = %+v", we)
		}
	})
	t.Run("hold appears before the start", func(t *testing.T) {
		e := newWakeEnv(t)
		e.node.vms["vm1"].State, e.node.vms["vm1"].ExitReason = "stopped", "crashed"
		h := &fakeHolds{answer: holdClear}
		e.svc.Holds = h
		e.node.onCall = func(op string) {
			if strings.HasPrefix(op, "env") {
				h.set(holdHeld(4))
			}
		}
		_, err := e.wake()
		e.refused(err, WakeHeld)
		if slices.Contains(e.node.calls, "start vm1") {
			t.Errorf("calls = %v", e.node.calls)
		}
	})
}

// The real Flow client: only an explicit "active": false wakes the agent;
// 404, 401, a malformed body or Flow down defer it.
func TestHolds_WakeWithFlowClient(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"clear":     {200, `{"active":false}`, WakeWaking},
		"held":      {200, `{"active":true,"hold":{"hold_id":"hld_1","generation":2,"target":{"kind":"agent","id":"dev"},"state":"holding"}}`, WakeHeld},
		"404":       {404, `{"active":false}`, WakeHoldUnavailable},
		"401":       {401, ``, WakeHoldUnavailable},
		"403":       {403, ``, WakeHoldUnavailable},
		"malformed": {200, `{"active":`, WakeHoldUnavailable},
		"no active": {200, `{}`, WakeHoldUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("target") != "agent:dev" {
					t.Errorf("target = %q", r.URL.Query().Get("target"))
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c, err := flow.NewHoldClient(flow.HoldConfig{URL: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			e := newWakeEnv(t)
			e.stopped()
			e.svc.Holds = c
			res, err := e.wake()
			if tc.want == WakeWaking {
				if err != nil || res.Status != WakeWaking {
					t.Fatalf("wake = %+v, %v", res, err)
				}
				return
			}
			e.refused(err, tc.want)
			e.calls()
		})
	}
}

// A wake of a running agent changes nothing, so it never asks Flow: it stays
// already_running even when Flow holds the agent or cannot be reached.
func TestHolds_WakeRunningIgnoresFlow(t *testing.T) {
	for name, answer := range map[string]domain.HoldResult{"held": holdHeld(3), "unavailable": holdDown} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			h := &fakeHolds{answer: answer}
			e.svc.Holds = h
			res, err := e.wake()
			if err != nil || res.Status != WakeAlreadyRunning {
				t.Fatalf("wake = %+v, %v", res, err)
			}
			e.calls()
		})
	}
}

// A reaped VM is not recreated while Flow holds the agent or cannot say.
func TestHolds_WakeRecreate(t *testing.T) {
	for name, tc := range map[string]struct {
		answer domain.HoldResult
		status string
	}{
		"held":        {holdHeld(3), WakeHeld},
		"unavailable": {holdDown, WakeHoldUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			e := newWakeEnv(t)
			delete(e.node.vms, "vm1")
			e.spec()
			e.verified(openaiImage)
			e.svc.Holds = &fakeHolds{answer: tc.answer}
			_, err := e.wake()
			e.refused(err, tc.status)
			if len(e.node.created) != 0 {
				t.Errorf("created = %+v", e.node.created)
			}
			e.calls()
		})
	}
}

// Flow's local runtime is asked to start the agent only when Flow clears it.
func TestHolds_WakeFlowRuntime(t *testing.T) {
	for name, tc := range map[string]struct {
		answer domain.HoldResult
		status string
	}{
		"held":        {holdHeld(3), WakeHeld},
		"unavailable": {holdDown, WakeHoldUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeFlow{code: http.StatusOK, body: `{"status":"started"}`}
			e := flowEnv(t, f)
			e.svc.Holds = &fakeHolds{answer: tc.answer}
			_, err := e.wake()
			e.refused(err, tc.status)
			if len(f.paths) != 0 {
				t.Errorf("Flow runtime called: %v", f.paths)
			}
		})
	}
	t.Run("clear", func(t *testing.T) {
		f := &fakeFlow{code: http.StatusOK, body: `{"status":"started"}`}
		e := flowEnv(t, f)
		e.svc.Holds = &fakeHolds{answer: holdClear}
		res, err := e.wake()
		if err != nil || res.Status != WakeWaking {
			t.Fatalf("wake = %+v, %v", res, err)
		}
	})
}

// RestartHoldSkip is asked by team profile changes before they restart an
// agent: only agents Hive would replace are looked up.
// unpausedStore has no paused agents, and nothing else.
type unpausedStore struct{ Store }

func (unpausedStore) GetAgentPause(context.Context, string) (domain.AgentPause, error) {
	return domain.AgentPause{}, nil
}

func TestHolds_RestartHoldSkip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	agent := &domain.Agent{ID: "dev", Name: "dev", NexusVMID: "vm-1", Switch: domain.AgentSwitch{Enabled: true}}
	var nilSvc *Service
	if nilSvc.RestartHoldSkip(ctx, agent) != nil {
		t.Error("nil service")
	}
	s := &Service{Config: Config{Store: unpausedStore{}}}
	if s.RestartHoldSkip(ctx, agent) != nil {
		t.Error("without Flow")
	}
	h := &fakeHolds{answer: holdHeld(2)}
	s.Holds = h
	skip := s.RestartHoldSkip(ctx, agent)
	if skip == nil || skip.Check != HoldCheckHeld || skip.HoldID != "hld_1" || skip.AgentName != "dev" || !strings.Contains(skip.Detail, "generation 2") {
		t.Fatalf("held: %+v", skip)
	}
	h.set(holdDown)
	if skip := s.RestartHoldSkip(ctx, agent); skip == nil || skip.Check != HoldCheckUnavailable || skip.Held() || skip.Label() != "lookup unavailable" {
		t.Errorf("unavailable: %+v", skip)
	}
	h.set(holdClear)
	if skip := s.RestartHoldSkip(ctx, agent); skip != nil {
		t.Errorf("clear: %+v", skip)
	}
	n := h.lookups()
	h.set(holdHeld(2))
	for _, a := range []*domain.Agent{
		{ID: "novm", Switch: domain.AgentSwitch{Enabled: true}},
		{ID: "off", NexusVMID: "vm-2"},
	} {
		if skip := s.RestartHoldSkip(ctx, a); skip != nil {
			t.Errorf("%s: %+v", a.ID, skip)
		}
	}
	if h.lookups() != n {
		t.Error("looked up agents Hive would not replace")
	}
}
