// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Proto/wire"
)

func TestDrainStatus_RefsDecode(t *testing.T) {
	t.Parallel()
	omitted, none, some := &nexus.DrainStatus{}, &nexus.DrainStatus{}, &nexus.DrainStatus{}
	if err := wire.Unmarshal([]byte(`{"state":"running"}`), omitted); err != nil {
		t.Fatal(err)
	}
	if err := wire.Unmarshal([]byte(`{"state":"running","auth_refs":[],"secret_refs":[]}`), none); err != nil {
		t.Fatal(err)
	}
	if err := wire.Unmarshal([]byte(`{"state":"running","auth_refs":["claude-work"],"secret_refs":["copilot-token"]}`), some); err != nil {
		t.Fatal(err)
	}
	// Omitted and empty lists both mean that nothing is mounted.
	for _, st := range []*nexus.DrainStatus{omitted, none} {
		if len(st.AuthRefs)+len(st.SecretRefs) != 0 {
			t.Errorf("refs = %#v %#v, want none", st.AuthRefs, st.SecretRefs)
		}
		if err := CheckMountedCredential("vm1", st, "", "claude-work"); !errors.Is(err, domain.ErrCredentialNotMounted) {
			t.Errorf("err = %v, want not mounted", err)
		}
	}
	if len(some.AuthRefs) != 1 || len(some.SecretRefs) != 1 {
		t.Errorf("refs = %v %v", some.AuthRefs, some.SecretRefs)
	}
}

func TestCheckMountedCredential(t *testing.T) {
	t.Parallel()
	auth, secret := domain.CredentialSourceAuthShare, domain.CredentialSourceSecret
	for name, tc := range map[string]struct {
		auth, secret []string
		source, ref  string
		want         string // "" = passes
	}{
		"auth present":                    {[]string{"claude-work"}, []string{}, auth, "claude-work", ""},
		"auth missing":                    {[]string{"other"}, []string{"claude-work"}, auth, "claude-work", "/run/workfort-auth/claude-work"},
		"auth reported empty":             {[]string{}, nil, auth, "claude-work", "/run/workfort-auth/claude-work"},
		"auth omitted":                    {nil, []string{"claude-work"}, auth, "claude-work", "/run/workfort-auth/claude-work"},
		"secret present":                  {[]string{}, []string{"copilot-token"}, secret, "copilot-token", ""},
		"secret missing":                  {[]string{"copilot-token"}, []string{}, secret, "copilot-token", "/run/secrets/copilot-token"},
		"secret omitted":                  {[]string{"copilot-token"}, nil, secret, "copilot-token", "/run/secrets/copilot-token"},
		"unknown in auth":                 {[]string{"x"}, []string{}, "", "x", ""},
		"unknown in secret":               {[]string{}, []string{"x"}, "", "x", ""},
		"unknown missing":                 {[]string{}, []string{}, "", "x", "/run/workfort-auth/x or /run/secrets/x"},
		"unknown in auth, secret omitted": {[]string{"x"}, nil, "", "x", ""},
		"unknown both omitted":            {nil, nil, "", "x", "/run/workfort-auth/x or /run/secrets/x"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := CheckMountedCredential("vm1", &nexus.DrainStatus{AuthRefs: tc.auth, SecretRefs: tc.secret}, tc.source, tc.ref)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if !errors.Is(err, domain.ErrCredentialNotMounted) || !strings.Contains(err.Error(), tc.want) ||
				!strings.Contains(err.Error(), "vm1") || !strings.Contains(err.Error(), `"`+tc.ref+`"`) {
				t.Fatalf("err = %v, want one naming %s", err, tc.want)
			}
		})
	}
}

func TestCredentialSourceOfKind(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]string{
		domain.AccountKindClaudeACP: domain.CredentialSourceAuthShare, domain.AccountKindAgyACP: domain.CredentialSourceAuthShare,
		domain.AccountKindOpenAIChatGPT: domain.CredentialSourceAuthShare, domain.AccountKindAnthropicAPI: domain.CredentialSourceSecret,
		domain.AccountKindGoogleAPI: domain.CredentialSourceSecret, domain.AccountKindOpenAICompatible: domain.CredentialSourceSecret,
		domain.AccountKindCopilotToken: domain.CredentialSourceSecret, "github-copilot": "",
	} {
		if got := domain.CredentialSourceOfKind(kind); got != want {
			t.Errorf("%s: source = %q, want %q", kind, got, want)
		}
	}
}

// withCredential gives the agent a profile that needs ref.
func (e *env) withCredential(kind, ref string) {
	e.prof.AccountKind, e.prof.CredentialRef = kind, ref
}

// A replacement checks the refs it read anyway, before it drains.
func TestReplace_CredentialPreflight(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		kind, ref    string
		auth, secret []string
		want         string // "" = applied
	}{
		"auth missing":         {domain.AccountKindClaudeACP, "claude-work", []string{}, []string{"claude-work"}, "/run/workfort-auth/claude-work"},
		"auth present":         {domain.AccountKindClaudeACP, "claude-work", []string{"claude-work"}, []string{}, ""},
		"secret missing":       {domain.AccountKindCopilotToken, "copilot-token", []string{"copilot-token"}, []string{}, "/run/secrets/copilot-token"},
		"secret present":       {domain.AccountKindAnthropicAPI, "anthropic-key", []string{}, []string{"anthropic-key"}, ""},
		"refs omitted":         {domain.AccountKindClaudeACP, "claude-work", nil, nil, "/run/workfort-auth/claude-work"},
		"no credential_ref":    {domain.AccountKindAgyACP, "", []string{}, []string{}, ""},
		"unknown kind missing": {"github-copilot", "gh", []string{}, []string{}, "or /run/secrets/gh"},
		"unknown kind present": {"github-copilot", "gh", []string{"gh"}, []string{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.withCredential(tc.kind, tc.ref)
				e.vms.authRefs, e.vms.secretRefs = tc.auth, tc.secret
				e.request(domain.ReplacementSourceManual)
				if tc.want == "" {
					e.finished(domain.ReplacementApplied, "")
					return
				}
				e.finished(domain.ReplacementFailed, tc.want)
				e.calls()
				if e.vms.vm.Image != acpImage {
					t.Errorf("image = %s", e.vms.vm.Image)
				}
			})
		})
	}
}

// Unknown kinds are classified by CredentialSource.
func TestReplace_CredentialSourceFunc(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.withCredential("github-copilot", "gh")
		e.svc.CredentialSource = func(context.Context, string, string) (string, error) {
			return domain.CredentialSourceSecret, nil
		}
		// In the wrong store.
		e.vms.authRefs, e.vms.secretRefs = []string{"gh"}, []string{}
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "/run/secrets/gh")
		e.calls()
	})
}

func TestPreflightCredential(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, tc := range map[string]struct {
		setup func(e *env)
		fails bool
	}{
		"missing":           {func(e *env) {}, true},
		"present":           {func(e *env) { e.vms.authRefs = []string{"claude-work"} }, false},
		"refs omitted":      {func(e *env) { e.vms.authRefs, e.vms.secretRefs = nil, nil }, true},
		"switched off":      {func(e *env) { e.agent.Switch.Enabled = false }, false},
		"no vm":             {func(e *env) { e.agent.NexusVMID = "" }, false},
		"vm stopped":        {func(e *env) { e.vms.vm.State = "stopped" }, false},
		"status fails":      {func(e *env) { e.vms.fail["status"] = errors.New("exited with code 1") }, false},
		"no credential_ref": {func(e *env) { e.prof.CredentialRef = "" }, false},
		"no profile":        {func(e *env) { e.prof = nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.agent.Switch.Enabled = true
				e.withCredential(domain.AccountKindClaudeACP, "claude-work")
				e.vms.authRefs, e.vms.secretRefs = []string{}, []string{}
				tc.setup(e)
				err := e.svc.PreflightCredential(ctx, e.agent, e.prof)
				if tc.fails != errors.Is(err, domain.ErrCredentialNotMounted) || (!tc.fails && err != nil) {
					t.Fatalf("err = %v, fails %t", err, tc.fails)
				}
				e.calls()
			})
		})
	}
	if err := (*Service)(nil).PreflightCredential(ctx, &domain.Agent{NexusVMID: "vm1"}, &domain.ResolvedProfile{CredentialRef: "x"}); err != nil {
		t.Errorf("disabled err = %v", err)
	}
}

// PreflightCredentials gives what PreflightCredential gives for each profile,
// with one read of the VM and its status.
func TestPreflightCredentials(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, setup := range map[string]func(e *env){
		"read":         func(e *env) { e.vms.authRefs = []string{"claude-work"} },
		"switched off": func(e *env) { e.agent.Switch.Enabled = false },
		"vm stopped":   func(e *env) { e.vms.vm.State = "stopped" },
		"status fails": func(e *env) { e.vms.fail["status"] = errors.New("exited with code 1") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.agent.Switch.Enabled = true
				e.withCredential(domain.AccountKindClaudeACP, "claude-work")
				e.vms.authRefs, e.vms.secretRefs = []string{}, []string{}
				setup(e)
				other := *e.prof
				other.CredentialRef = "other"
				none := *e.prof
				none.CredentialRef = ""
				profs := []*domain.ResolvedProfile{e.prof, &other, nil, &none}
				var want []error
				for _, p := range profs {
					want = append(want, e.svc.PreflightCredential(ctx, e.agent, p))
				}
				var reads atomic.Int64
				e.vms.hook = func(op string) {
					if op == "get" || op == "status" {
						reads.Add(1)
					}
				}
				got := e.svc.PreflightCredentials(ctx, e.agent, profs)
				if len(got) != len(profs) {
					t.Fatalf("len = %d", len(got))
				}
				for i := range profs {
					if (got[i] == nil) != (want[i] == nil) || (got[i] != nil && got[i].Error() != want[i].Error()) {
						t.Errorf("%d: got %v, want %v", i, got[i], want[i])
					}
				}
				if n := reads.Load(); n > 2 {
					t.Errorf("Nexus reads = %d, want at most 2", n)
				}
			})
		})
	}
	if errs := (*Service)(nil).PreflightCredentials(ctx, &domain.Agent{NexusVMID: "vm1"}, []*domain.ResolvedProfile{{CredentialRef: "x"}}); len(errs) != 1 || errs[0] != nil {
		t.Errorf("disabled errs = %v", errs)
	}
}

// Switching on a running agent whose VM lacks the credential is refused and
// changes nothing.
func TestSwitch_OnRefusedWithoutCredential(t *testing.T) {
	t.Parallel()
	switchTest(t, func(t *testing.T, e *env) {
		e.withCredential(domain.AccountKindClaudeACP, "claude-work")
		e.vms.polls = -1
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchDraining, "")
		e.set(func(f *fakeVMs) { f.authRefs, f.secretRefs = []string{}, []string{} })
		err := e.trySwitch(true, false)
		if !errors.Is(err, domain.ErrCredentialNotMounted) || !strings.Contains(err.Error(), "/run/workfort-auth/claude-work") {
			t.Fatalf("err = %v", err)
		}
		if sw := e.sw(); sw.Enabled {
			t.Errorf("switch = %+v", sw)
		}
		e.set(func(f *fakeVMs) { f.authRefs = []string{"claude-work"} })
		e.switchTo(true, false)
		e.await(10*time.Second, domain.SwitchOn, "")
	})
}
