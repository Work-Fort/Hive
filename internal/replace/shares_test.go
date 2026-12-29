// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// newShareEnv has an agent that runs account "old" from the folder auth/old
// and whose profile now needs "new". Its image does not change.
func newShareEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.svc.AuthShare = "auth"
	e.prof.Runtime = "adjutant-acp"
	e.withCredential(domain.AccountKindClaudeACP, "new")
	e.vms.needRef = "new"
	e.vms.vm.Shares = []string{"models", "auth/old", "authority/x"}
	e.vms.authRefs, e.vms.secretRefs = []string{"old"}, []string{}
	return e
}

// requestSwitch requests the replacement for a change of the agent's own
// profile, which used the login folder ref ("": none). A rollback restores it.
func (e *env) requestSwitch(ref string) {
	e.t.Helper()
	prev := *e.prof
	prev.AccountKind, prev.CredentialRef = domain.AccountKindClaudeACP, ref
	if ref == "" {
		prev.AccountKind = domain.AccountKindOpenAICompatible
	}
	e.svc.RestoreProfile = func(context.Context, *domain.Agent, *domain.ProfileSpec) error {
		prev.ProfileRevision = e.prof.ProfileRevision + 1
		e.prof = &prev
		return nil
	}
	if _, err := e.svc.RequestWithPrevProfile(context.Background(), e.agent, "kim", domain.ReplacementSourceProfile, &domain.ProfileSpec{Account: "prev"}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) shares(want ...string) {
	e.t.Helper()
	got := slices.Sorted(slices.Values(e.vms.vm.Shares))
	if slices.Sort(want); !slices.Equal(got, want) {
		e.t.Errorf("shares = %v, want %v", got, want)
	}
	if slices.Contains(got, "auth") && !slices.Contains(want, "auth") {
		e.t.Error("the agent has the bare parent share")
	}
}

func (e *env) wakeSpec(shares ...string) {
	e.t.Helper()
	w := &domain.AgentWakeSpec{AgentID: "dev", Cores: 1, MemoryGiB: 1, Tags: []string{"agent"}, Shares: shares}
	// The VM has the spec's size already: these tests are about its shares.
	e.vms.vm.Cores, e.vms.vm.MemoryGiB, e.vms.vm.MemoryMiB = 1, 1, 1024
	if err := e.store.PutAgentWakeSpec(context.Background(), w); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) wakeShares(want ...string) {
	e.t.Helper()
	w, err := e.store.GetAgentWakeSpec(context.Background(), "dev")
	if err != nil || !slices.Equal(w.Shares, want) {
		e.t.Errorf("wake spec shares = %v, %v, want %v", w.Shares, err, want)
	}
}

func shareTest(t *testing.T, run func(t *testing.T, e *env)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) { run(t, newShareEnv(t)) })
}

func TestShares_SwitchAccount(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.wakeSpec("auth/old", "models")
		e.request(domain.ReplacementSourceProfile)
		r := e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "shares", "start")
		e.shares("models", "authority/x", "auth/new")
		if !slices.Equal(e.vms.patches, []string{"+[auth/new] -[auth/old]"}) {
			t.Errorf("patches = %v", e.vms.patches)
		}
		if r.TargetShare != "auth/new" || !slices.Equal(r.PrevShares, []string{"auth/old"}) {
			t.Errorf("replacement = %q %v", r.TargetShare, r.PrevShares)
		}
		e.wakeShares("models", "auth/new")

		// The folder is the only one now: another restart leaves the shares alone.
		e.vms.calls = nil
		e.request(domain.ReplacementSourceManual)
		if r := e.finished(domain.ReplacementApplied, ""); r.TargetShare != "auth/new" {
			t.Errorf("target share = %q", r.TargetShare)
		}
		e.calls("drain", "stop", "start")
	})
}

// An agent without any login folder, and without a wake spec, gets its first.
func TestShares_FirstFolder(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.vms.vm.Shares, e.vms.authRefs = nil, []string{}
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.shares("auth/new")
	})
}

func TestShares_LegacyShares(t *testing.T) {
	t.Run("kept", func(t *testing.T) {
		shareTest(t, func(t *testing.T, e *env) {
			e.vms.vm.Shares, e.vms.authRefs = []string{"old", "auth-old"}, []string{"old"}
			e.wakeSpec("old")
			e.request(domain.ReplacementSourceManual)
			e.finished(domain.ReplacementApplied, "")
			e.shares("old", "auth-old", "auth/new")
			e.wakeShares("old", "auth/new")
		})
	})
	// The new account is mounted already through a fixed share: Nexus would
	// refuse a second one at the same path. Only the other account goes.
	t.Run("mounts the new account", func(t *testing.T) {
		shareTest(t, func(t *testing.T, e *env) {
			e.vms.vm.Shares, e.vms.authRefs = []string{"new", "auth/old"}, []string{"new", "old"}
			e.request(domain.ReplacementSourceManual)
			e.finished(domain.ReplacementApplied, "")
			e.calls("drain", "stop", "shares", "start")
			e.shares("new")
		})
	})
}

// Whatever fails after the stop, the old folder comes back with the profile, image and
// environment, and the wake spec keeps it.
func TestShares_RollBack(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(e *env)
		want  string
	}{
		"failed start":     {func(e *env) { e.vms.fail["start"], e.vms.failTimes["start"] = errState, 3 }, "could not be started"},
		"unhealthy":        {func(e *env) { e.vms.brokenBoot[openaiImage] = true }, "credential folder is not mounted"},
		"shares refused":   {func(e *env) { e.vms.fail["shares"], e.vms.failTimes["shares"] = errState, 3 }, "HTTP 409"},
		"image refused":    {func(e *env) { e.vms.fail["image "+openaiImage] = errState }, "could not be updated"},
		"restore is tried": {func(e *env) { e.vms.brokenBoot[openaiImage] = true; failSecondPatch(e) }, "credential folder is not mounted"},
	} {
		t.Run(name, func(t *testing.T) {
			shareTest(t, func(t *testing.T, e *env) {
				e.prof.Runtime = "adjutant-openai"
				e.wakeSpec("auth/old")
				tc.setup(e)
				e.requestSwitch("old")
				e.finished(domain.ReplacementFailed, tc.want)
				e.shares("models", "auth/old", "authority/x")
				e.config(acpImage, oldSecret, false)
				e.wakeShares("auth/old")
			})
		})
	}
}

// failSecondPatch refuses the first attempt to put the old folder back.
func failSecondPatch(e *env) {
	n := 0
	e.vms.hook = func(op string) {
		if op != "shares" {
			return
		}
		if n++; n == 2 {
			e.set(func(f *fakeVMs) { f.fail["shares"], f.failTimes["shares"] = errState, 1 })
		}
	}
}

// With only the shares changed, an agent that does not start is still stopped
// and gets its old folder back.
func TestShares_RollBackSharesOnly(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.vms.needRef = "other"
		e.requestSwitch("old")
		e.svc.RunPending(context.Background())
		if r := e.latest(); r.State != domain.ReplacementFailed {
			t.Fatalf("replacement = %+v", r)
		}
		e.calls("drain", "stop", "shares", "start", "stop", "shares", "image "+acpImage, "start")
		e.shares("models", "auth/old", "authority/x")
	})
}

// A 409 that passes is only a retry.
func TestShares_ConflictOnce(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.vms.fail["shares"], e.vms.failTimes["shares"] = errState, 1
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "shares", "shares", "start")
		e.shares("models", "authority/x", "auth/new")
	})
}

// If the old folder cannot come back, the image and environment still do, but
// the agent is not started with another account's login. The error names the
// folder.
func TestShares_RollBackFails(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.prof.Runtime = "adjutant-openai"
		e.vms.brokenBoot[openaiImage] = true
		n := 0
		e.vms.hook = func(op string) {
			if op == "shares" {
				if n++; n == 2 {
					e.set(func(f *fakeVMs) { f.fail["shares"] = errState })
				}
			}
		}
		e.requestSwitch("old")
		e.leftStopped("login folders [auth/old]")
		e.config(acpImage, oldSecret, false)
		if n := countCalls(e, "start"); n != 1 {
			t.Errorf("started %d times, want only before the rollback", n)
		}
	})
}

// Before the drain: the agent is not touched.
func TestShares_Refused(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(e *env)
		want  string
	}{
		"old nexus": {func(e *env) { e.vms.oldNexus = true }, "v0.57.0 or later"},
		"no permission": {func(e *env) {
			e.vms.fail["probe"] = &nexus.APIError{Op: "patch shares", Status: http.StatusForbidden, Detail: "needs vm:launch"}
		}, "needs vm:launch"},
		"setting empty": {func(e *env) { e.svc.AuthShare = "" }, "an operator must mount it"},
		"secret":        {func(e *env) { e.withCredential(domain.AccountKindAnthropicAPI, "new") }, "/run/secrets/new"},
		"unknown kind":  {func(e *env) { e.withCredential("github-copilot", "new") }, "an operator must mount it"},
		"unsafe name":   {func(e *env) { e.withCredential(domain.AccountKindClaudeACP, "a..b") }, "an operator must mount it"},
	} {
		t.Run(name, func(t *testing.T) {
			shareTest(t, func(t *testing.T, e *env) {
				tc.setup(e)
				e.agent.Switch.Enabled = true
				err := e.svc.PreflightCredential(context.Background(), e.agent, e.prof)
				if !errors.Is(err, domain.ErrCredentialNotMounted) || !strings.Contains(err.Error(), tc.want) {
					t.Errorf("preflight err = %v", err)
				}
				e.request(domain.ReplacementSourceManual)
				e.finished(domain.ReplacementFailed, tc.want)
				e.calls()
				e.shares("models", "auth/old", "authority/x")
			})
		})
	}
}

// The check before saving passes and changes nothing; the warning of a staged
// change says what happens.
func TestShares_Preflight(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		e.agent.Switch.Enabled = true
		if err := e.svc.PreflightCredential(ctx, e.agent, e.prof); err != nil {
			t.Errorf("err = %v", err)
		}
		if w := e.svc.StagingWarning(ctx, e.agent, e.prof); !strings.Contains(w, "restarts the agent") {
			t.Errorf("warning = %q", w)
		}
		e.calls()
		e.shares("models", "auth/old", "authority/x")
		e.vms.authRefs = []string{"new"}
		if w := e.svc.StagingWarning(ctx, e.agent, e.prof); w != "" {
			t.Errorf("warning when mounted = %q", w)
		}
	})
}

// Hive restarted right after the shares changed: the old ones are known from
// the store, and the change is not sent twice.
func TestShares_ResumedAfterRestart(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		ctx, cancel := context.WithCancel(context.Background())
		e.vms.hook = func(op string) {
			if op == "start" {
				cancel()
			}
		}
		e.vms.fail["start"], e.vms.failTimes["start"] = context.Canceled, 1
		e.requestSwitch("old")
		e.svc.RunPending(ctx)
		r := e.latest()
		if r.State != domain.ReplacementStarting || r.TargetShare != "auth/new" || !slices.Equal(r.PrevShares, []string{"auth/old"}) {
			t.Fatalf("interrupted replacement = %+v", r)
		}
		r.State = domain.ReplacementUpdating
		if err := e.store.UpdateAgentReplacement(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		// The setting no longer matters for a replacement in progress.
		e.svc.AuthShare = ""
		e.vms.needRef = "other"
		e.svc.RunPending(context.Background())
		if r := e.latest(); r.State != domain.ReplacementFailed {
			t.Fatalf("replacement = %+v", r)
		}
		if want := []string{"+[auth/new] -[auth/old]", "+[auth/old] -[auth/new]"}; !slices.Equal(e.vms.patches, want) {
			t.Errorf("patches = %v", e.vms.patches)
		}
	})
}

// A recreated VM gets the folder from the wake spec, but never the parent.
func TestWake_AccountShare(t *testing.T) {
	e := newWakeEnv(t)
	e.svc.AuthShare = "auth"
	delete(e.node.vms, "vm1")
	e.verified(openaiImage)
	e.spec(func(w *domain.AgentWakeSpec) { w.Shares = []string{"auth"} })
	_, err := e.wake()
	if we := e.refused(err, WakeNotWakeable); !strings.Contains(we.Error(), "logins of all accounts") {
		t.Errorf("err = %v", we)
	}
	e.calls()
	e.spec(func(w *domain.AgentWakeSpec) { w.Shares = []string{"auth/new", "models"} })
	if _, err := e.wake(); err != nil {
		t.Fatal(err)
	}
	if got := e.node.created[0].Shares; !slices.Equal(got, []string{"auth/new", "models"}) {
		t.Errorf("shares = %v", got)
	}
}

// With login folders Hive can attach, PreflightCredentials gives what
// PreflightCredential gives for each profile. The drain status (an exec in the
// VM) is read only when a share check fails or a profile cannot be attached,
// and a share the VM has attached is never checked (the check asks to detach
// it).
func TestPreflightCredentials_ShareFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, tc := range map[string]struct {
		setup  func(e *env)
		status bool // the drain status is read
		probes int  // share checks
	}{
		"attachable": {func(e *env) {}, false, 2},
		"no permission": {func(e *env) {
			e.vms.fail["probe"] = &nexus.APIError{Op: "patch shares", Status: http.StatusForbidden, Detail: "needs vm:launch"}
		}, true, 2},
		"old nexus":      {func(e *env) { e.vms.oldNexus = true }, true, 2},
		"shares unknown": {func(e *env) { e.vms.vm.Shares = nil }, true, 0},
		"attached":       {func(e *env) { e.vms.vm.Shares = append(e.vms.vm.Shares, "auth/new", "auth/other") }, true, 0},
		"mounted":        {func(e *env) { e.vms.authRefs = []string{"old", "new"} }, false, 2},
		"setting empty":  {func(e *env) { e.svc.AuthShare = "" }, true, 0},
		"secret":         {func(e *env) { e.withCredential(domain.AccountKindAnthropicAPI, "new") }, true, 0},
		"vm stopped":     {func(e *env) { e.vms.vm.State = "stopped" }, false, 0},
		"status fails":   {func(e *env) { e.vms.fail["status"] = errors.New("exited with code 1"); e.vms.oldNexus = true }, true, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newShareEnv(t)
				e.agent.Switch.Enabled = true
				tc.setup(e)
				other := *e.prof
				other.CredentialRef = "other"
				profs := []*domain.ResolvedProfile{e.prof, nil, &other}
				var want []error
				for _, p := range profs {
					want = append(want, e.svc.PreflightCredential(ctx, e.agent, p))
				}
				var status, probes, gets int
				var mu sync.Mutex // the share checks run at the same time
				e.vms.hook = func(op string) {
					mu.Lock()
					defer mu.Unlock()
					switch op {
					case "status":
						status++
					case "probe":
						probes++
					case "get":
						gets++
					}
				}
				shares := slices.Clone(e.vms.vm.Shares)
				got := e.svc.PreflightCredentials(ctx, e.agent, profs)
				for i := range profs {
					if (got[i] == nil) != (want[i] == nil) || (got[i] != nil && got[i].Error() != want[i].Error()) {
						t.Errorf("%d: got %v, want %v", i, got[i], want[i])
					}
				}
				if (status > 0) != tc.status || status > 1 || gets != 1 {
					t.Errorf("drain status reads = %d (want read %t), VM reads = %d", status, tc.status, gets)
				}
				if probes != tc.probes && !(tc.status && tc.probes == 0 && probes <= 2) {
					t.Errorf("share checks = %d, want %d", probes, tc.probes)
				}
				if !slices.Equal(e.vms.vm.Shares, shares) {
					t.Errorf("shares changed: %v", e.vms.vm.Shares)
				}
				e.calls()
			})
		})
	}
}
