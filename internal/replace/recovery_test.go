// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const externalImage = "localhost/adjutant-acp-external:v9"

type recEnv struct {
	*env
	p *fakeProfiles
}

// newRecoveryEnv has an agent that cannot start: its VM runs vmImage, Nexus
// gave up restarting it and Adjutant reports start_failed. Its own profile is
// {Account: "broken"}, and its runtime needs no environment.
func newRecoveryEnv(t *testing.T, vmImage string) *recEnv {
	t.Helper()
	e := newEnv(t)
	e.prof.Runtime = "adjutant-acp"
	e.vms.vm.Image = vmImage
	e.vms.vm.Health = &domain.VMHealth{GaveUp: true, Restarts: 5}
	e.vms.ready, e.vms.unhealthy, e.vms.rev, e.vms.bootRev = false, ReasonStartFailed, 5, 10
	e.vms.images = append(e.vms.images, externalImage)
	p := &fakeProfiles{e: e, own: &domain.ProfileSpec{Account: "broken"}}
	e.svc.RestoreProfile = p.restore
	e.svc.OwnProfile = func(context.Context, string) (*domain.ProfileSpec, error) { return p.own, nil }
	return &recEnv{env: e, p: p}
}

// baseline records the agent's verified state.
func (e *recEnv) baseline(image, managed string, own *domain.ProfileSpec) {
	e.t.Helper()
	if err := e.store.UpsertAgentVerifiedState(context.Background(), &domain.AgentVerifiedState{
		AgentID: "dev", VerifiedImage: image, LastManagedImage: managed, VerifiedProfile: own, VerifiedProfileSaved: true,
		VerifiedProfileRevision: 5, VerifiedProfileHash: domain.OwnProfileHash(own), VerifiedSource: "replacement",
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *recEnv) recover() *RecoveryResult {
	e.t.Helper()
	agent, err := e.store.GetAgent(context.Background(), "dev")
	if err != nil {
		e.t.Fatal(err)
	}
	res, err := e.svc.Recover(context.Background(), agent, "agent-monitor")
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e *recEnv) verified() *domain.AgentVerifiedState {
	e.t.Helper()
	vs, err := e.store.GetAgentVerifiedState(context.Background(), "dev")
	if err != nil {
		e.t.Fatal(err)
	}
	return vs
}

func (e *recEnv) expect(res *RecoveryResult, action, reason string) {
	e.t.Helper()
	if res.Action != action || res.Reason != reason {
		e.t.Fatalf("recovery = %+v, want %s %s", res, action, reason)
	}
}

func recoveryTest(t *testing.T, vmImage string, fn func(t *testing.T, e *recEnv)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { fn(t, newRecoveryEnv(t, vmImage)) })
}

var (
	brokenOwn = &domain.ProfileSpec{Account: "broken"}
	goodOwn   = &domain.ProfileSpec{Account: "good", Model: "m1"}
)

// Only Nexus giving up together with Adjutant's start_failed qualifies.
func TestRecover_Gate(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		change func(e *recEnv)
		reason string
	}{
		"nexus still restarts": {func(e *recEnv) { e.vms.vm.Health.GaveUp = false }, RecoveryReasonNotGaveUp},
		"old nexus":            {func(e *recEnv) { e.vms.vm.Health = nil }, RecoveryReasonNotGaveUp},
		"healthy":              {func(e *recEnv) { e.vms.unhealthy, e.vms.ready = "", true }, RecoveryReasonIneligible},
		"no reason":            {func(e *recEnv) { e.vms.unhealthy = "" }, RecoveryReasonIneligible},
		"cannot answer":        {func(e *recEnv) { e.vms.fail["status"] = errState }, RecoveryReasonIneligible},
	}
	for _, reason := range []string{"sign_in", "provider_limit", "prompt_failed", "starting"} {
		cases[reason] = struct {
			change func(e *recEnv)
			reason string
		}{func(e *recEnv) { e.vms.unhealthy = reason }, RecoveryReasonIneligible}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
				e.baseline(acpImage, openaiImage, brokenOwn)
				tc.change(e)
				e.expect(e.recover(), RecoverySkipped, tc.reason)
				if open, _ := e.store.ListOpenReplacements(context.Background()); len(open) != 0 {
					t.Errorf("queued %d replacements", len(open))
				}
			})
		})
	}
}

func TestRecover_Skips(t *testing.T) {
	t.Parallel()
	t.Run("no verified state", func(t *testing.T) {
		recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
			e.expect(e.recover(), RecoverySkipped, RecoveryReasonNoVerified)
		})
	})
	t.Run("disabled", func(t *testing.T) {
		recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
			e.baseline(acpImage, openaiImage, brokenOwn)
			agent, _ := e.store.GetAgent(context.Background(), "dev")
			agent.Switch.Enabled = false
			res, err := e.svc.Recover(context.Background(), agent, "agent-monitor")
			if err != nil {
				t.Fatal(err)
			}
			e.expect(res, RecoverySkipped, RecoveryReasonDisabled)
		})
	})
	t.Run("locked", func(t *testing.T) {
		recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
			e.baseline(acpImage, openaiImage, brokenOwn)
			if _, err := e.store.AcquireReplacementLock(context.Background(), "dev", "rollout-adjutant", "", time.Hour); err != nil {
				t.Fatal(err)
			}
			res := e.recover()
			e.expect(res, RecoverySkipped, RecoveryReasonLocked)
			if res.LockHolder != "rollout-adjutant" {
				t.Errorf("holder = %q", res.LockHolder)
			}
		})
	})
	t.Run("in progress", func(t *testing.T) {
		recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
			e.baseline(acpImage, openaiImage, brokenOwn)
			r := e.request(domain.ReplacementSourceManual)
			res := e.recover()
			e.expect(res, RecoverySkipped, RecoveryReasonInProgress)
			if res.Replacement == nil || res.Replacement.ID != r.ID {
				t.Errorf("replacement = %+v", res.Replacement)
			}
		})
	})
	t.Run("image missing", func(t *testing.T) {
		recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
			e.baseline("localhost/gone:v1", openaiImage, brokenOwn)
			e.expect(e.recover(), RecoverySkipped, RecoveryReasonImageMissing)
			if !strings.Contains(e.logs.String(), "ALERT recovery") {
				t.Error("no alert")
			}
		})
	})
	t.Run("already on verified state", func(t *testing.T) {
		recoveryTest(t, acpImage, func(t *testing.T, e *recEnv) {
			e.baseline(acpImage, acpImage, brokenOwn)
			e.expect(e.recover(), RecoveryNoop, RecoveryReasonAlreadyOK)
		})
	})
}

// An image swapped from outside is never replaced by an older baseline.
func TestRecover_UnmanagedImage(t *testing.T) {
	t.Parallel()
	t.Run("image only", func(t *testing.T) {
		recoveryTest(t, externalImage, func(t *testing.T, e *recEnv) {
			e.baseline(acpImage, openaiImage, brokenOwn)
			e.expect(e.recover(), RecoverySkipped, RecoveryReasonUnmanagedImage)
			if !strings.Contains(e.logs.String(), "action=agent.recovery.unmanaged_image") {
				t.Error("no audit warning")
			}
		})
	})
	t.Run("profile still restored", func(t *testing.T) {
		recoveryTest(t, externalImage, func(t *testing.T, e *recEnv) {
			e.baseline(acpImage, openaiImage, goodOwn)
			res := e.recover()
			e.expect(res, RecoveryQueued, "")
			if res.RevertImage || !res.RevertProfile || res.TargetImage != "" {
				t.Fatalf("recovery = %+v", res)
			}
			e.finished(domain.ReplacementApplied, "")
			e.calls("stop", "profile", "start")
			if e.vms.vm.Image != externalImage || e.p.own.Account != "good" {
				t.Errorf("image %s, own %+v", e.vms.vm.Image, e.p.own)
			}
		})
	})
}

func TestRecover_Reverts(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		vmImage      string
		verifiedOwn  *domain.ProfileSpec
		calls        []string
		image, prof  bool
		wantOwnAcct  string // "" = no own profile
		wantRevision int64
	}{
		"image":                  {openaiImage, brokenOwn, []string{"stop", "image " + acpImage, "start"}, true, false, "broken", 5},
		"profile":                {acpImage, goodOwn, []string{"stop", "profile", "start"}, false, true, "good", 6},
		"profile to none":        {acpImage, nil, []string{"stop", "profile", "start"}, false, true, "", 6},
		"image and profile":      {openaiImage, goodOwn, []string{"stop", "profile", "image " + acpImage, "start"}, true, true, "good", 6},
		"image, profile to none": {openaiImage, nil, []string{"stop", "profile", "image " + acpImage, "start"}, true, true, "", 6},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			recoveryTest(t, tc.vmImage, func(t *testing.T, e *recEnv) {
				e.baseline(acpImage, tc.vmImage, tc.verifiedOwn)
				res := e.recover()
				e.expect(res, RecoveryQueued, "")
				if res.RevertImage != tc.image || res.RevertProfile != tc.prof || res.Replacement.Source != domain.ReplacementSourceRecovery {
					t.Fatalf("recovery = %+v", res)
				}
				if vs := e.verified(); vs.LastRecoveryKey == "" || vs.LastRecoveryReplacementID != res.Replacement.ID {
					t.Errorf("attempt not recorded: %+v", vs)
				}
				e.finished(domain.ReplacementApplied, "")
				e.calls(tc.calls...)
				if e.vms.vm.Image != acpImage || (e.p.own == nil) != (tc.wantOwnAcct == "") || (e.p.own != nil && e.p.own.Account != tc.wantOwnAcct) {
					t.Errorf("image %s, own %+v", e.vms.vm.Image, e.p.own)
				}
				vs := e.verified()
				if vs.VerifiedSource != domain.VerifiedSourceRecovery || vs.VerifiedImage != acpImage || vs.LastManagedImage != acpImage ||
					vs.LastRecoveryKey != "" || vs.VerifiedActor != "agent-monitor" || vs.VerifiedProfileRevision != tc.wantRevision ||
					vs.VerifiedProfileHash != domain.OwnProfileHash(e.p.own) {
					t.Errorf("verified state = %+v", vs)
				}
				for _, want := range []string{"ALERT recovery: automatic agent recovery triggered", "action=agent.recovery.triggered",
					"action=agent.recovery.applied", "unhealthy_reason=start_failed", "nexus_restarts=5"} {
					if !strings.Contains(e.logs.String(), want) {
						t.Errorf("log lacks %q", want)
					}
				}
				// Back on the verified state: nothing more to do.
				e.vms.vm.Health.GaveUp = true
				e.vms.unhealthy = ReasonStartFailed
				e.expect(e.recover(), RecoveryNoop, RecoveryReasonAlreadyOK)
			})
		})
	}
}

// A recovery that does not help is never rolled back to the broken state.
func TestRecover_FailureDoesNotRollBack(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		e.baseline(acpImage, openaiImage, goodOwn)
		e.vms.brokenBoot[acpImage] = true
		e.recover()
		e.finished(domain.ReplacementFailed, "Recovery failed")
		e.calls("stop", "profile", "image "+acpImage, "start")
		if e.vms.vm.Image != acpImage || e.p.own.Account != "good" || e.p.restores != 1 {
			t.Errorf("image %s, own %+v, restores %d", e.vms.vm.Image, e.p.own, e.p.restores)
		}
		for _, want := range []string{"ALERT recovery: automatic agent recovery failed", "action=agent.recovery.failed"} {
			if !strings.Contains(e.logs.String(), want) {
				t.Errorf("log lacks %q", want)
			}
		}
		if strings.Contains(e.logs.String(), "agent.replacement.rolling_back") {
			t.Error("the recovery was rolled back")
		}
		if vs := e.verified(); vs.LastRecoveryKey == "" || vs.VerifiedSource != "replacement" {
			t.Errorf("verified state = %+v", vs)
		}
	})
}

// Each change is recovered from at most once, until a new state is verified.
func TestRecover_AtMostOncePerChange(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		ctx := context.Background()
		e.baseline(acpImage, openaiImage, brokenOwn)
		first := e.recover()
		e.expect(first, RecoveryQueued, "")
		// It ended without changing anything, e.g. the image update failed.
		r := e.latest()
		r.State, r.Error = domain.ReplacementFailed, "Recovery failed"
		if err := e.store.UpdateAgentReplacement(ctx, r); err != nil {
			t.Fatal(err)
		}
		res := e.recover()
		e.expect(res, RecoverySkipped, RecoveryReasonAttempted)
		if res.LastRecoveryReplacementID != first.Replacement.ID {
			t.Errorf("last recovery = %q", res.LastRecoveryReplacementID)
		}
		// Another change is a new chance.
		e.p.own = &domain.ProfileSpec{Account: "other"}
		e.expect(e.recover(), RecoveryQueued, "")
		r = e.latest()
		r.State = domain.ReplacementFailed
		if err := e.store.UpdateAgentReplacement(ctx, r); err != nil {
			t.Fatal(err)
		}
		e.p.own = brokenOwn
		e.expect(e.recover(), RecoveryQueued, "") // the key holds the last change only
		r = e.latest()
		r.State = domain.ReplacementFailed
		if err := e.store.UpdateAgentReplacement(ctx, r); err != nil {
			t.Fatal(err)
		}
		e.expect(e.recover(), RecoverySkipped, RecoveryReasonAttempted)
		// So is a newly verified state.
		e.baseline(acpImage, openaiImage, brokenOwn)
		e.expect(e.recover(), RecoveryQueued, "")
	})
}

// A recovery does not wait behind someone else's lock.
func TestRecover_LockedWhenStarting(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		e.baseline(acpImage, openaiImage, brokenOwn)
		e.recover()
		if _, err := e.store.AcquireReplacementLock(context.Background(), "dev", "rollout-adjutant", "", time.Hour); err != nil {
			t.Fatal(err)
		}
		e.svc.RunPending(context.Background())
		if r := e.latest(); r.State != domain.ReplacementFailed || !strings.Contains(r.Error, "lock is held") {
			t.Fatalf("replacement = %s %q", r.State, r.Error)
		}
		e.calls()
	})
}

// An agent that started meanwhile is left alone.
func TestRecover_HealthyMeanwhile(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		e.baseline(acpImage, openaiImage, brokenOwn)
		e.recover()
		e.vms.unhealthy, e.vms.ready = "", true
		e.finished(domain.ReplacementApplied, "became healthy")
		e.calls()
		if e.vms.vm.Image != openaiImage {
			t.Errorf("image = %s", e.vms.vm.Image)
		}
	})
}

// A VM that Nexus stopped after giving up is recovered too.
func TestRecover_StoppedVM(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		e.baseline(acpImage, openaiImage, brokenOwn)
		e.recover()
		e.vms.vm.State, e.vms.vm.ExitReason = "stopped", "crashed"
		e.finished(domain.ReplacementApplied, "")
		e.calls("stop", "image "+acpImage, "start")
	})
}

// Hive stops at every step of a recovery and continues where it was, without
// restoring the profile twice.
func TestRecover_ResumesAfterRestart(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"stop", "profile", "image " + acpImage, "start"} {
		t.Run(strings.Fields(op)[0], func(t *testing.T) {
			recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
				e.baseline(acpImage, openaiImage, goodOwn)
				e.recover()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				e.vms.hook = func(got string) {
					if got == op {
						cancel()
					}
				}
				restore := e.svc.RestoreProfile
				e.svc.RestoreProfile = func(ctx context.Context, a *domain.Agent, spec *domain.ProfileSpec) error {
					err := restore(ctx, a, spec)
					if op == "profile" {
						cancel() // after it took effect
					}
					return err
				}
				e.svc.RunPending(ctx)
				e.vms.hook = nil
				if r := e.latest(); r.State.Terminal() {
					t.Fatalf("finished before the restart: %s %q", r.State, r.Error)
				}
				e.svc = New(e.svc.Config) // a new Hive process
				e.finished(domain.ReplacementApplied, "")
				if e.vms.vm.Image != acpImage || e.p.own.Account != "good" || e.p.restores != 1 || e.prof.ProfileRevision != 6 {
					t.Errorf("image %s, own %+v, restores %d, revision %d", e.vms.vm.Image, e.p.own, e.p.restores, e.prof.ProfileRevision)
				}
				if vs := e.verified(); vs.VerifiedSource != domain.VerifiedSourceRecovery {
					t.Errorf("verified state = %+v", vs)
				}
			})
		})
	}
}

// A verified replacement records the image and own profile, without any
// environment value; Hive also tracks the image it places on the VM.
func TestReplace_RecordsVerifiedState(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		own := &domain.ProfileSpec{Account: "openai", Model: "m1"}
		e.svc.OwnProfile = func(context.Context, string) (*domain.ProfileSpec, error) { return own, nil }
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementApplied, "")
		vs, err := e.store.GetAgentVerifiedState(context.Background(), "dev")
		if err != nil {
			t.Fatal(err)
		}
		if vs.VerifiedImage != openaiImage || vs.LastManagedImage != openaiImage || vs.VerifiedSource != domain.VerifiedSourceReplacement ||
			vs.VerifiedActor != "kim" || vs.VerifiedProfileRevision != 5 || vs.VerifiedProfile.Account != "openai" ||
			vs.VerifiedProfileHash != domain.OwnProfileHash(own) || !vs.VerifiedProfileSaved {
			t.Errorf("verified state = %+v", vs)
		}
		dump := fmt.Sprintf("%+v %+v", vs, *vs.VerifiedProfile)
		for _, secret := range []string{oldSecret, newSecret, "unrelated-secret", "added-value"} {
			if strings.Contains(dump, secret) {
				t.Errorf("%q stored in the verified state", secret)
			}
		}
	})
}

// A rolled back replacement keeps the verified state, and the image Hive put
// back is the managed one again.
func TestReplace_RollbackTracksManagedImage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		if err := e.store.UpsertAgentVerifiedState(context.Background(), &domain.AgentVerifiedState{
			AgentID: "dev", VerifiedImage: acpImage, LastManagedImage: acpImage, VerifiedProfileSaved: true,
		}); err != nil {
			t.Fatal(err)
		}
		var managed []string
		e.vms.hook = func(op string) {
			if op == "start" {
				vs, _ := e.store.GetAgentVerifiedState(context.Background(), "dev")
				managed = append(managed, vs.LastManagedImage)
			}
		}
		e.vms.brokenBoot[openaiImage] = true
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementFailed, "credential folder")
		vs, _ := e.store.GetAgentVerifiedState(context.Background(), "dev")
		if vs.VerifiedImage != acpImage || vs.LastManagedImage != acpImage || len(managed) != 2 || managed[0] != openaiImage || managed[1] != acpImage {
			t.Errorf("verified state = %+v, managed at each start %v", vs, managed)
		}
	})
}

// A verified switch-on records the image the agent runs.
func TestSwitch_RecordsVerifiedState(t *testing.T) {
	t.Parallel()
	switchTest(t, func(t *testing.T, e *env) {
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchOff, "")
		e.switchTo(true, false)
		e.await(time.Hour, domain.SwitchOn, "")
		vs, err := e.store.GetAgentVerifiedState(context.Background(), "dev")
		if err != nil {
			t.Fatal(err)
		}
		if vs.VerifiedImage != openaiImage || vs.LastManagedImage != openaiImage || vs.VerifiedSource != domain.VerifiedSourceSwitchOn ||
			vs.VerifiedActor != "kim" || vs.VerifiedProfile != nil || vs.VerifiedProfileRevision != 5 {
			t.Errorf("verified state = %+v", vs)
		}
	})
}

// raceStore lets a test stage what a concurrent Recover call would have seen.
type raceStore struct {
	Store
	hideOpen   bool // ListOpenReplacements misses the open recovery
	staleState bool // GetAgentVerifiedState is read before the attempt was recorded
	onRecord   func()
}

func (s *raceStore) ListOpenReplacements(ctx context.Context) ([]*domain.AgentReplacement, error) {
	if s.hideOpen {
		return nil, nil
	}
	return s.Store.ListOpenReplacements(ctx)
}

func (s *raceStore) GetAgentVerifiedState(ctx context.Context, agentID string) (*domain.AgentVerifiedState, error) {
	vs, err := s.Store.GetAgentVerifiedState(ctx, agentID)
	if err == nil && s.staleState {
		vs.LastRecoveryKey, vs.LastRecoveryReplacementID = "", ""
	}
	return vs, err
}

func (s *raceStore) RecordAgentRecoveryAttempt(ctx context.Context, agentID, key, replacementID string, at time.Time) error {
	if s.onRecord != nil {
		s.onRecord()
	}
	return s.Store.RecordAgentRecoveryAttempt(ctx, agentID, key, replacementID, at)
}

// The attempt is recorded before the worker is woken, so a recovery verified
// at once cannot have its cleared key overwritten.
func TestRecover_RecordsAttemptBeforeWaking(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		e.baseline(acpImage, openaiImage, brokenOwn)
		select {
		case <-e.svc.kick:
		default:
		}
		recorded := false
		e.svc.Store = &raceStore{Store: e.svc.Store, onRecord: func() {
			recorded = true
			if len(e.svc.kick) != 0 {
				t.Error("the worker was woken before the recovery attempt was recorded")
			}
		}}
		e.expect(e.recover(), RecoveryQueued, "")
		if !recorded {
			t.Fatal("the recovery attempt was not recorded")
		}
		if len(e.svc.kick) != 1 {
			t.Error("the worker was not woken")
		}
	})
}

// Two Recover calls racing past the open-replacement and attempt checks queue
// one recovery; the loser reports it as in progress and raises no alert.
func TestRecover_ConcurrentCallsQueueOnce(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		e.baseline(acpImage, openaiImage, brokenOwn)
		first := e.recover()
		e.expect(first, RecoveryQueued, "")
		e.svc.Store = &raceStore{Store: e.svc.Store, hideOpen: true, staleState: true}
		res := e.recover()
		e.expect(res, RecoverySkipped, RecoveryReasonInProgress)
		if res.Replacement == nil || res.Replacement.ID != first.Replacement.ID {
			t.Errorf("replacement = %+v, want %s", res.Replacement, first.Replacement.ID)
		}
		if open, _ := e.store.ListOpenReplacements(context.Background()); len(open) != 1 {
			t.Errorf("open replacements = %d, want 1", len(open))
		}
		if n := strings.Count(e.logs.String(), "agent.recovery.triggered"); n != 1 {
			t.Errorf("agent.recovery.triggered logged %d times, want 1", n)
		}
		if n := strings.Count(e.logs.String(), "agent.replacement.request"); n != 1 {
			t.Errorf("agent.replacement.request logged %d times, want 1", n)
		}
		if vs := e.verified(); vs.LastRecoveryReplacementID != first.Replacement.ID {
			t.Errorf("last recovery = %q, want %s", vs.LastRecoveryReplacementID, first.Replacement.ID)
		}
	})
}

// A recovery that reverts the image sends the wake spec's allow_root with
// the verified image.
func TestRecover_SendsAllowRoot(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		putAllowRootSpec(t, e.store)
		e.baseline(acpImage, openaiImage, brokenOwn)
		e.expect(e.recover(), RecoveryQueued, "")
		e.finished(domain.ReplacementApplied, "")
		if want := []imageCall{{acpImage, allowRootOpts}}; !slices.Equal(e.vms.imageOpts, want) {
			t.Errorf("image calls = %+v, want %+v", e.vms.imageOpts, want)
		}
	})
}

// The auto switch setting is not part of what a VM runs on: recovery neither
// reverts it nor takes a change of it for a changed profile.
func TestRecover_KeepsAutoSwitch(t *testing.T) {
	t.Parallel()
	as := &domain.AutoSwitch{Enabled: true, Accounts: []domain.AutoSwitchAccount{{Account: "good"}}}
	old := &domain.AutoSwitch{Accounts: []domain.AutoSwitchAccount{{Account: "other"}}}
	own := func(account string, a *domain.AutoSwitch) *domain.ProfileSpec {
		return &domain.ProfileSpec{Account: account, Routing: domain.RoutingPolicy{AutoSwitch: a}}
	}
	for name, tc := range map[string]struct {
		verified, current *domain.ProfileSpec
		reverts           bool
	}{
		"only auto switch added, inherited":   {nil, own("", as), false},
		"only auto switch added, own profile": {own("good", nil), own("good", as), false},
		"only auto switch changed":            {own("good", old), own("good", as), false},
		"broken account too, inherited":       {nil, own("broken", as), true},
		"broken account too, own profile":     {own("good", nil), own("broken", as), true},
		"broken account too, older setting":   {own("good", old), own("broken", as), true},
	} {
		t.Run(name, func(t *testing.T) {
			// The image is unchanged: nothing to do unless the profile is reverted.
			recoveryTest(t, acpImage, func(t *testing.T, e *recEnv) {
				e.p.own = tc.current
				e.baseline(acpImage, acpImage, tc.verified)
				res := e.recover()
				if !tc.reverts {
					e.expect(res, RecoveryNoop, RecoveryReasonAlreadyOK)
					return
				}
				e.expect(res, RecoveryQueued, "")
				if !res.RevertProfile {
					t.Fatalf("recovery = %+v", res)
				}
				e.finished(domain.ReplacementApplied, "")
				account := ""
				if tc.verified != nil {
					account = tc.verified.Account
				}
				if e.p.own == nil || e.p.own.Account != account || !reflect.DeepEqual(e.p.own.Routing.AutoSwitch, as) {
					t.Errorf("own = %+v", e.p.own)
				}
				// Back on the verified state, which now has the setting.
				e.vms.vm.Health.GaveUp = true
				e.vms.unhealthy = ReasonStartFailed
				e.expect(e.recover(), RecoveryNoop, RecoveryReasonAlreadyOK)
			})
		})
		t.Run(name+", image reverted", func(t *testing.T) {
			recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
				e.p.own = tc.current
				e.baseline(acpImage, openaiImage, tc.verified)
				res := e.recover()
				e.expect(res, RecoveryQueued, "")
				if !res.RevertImage || res.RevertProfile != tc.reverts {
					t.Fatalf("recovery = %+v", res)
				}
				e.finished(domain.ReplacementApplied, "")
				if e.p.own == nil || !reflect.DeepEqual(e.p.own.Routing.AutoSwitch, as) {
					t.Errorf("own = %+v", e.p.own)
				}
			})
		})
	}
}

// Turning auto switch on does not make an attempted change a new one.
func TestRecover_AutoSwitchIsNoNewAttempt(t *testing.T) {
	recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
		e.p.own = nil
		e.baseline(acpImage, openaiImage, nil)
		e.expect(e.recover(), RecoveryQueued, "")
		// It ended without changing anything, e.g. the image update failed.
		r := e.latest()
		r.State, r.Error = domain.ReplacementFailed, "Recovery failed"
		if err := e.store.UpdateAgentReplacement(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		e.p.own = &domain.ProfileSpec{Routing: domain.RoutingPolicy{AutoSwitch: &domain.AutoSwitch{Enabled: true}}}
		e.expect(e.recover(), RecoverySkipped, RecoveryReasonAttempted)
	})
}
