// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Work-Fort/Hive/internal/domain"
)

func countCalls(e *env, op string) int {
	n := 0
	for _, c := range e.vms.calls {
		if c == op {
			n++
		}
	}
	return n
}

// leftStopped runs the worker and checks that the replacement failed and left
// the VM stopped.
func (e *env) leftStopped(errPart string) {
	e.t.Helper()
	e.svc.RunPending(context.Background())
	if r := e.latest(); r.State != domain.ReplacementFailed || !strings.Contains(r.Error, errPart) {
		e.t.Fatalf("state %s error %q, want failed %q\ncalls %v", r.State, r.Error, errPart, e.vms.calls)
	}
	if e.vms.state() != "stopped" {
		e.t.Errorf("the VM is %s, want stopped", e.vms.state())
	}
}

// profile kinds that need no login folder.
var noFolder = map[string]func(e *env){
	"api key": func(e *env) {
		e.withCredential(domain.AccountKindAnthropicAPI, "key")
		e.vms.secretRefs = []string{"key"}
	},
	"no credential": func(e *env) { e.withCredential(domain.AccountKindOpenAICompatible, "") },
	"no profile": func(e *env) {
		e.prof, e.vms.bootRev = nil, 0
		e.svc.Compute = func(context.Context, *domain.Agent) (*domain.ResolvedProfile, error) { return nil, nil }
	},
}

// bothStates runs a test with the agent's VM running and asleep.
func bothStates(t *testing.T, run func(t *testing.T, e *env, asleep bool)) {
	t.Helper()
	for name, asleep := range map[string]bool{"running": false, "asleep": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newShareEnv(t)
				if asleep {
					e.vms.vm.State, e.vms.vm.ExitReason = "stopped", "stopped"
				}
				run(t, e, asleep)
			})
		})
	}
}

// ended checks the outcome of a replacement in either state.
func (e *env) ended(asleep bool, want domain.ReplacementState, errPart string) *domain.AgentReplacement {
	e.t.Helper()
	if asleep {
		if want == domain.ReplacementApplied {
			errPart = AsleepNote
		}
		return e.asleepRun(want, errPart)
	}
	return e.finished(want, errPart)
}

// A profile without a login folder leaves the VM with none, whatever it had.
func TestShares_EmptySet(t *testing.T) {
	for name, setup := range noFolder {
		t.Run(name, func(t *testing.T) {
			bothStates(t, func(t *testing.T, e *env, asleep bool) {
				e.vms.needRef = ""
				e.vms.vm.Shares = []string{"models", "auth/old", "auth/extra", "auth", "authority/x"}
				setup(e)
				e.wakeSpec("auth/old", "models")
				e.request(domain.ReplacementSourceManual)
				r := e.ended(asleep, domain.ReplacementApplied, "")
				e.shares("models", "authority/x")
				e.wakeShares("models")
				if r.TargetShare != "" || !slices.Equal(r.PrevShares, []string{"auth", "auth/extra", "auth/old"}) {
					t.Errorf("replacement = %q %v", r.TargetShare, r.PrevShares)
				}

				// With none left, nothing is changed again.
				e.vms.calls = nil
				e.request(domain.ReplacementSourceManual)
				e.ended(asleep, domain.ReplacementApplied, "")
				if n := countCalls(e, "shares"); n != 0 {
					t.Errorf("%d share changes", n)
				}
			})
		})
	}
}

// Extra folders and the parent go even when the agent has its own already.
func TestShares_StripsExtras(t *testing.T) {
	for name, have := range map[string][]string{
		"same target":  {"auth/new", "auth/old"},
		"bare parent":  {"auth", "auth/new"},
		"parent only":  {"auth"},
		"other target": {"auth/old", "auth/older"},
	} {
		t.Run(name, func(t *testing.T) {
			bothStates(t, func(t *testing.T, e *env, asleep bool) {
				e.vms.vm.Shares = append([]string{"models", "authority/x"}, have...)
				e.vms.authRefs = []string{"new", "old"}
				if name == "other target" {
					e.vms.authRefs = []string{"old", "older"}
				}
				e.request(domain.ReplacementSourceProfile)
				e.ended(asleep, domain.ReplacementApplied, "")
				e.shares("models", "authority/x", "auth/new")
				if countCalls(e, "shares") != 1 {
					t.Errorf("calls = %v", e.vms.calls)
				}
			})
		})
	}
}

// An agent that already reports the wanted revision is still restarted when
// it has another account's folder.
func TestShares_UpToDateWithExtra(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.vms.rev = 5
		e.vms.vm.Shares, e.vms.authRefs = []string{"auth/new", "auth/old"}, []string{"new", "old"}
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "shares", "start")
		e.shares("auth/new")

		e.vms.calls = nil
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementApplied, "")
		e.calls()
	})
}

// When it is unknown what the agent needs or has, nothing is touched.
func TestShares_FailClosedBeforeAnyChange(t *testing.T) {
	broken := errors.New("inventory is unreadable")
	for name, tc := range map[string]struct {
		setup func(e *env)
		want  string
	}{
		"profile does not resolve": {func(e *env) {
			e.prof = nil // what Resolve makes of a broken profile
			e.svc.Compute = func(context.Context, *domain.Agent) (*domain.ResolvedProfile, error) {
				return nil, fmt.Errorf("%w: no such preset", domain.ErrInvalidProfile)
			}
		}, "no such preset"},
		"source fails": {func(e *env) {
			e.withCredential("custom", "old")
			e.svc.CredentialSource = func(context.Context, string, string) (string, error) { return "", broken }
		}, broken.Error()},
		"source unknown": {func(e *env) {
			e.withCredential("custom", "old")
			e.vms.secretRefs = []string{"old"} // in both places
		}, "unknown whether credential_ref"},
		"nested folder":  {func(e *env) { e.vms.vm.Shares = append(e.vms.vm.Shares, "auth/a/b") }, `"auth/a/b"`},
		"trailing slash": {func(e *env) { e.vms.vm.Shares = append(e.vms.vm.Shares, "auth/") }, `"auth/"`},
		"dot dot":        {func(e *env) { e.vms.vm.Shares = append(e.vms.vm.Shares, "auth/../models") }, `"auth/../models"`},
		"cannot detach": {func(e *env) {
			e.withCredential(domain.AccountKindOpenAICompatible, "")
			e.vms.oldNexus = true
		}, "cannot remove them"},
	} {
		t.Run(name, func(t *testing.T) {
			bothStates(t, func(t *testing.T, e *env, asleep bool) {
				tc.setup(e)
				before := slices.Clone(e.vms.vm.Shares)
				e.request(domain.ReplacementSourceManual)
				e.ended(asleep, domain.ReplacementFailed, tc.want)
				e.calls()
				e.shares(before...)
			})
		})
	}
}

// A kind Hive does not know: the agent's own report settles the source.
func TestShares_SourceFromReport(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.withCredential("custom", "new")
		e.vms.vm.Shares, e.vms.authRefs = []string{"auth/new", "auth/old"}, []string{"new", "old"}
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.shares("auth/new")
	})
}

// A detach that Nexus refuses never lets the agent start on the new profile:
// the VM starts again only as it was before, or stays asleep.
func TestShares_DetachRefused(t *testing.T) {
	bothStates(t, func(t *testing.T, e *env, asleep bool) {
		e.withCredential(domain.AccountKindOpenAICompatible, "")
		e.vms.needRef = ""
		e.vms.fail["shares"] = errState
		e.vms.hook = func(op string) {
			if op == "start" && e.prof.CredentialRef != "old" {
				t.Error("started before the previous profile was back")
			}
		}
		e.requestSwitch("old")
		e.ended(asleep, domain.ReplacementFailed, "HTTP 409")
		e.shares("models", "auth/old", "authority/x")
		if n := countCalls(e, "shares"); n != maxAttempts || e.prof.CredentialRef != "old" {
			t.Errorf("%d share changes, credential_ref %q", n, e.prof.CredentialRef)
		}
	})
}

// Nexus accepts the change, but the VM still has the old folder: it is not
// started, neither on the new profile nor after the rollback.
func TestShares_ReadbackMismatch(t *testing.T) {
	bothStates(t, func(t *testing.T, e *env, _ bool) {
		e.vms.ignoreRemove = true
		e.request(domain.ReplacementSourceManual)
		e.leftStopped("not verified")
		if n := countCalls(e, "start"); n != 0 {
			t.Errorf("started %d times", n)
		}
	})
}

// A folder that appears after the shares were set keeps the VM from starting.
func TestShares_CheckedRightBeforeStart(t *testing.T) {
	bothStates(t, func(t *testing.T, e *env, asleep bool) {
		e.prof.Runtime = "adjutant-openai"
		starts := 0
		e.vms.hook = func(op string) {
			switch op {
			case "env":
				if starts++; starts == 1 {
					e.set(func(f *fakeVMs) { f.vm.Shares = append(f.vm.Shares, "auth/late") })
				}
			case "start":
				if !slices.Contains(e.vms.vm.Shares, "auth/old") || slices.Contains(e.vms.vm.Shares, "auth/late") {
					t.Errorf("started with %v", e.vms.vm.Shares)
				}
			}
		}
		e.requestSwitch("old")
		e.ended(asleep, domain.ReplacementFailed, "auth/late")
		e.shares("models", "auth/old", "authority/x")
		e.config(acpImage, oldSecret, false)
	})
}

// A rollback leaves only the folder of the restored profile: neither the parent
// nor the folder of another account comes back.
func TestShares_RollBackNeverAttachesParent(t *testing.T) {
	for name, have := range map[string][]string{
		"parent":       {"auth", "auth/extra"},
		"other folder": {"auth/old", "auth/extra"},
	} {
		t.Run(name, func(t *testing.T) {
			bothStates(t, func(t *testing.T, e *env, asleep bool) {
				e.prof.Runtime = "adjutant-openai"
				e.withCredential(domain.AccountKindOpenAICompatible, "")
				e.vms.needRef = ""
				e.vms.vm.Shares = append([]string{"models"}, have...)
				e.vms.fail["env"], e.vms.failTimes["env"] = errState, 3
				e.requestSwitch("old")
				e.ended(asleep, domain.ReplacementFailed, "HTTP 409")
				e.shares("models", "auth/old")
			})
		})
	}
}

// Without a profile to restore, the rollback keeps to the current one. A VM
// that still has a folder which that does not allow is not started.
func TestShares_RollBackLeavesStopped(t *testing.T) {
	noLogin := func(e *env) {
		e.withCredential(domain.AccountKindOpenAICompatible, "")
		e.vms.needRef = ""
	}
	for name, tc := range map[string]struct {
		setup   func(e *env)
		request func(e *env)
		want    string
		left    []string
	}{
		"empty set, readback mismatch": {func(e *env) {
			noLogin(e)
			e.vms.ignoreRemove = true
		}, nil, "not verified", []string{"auth/old"}},
		"empty set, detach refused": {func(e *env) {
			noLogin(e)
			e.vms.fail["shares"] = errState
		}, nil, "HTTP 409", []string{"auth/old"}},
		"stale folder, detach refused": {func(e *env) {
			e.vms.fail["shares"] = errState
		}, nil, "HTTP 409", []string{"auth/old"}},
		"parent, detach refused": {func(e *env) {
			noLogin(e)
			e.vms.vm.Shares = []string{"auth"}
			e.vms.fail["shares"] = errState
		}, nil, "HTTP 409", []string{"auth"}},
		"parent, detach refused, profile restored": {func(e *env) {
			noLogin(e)
			e.vms.vm.Shares = []string{"auth"}
			e.vms.fail["shares"] = errState
		}, func(e *env) { e.requestSwitch("old") }, "HTTP 409", []string{"auth"}},
		"extra folder, detach refused, profile restored": {func(e *env) {
			noLogin(e)
			e.vms.vm.Shares = []string{"auth/old", "auth/extra"}
			e.vms.fail["shares"] = errState
		}, func(e *env) { e.requestSwitch("old") }, "HTTP 409", []string{"auth/old", "auth/extra"}},
		"restored profile cannot be classified": {func(e *env) {
			noLogin(e)
			e.vms.fail["shares"], e.vms.failTimes["shares"] = errState, maxAttempts
		}, func(e *env) {
			e.requestSwitch("old")
			restore := e.svc.RestoreProfile
			e.svc.RestoreProfile = func(ctx context.Context, a *domain.Agent, p *domain.ProfileSpec) error {
				err := restore(ctx, a, p)
				e.withCredential("custom", "old")
				return err
			}
		}, "unknown whether credential_ref", []string{"auth/old"}},
	} {
		t.Run(name, func(t *testing.T) {
			bothStates(t, func(t *testing.T, e *env, _ bool) {
				e.vms.vm.Shares = []string{"auth/old"}
				tc.setup(e)
				if tc.request == nil {
					e.request(domain.ReplacementSourceManual)
				} else {
					tc.request(e)
				}
				e.leftStopped(tc.want)
				if n := countCalls(e, "start"); n != 0 {
					t.Errorf("started %d times", n)
				}
				if !slices.Equal(e.vms.vm.Shares, tc.left) {
					t.Errorf("shares = %v, want %v", e.vms.vm.Shares, tc.left)
				}
			})
		})
	}
}

// Something else started the VM before its folders were removed: the rollback
// stops it, although nothing was changed.
func TestShares_RollBackStopsStaleFolder(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.withCredential(domain.AccountKindOpenAICompatible, "")
		e.vms.needRef = ""
		e.vms.fail["shares"] = errState
		n := 0
		e.vms.hook = func(op string) {
			if op != "shares" {
				return
			}
			if n++; n == maxAttempts {
				e.set(func(f *fakeVMs) { f.vm.State, f.vm.ExitReason = "running", "" })
			}
		}
		e.request(domain.ReplacementSourceManual)
		e.leftStopped("HTTP 409")
		if n := countCalls(e, "stop"); n != 2 {
			t.Errorf("stopped %d times, want 2", n)
		}
	})
}

// The previous account was mounted by a fixed share of its own. The rollback
// does not attach its folder at the same path, which Nexus would refuse.
func TestShares_RollBackLegacyShare(t *testing.T) {
	bothStates(t, func(t *testing.T, e *env, asleep bool) {
		e.prof.Runtime = "adjutant-openai"
		e.vms.vm.Shares = []string{"old"}
		e.vms.fail["env"], e.vms.failTimes["env"] = errState, 3
		e.requestSwitch("old")
		e.ended(asleep, domain.ReplacementFailed, "HTTP 409")
		e.shares("old")
	})
}

// Only the agent's own report told where the credential is. The stopped agent
// cannot repeat it, but the profile is the one it was checked for.
func TestShares_RollBackSourceFromReport(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.prof.Runtime = "adjutant-openai"
		e.withCredential("custom", "new")
		e.vms.vm.Shares, e.vms.authRefs = []string{"auth/new", "auth/old"}, []string{"new", "old"}
		e.vms.fail["env"], e.vms.failTimes["env"] = errState, 3
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "HTTP 409")
		e.shares("auth/new")
	})
}

// Hive restarted while it removed the folders: an empty target is still a
// target, also when the setting changed meanwhile.
func TestShares_EmptySetResumed(t *testing.T) {
	shareTest(t, func(t *testing.T, e *env) {
		e.withCredential(domain.AccountKindOpenAICompatible, "")
		e.vms.needRef = ""
		ctx, cancel := context.WithCancel(context.Background())
		e.vms.hook = func(op string) {
			if op == "shares" {
				cancel()
			}
		}
		e.vms.fail["shares"], e.vms.failTimes["shares"] = context.Canceled, 1
		e.request(domain.ReplacementSourceManual)
		e.svc.RunPending(ctx)
		if r := e.latest(); r.State != domain.ReplacementUpdating || !slices.Equal(r.PrevShares, []string{"auth/old"}) {
			t.Fatalf("interrupted replacement = %+v", r)
		}
		e.vms.hook, e.svc.AuthShare = nil, ""
		e.finished(domain.ReplacementApplied, "")
		e.shares("models", "authority/x")
	})
}

// A recovery reconciles the shares with the verified profile it restores.
func TestRecover_Shares(t *testing.T) {
	setup := func(e *recEnv) {
		e.svc.AuthShare = "auth"
		e.withCredential(domain.AccountKindClaudeACP, "new")
		e.vms.vm.Shares = []string{"models", "auth/old", "auth/extra"}
		e.vms.authRefs = []string{"old", "extra"}
		e.baseline(acpImage, openaiImage, goodOwn)
	}
	t.Run("exact", func(t *testing.T) {
		recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
			setup(e)
			e.vms.needRef = "new"
			e.recover()
			e.finished(domain.ReplacementApplied, "")
			e.shares("models", "auth/new")
		})
	})
	t.Run("detach refused", func(t *testing.T) {
		recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
			setup(e)
			e.recover()
			e.vms.fail["shares"] = errState
			e.leftStopped("Recovery failed")
			if n := countCalls(e.env, "start"); n != 0 {
				t.Errorf("started %d times", n)
			}
			e.shares("models", "auth/old", "auth/extra")
		})
	})
	t.Run("ambiguous", func(t *testing.T) {
		recoveryTest(t, openaiImage, func(t *testing.T, e *recEnv) {
			setup(e)
			e.vms.vm.Shares = append(e.vms.vm.Shares, "auth/a/b")
			e.recover()
			e.finished(domain.ReplacementFailed, "Recovery not started")
			e.calls()
		})
	})
}
