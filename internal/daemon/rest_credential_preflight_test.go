// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/replace"
	"google.golang.org/protobuf/proto"
)

// refsVM is a still VM whose Adjutant reports the mounted credentials.
type refsVM struct {
	stillVM
	st *nexus.DrainStatus
}

func (v *refsVM) DrainStatus(_ context.Context, _ string) (*nexus.DrainStatus, error) {
	return proto.Clone(v.st).(*nexus.DrainStatus), nil
}

// newPreflightEnv is newReplaceEnv with the credential preflight wired as in
// production, and the accounts claude (auth share "work"), copilot (secret
// "copilot-token") and agy (no credential_ref).
func newPreflightEnv(t *testing.T) (*replaceEnv, *refsVM) {
	t.Helper()
	re := newReplaceEnv(t)
	e := re.dbPolicyEnv
	health := NewHealthService()
	prov := NewProvisioningService(e.store, health, 10)
	ready, rev := true, uint32(0)
	vms := &refsVM{
		stillVM: stillVM{vm: nexus.VM{ID: "vm1", State: nexus.StateRunning, Env: map[string]string{replace.AgentNameEnv: e.agentA.ID}}},
		st:      &nexus.DrainStatus{State: "running", Ready: &ready, ProfileRevision: &rev, AuthRefs: []string{}, SecretRefs: []string{}},
	}
	svc := replace.New(replace.Config{
		Store: e.store, VMs: vms, Resolve: prov.Profiles().Resolve, Timing: replace.DefaultTiming(),
		CredentialSource: CredentialSourceFromInventory(e.store),
		NewID:            func() string { return NewID("rp") },
	})
	prov.Profiles().OnRestart(ReplaceOnRestart(e.store, svc))
	prov.Profiles().OnPreflight(func(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error {
		return svc.PreflightCredential(ctx, agent, prof)
	})
	prov.Profiles().OnStagingWarning(svc.StagingWarning)
	prov.Profiles().OnObserveApplied(svc.ObserveApplied)
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: health, Store: e.store, Provisioning: prov, Replacements: svc,
	})
	for _, a := range []map[string]any{
		{"name": "claude", "kind": "claude-acp", "credential_ref": "work"},
		{"name": "copilot", "kind": "copilot-token", "credential_ref": "copilot-token", "runtime": "adjutant-acp", "harness": "copilot", "provider": "github"},
		{"name": "agy", "kind": "agy-acp"},
	} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok", a)
	}
	return re, vms
}

func (e *replaceEnv) openReplacements() int {
	e.t.Helper()
	list, err := e.store.ListOpenReplacements(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return len(list)
}

func (e *replaceEnv) ownAccount() string {
	e.t.Helper()
	p, err := e.store.GetAgentProfile(context.Background(), e.agentA.ID)
	if err != nil {
		return "none"
	}
	return p.Account + "/" + p.Model
}

func TestREST_ApplyImmediatelyCredentialPreflight(t *testing.T) {
	e, vms := newPreflightEnv(t)
	ctx := context.Background()
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	put := func(want int, account string, now bool) []byte {
		t.Helper()
		return e.expect(want, http.MethodPut, own, "lead-tok", map[string]any{"account": account, "model": "m", "apply_immediately": now})
	}
	put(http.StatusOK, "agy", true) // no credential_ref: passes
	if e.openReplacements() != 1 {
		t.Fatal("no replacement queued")
	}
	before, err := e.store.GetProfileRevision(ctx, e.agentA.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Missing auth share and missing secret: refused, nothing changes.
	for account, path := range map[string]string{"claude": "/run/workfort-auth/work", "copilot": "/run/secrets/copilot-token"} {
		out := string(put(http.StatusUnprocessableEntity, account, true))
		if !strings.Contains(out, path) || !strings.Contains(out, "vm1") {
			t.Errorf("%s: %s", account, out)
		}
	}
	// In the other store does not count.
	vms.st.AuthRefs, vms.st.SecretRefs = []string{"copilot-token"}, []string{"work"}
	put(http.StatusUnprocessableEntity, "claude", true)
	put(http.StatusUnprocessableEntity, "copilot", true)
	if after, _ := e.store.GetProfileRevision(ctx, e.agentA.ID); *after != *before || e.ownAccount() != "agy/m" || e.openReplacements() != 1 {
		t.Errorf("refused change left a trace: %+v -> %+v, %s, %d open", before, after, e.ownAccount(), e.openReplacements())
	}

	// Without apply_immediately nothing is checked.
	put(http.StatusOK, "claude", false)
	// Present refs pass.
	vms.st.AuthRefs, vms.st.SecretRefs = []string{"work"}, []string{"copilot-token"}
	put(http.StatusOK, "claude", true)
	put(http.StatusOK, "copilot", true)
	// Omitted refs mean that nothing is mounted (adjutant.v1.DrainStatus
	// leaves out empty lists).
	vms.st.AuthRefs, vms.st.SecretRefs = nil, nil
	put(http.StatusUnprocessableEntity, "claude", true)
}

func TestREST_DeleteProfileCredentialPreflight(t *testing.T) {
	e, vms := newPreflightEnv(t)
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	team := "/v1/teams/" + e.teamA.ID + "/profile"
	e.expect(http.StatusOK, http.MethodPut, team, "root-tok", map[string]any{"account": "claude", "model": "m"})
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "m"})
	// The harness change (claude -> agy) queued a replacement by itself.
	open := e.openReplacements()
	// The team default needs "work", which is not mounted.
	out := string(e.expect(http.StatusUnprocessableEntity, http.MethodDelete, own+"?apply_immediately=true", "root-tok", nil))
	if !strings.Contains(out, "/run/workfort-auth/work") || e.ownAccount() != "agy/m" || e.openReplacements() != open {
		t.Errorf("delete: %s, %s, %d open", out, e.ownAccount(), e.openReplacements())
	}
	e.expect(http.StatusOK, http.MethodDelete, own, "root-tok", nil)
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "m"})
	vms.st.AuthRefs = []string{"work"}
	e.expect(http.StatusOK, http.MethodDelete, own+"?apply_immediately=true", "root-tok", nil)
	if e.ownAccount() != "none" {
		t.Errorf("own profile = %s", e.ownAccount())
	}
}

func TestREST_SwitchOnCredentialPreflight(t *testing.T) {
	e, vms := newPreflightEnv(t)
	ctx := context.Background()
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+e.agentA.ID+"/profile", "root-tok", map[string]any{"account": "claude", "model": "m"})
	e.agentA.Switch.Enabled, e.agentA.Switch.Step = false, domain.SwitchOff
	if err := e.store.UpdateAgentSwitch(ctx, e.agentA.ID, &e.agentA.Switch); err != nil {
		t.Fatal(err)
	}
	path := "/v1/agents/" + e.agentA.ID + "/switch"
	out := string(e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, "root-tok", map[string]any{"enabled": true}))
	if !strings.Contains(out, "/run/workfort-auth/work") {
		t.Errorf("switch on: %s", out)
	}
	if a, _ := e.store.GetAgent(ctx, e.agentA.ID); a.Switch.Enabled {
		t.Error("switched on anyway")
	}
	vms.st.AuthRefs = []string{"work"}
	e.expect(http.StatusAccepted, http.MethodPut, path, "root-tok", map[string]any{"enabled": true})
}

// Unknown kinds go by the credential inventory.
func TestCredentialSourceFromInventory(t *testing.T) {
	e, _ := newPreflightEnv(t)
	ctx := context.Background()
	if _, err := e.store.ReplaceCredentialInventory(ctx, domain.CredentialSourceSecret, []string{"pat", "both"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.ReplaceCredentialInventory(ctx, domain.CredentialSourceAuthShare, []string{"dir", "both"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	src := CredentialSourceFromInventory(e.store)
	for ref, want := range map[string]string{"pat": domain.CredentialSourceSecret, "dir": domain.CredentialSourceAuthShare, "both": "", "none": ""} {
		if got, err := src(ctx, "github-copilot", ref); err != nil || got != want {
			t.Errorf("%s: %q, %v; want %q", ref, got, err, want)
		}
	}
}
