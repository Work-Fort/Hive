// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/Work-Fort/Hive/internal/rollout"
)

// fakeNexus is an HTTP stand-in for a Nexus that can change the shares of
// stopped VMs. The agent in a VM sees the folders of the VM's shares, and
// does not start without the one its profile needs.
type fakeNexus struct {
	mu  sync.Mutex
	vms map[string]*fakeNexusVM
	// old is a Nexus without PATCH /v1/vms/{id}/shares.
	old bool
	// forbidden is a Nexus that does not let Hive change VMs (vm:launch).
	forbidden bool
	// profile returns what the agent boots with.
	profile func(agentID string) (ref string, rev int64)
	// patches are the accepted share changes by VM.
	patches map[string]int
}

type fakeNexusVM struct {
	domain.VM
	drain, bootErr string
	rev            int64
	refs           []string
}

func (f *fakeNexus) boot(vm *fakeNexusVM) {
	vm.State, vm.drain, vm.bootErr, vm.refs = domain.VMStateRunning, "running", "", []string{}
	for _, share := range vm.Shares {
		vm.refs = append(vm.refs, path.Base(share))
	}
	ref, rev := f.profile(vm.Env[replace.AgentNameEnv])
	if vm.rev = rev; ref != "" && !slices.Contains(vm.refs, ref) {
		vm.rev, vm.bootErr = 0, fmt.Sprintf("credential_ref %q: folder is not mounted", ref)
	}
}

// wireVM is vm as Nexus sends it (workfort.nexus.v1 Vm).
func wireVM(vm domain.VM) map[string]any {
	return map[string]any{
		"id": vm.ID, "node_id": vm.NodeID, "name": vm.Name, "state": vm.State, "draining": vm.Draining, "exit_reason": vm.ExitReason,
		"image": vm.Image, "env": vm.Env, "tags": vm.Tags, "shares": vm.Shares, "stopped_ttl_sec": vm.StoppedTTLSec,
	}
}

func (f *fakeNexus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(code int, body any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
	id, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/vms/"), "/")
	vm := f.vms[id]
	if vm == nil || (f.old && action == "shares") {
		reply(http.StatusNotFound, map[string]string{"detail": "not found"})
		return
	}
	var body struct {
		Cmd         []string `json:"cmd"`
		Image       string   `json:"image"`
		Add, Remove []string
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	switch r.Method + " " + action {
	case "GET ":
		reply(http.StatusOK, wireVM(vm.VM))
	case "POST exec":
		out := ""
		switch strings.Join(body.Cmd, " ") {
		case "adjutant drain":
			vm.drain = "drained"
		case "adjutant drain --cancel":
			vm.drain = "running"
		default:
			b, _ := json.Marshal(map[string]any{"state": vm.drain, "ready": vm.bootErr == "", "profile_revision": vm.rev,
				"error": vm.bootErr, "auth_refs": vm.refs, "secret_refs": []string{}})
			out = string(b)
		}
		reply(http.StatusOK, map[string]any{"exit_code": 0, "stdout": out})
	case "POST stop":
		vm.State, vm.ExitReason = "stopped", "stopped"
		reply(http.StatusAccepted, wireVM(vm.VM))
	case "POST start":
		f.boot(vm)
		reply(http.StatusOK, wireVM(vm.VM))
	case "PUT image":
		vm.Image = body.Image
		reply(http.StatusOK, wireVM(vm.VM))
	case "PATCH shares": // the checks of Nexus v0.57.0, in its order
		if len(body.Add)+len(body.Remove) == 0 {
			reply(http.StatusBadRequest, map[string]string{"detail": "add or remove is required"})
			return
		}
		if f.forbidden {
			reply(http.StatusForbidden, map[string]string{"detail": "needs vm:launch"})
			return
		}
		if vm.State == domain.VMStateRunning {
			reply(http.StatusConflict, map[string]string{"detail": "the VM must be stopped"})
			return
		}
		vm.Shares = append(slices.DeleteFunc(vm.Shares, func(s string) bool { return slices.Contains(body.Remove, s) }), body.Add...)
		f.patches[id]++
		reply(http.StatusOK, wireVM(vm.VM))
	default:
		reply(http.StatusNotFound, map[string]string{"detail": "not found"})
	}
}

func (f *fakeNexus) shares(id string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(slices.Values(f.vms[id].Shares))
}

type accountSharesEnv struct {
	*dbPolicyEnv
	nexus *fakeNexus
	svc   *replace.Service
	prov  *ProvisioningService
}

// newAccountSharesEnv has the agents w1, w2 and w3 on the VMs vm-w1, vm-w2
// and vm-w3 with account claude, and the new account chatgpt. The folders are
// in the share workfort-auth; w2 has claude from an older fixed share.
func newAccountSharesEnv(t *testing.T) *accountSharesEnv {
	t.Helper()
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	health := NewHealthService()
	prov := NewProvisioningService(e.store, health, 10)
	fake := &fakeNexus{vms: map[string]*fakeNexusVM{}, patches: map[string]int{}}
	fake.profile = func(id string) (string, int64) {
		agent, err := e.store.GetAgent(ctx, id)
		if err != nil {
			return "", 0
		}
		p, err := prov.Profiles().Resolve(ctx, agent)
		if err != nil || p == nil {
			return "", 0
		}
		return p.CredentialRef, p.ProfileRevision
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	client, err := nexus.New(nexus.Config{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	svc := replace.New(replace.Config{
		Store: e.store, VMs: client, Resolve: prov.Profiles().Resolve, Compute: prov.Profiles().Compute, RestoreProfile: prov.Profiles().RestoreAgentProfile,
		CredentialSource: CredentialSourceFromInventory(e.store), AuthShare: "workfort-auth",
		NewID: func() string { return NewID("rp") },
		Timing: replace.Timing{Interval: time.Hour, DrainPoll: time.Millisecond, DrainTimeout: 10 * time.Second,
			VerifyPoll: time.Millisecond, VerifyTimeout: 10 * time.Second, Retry: time.Millisecond, LockTTL: time.Minute},
	})
	prov.Profiles().OnRestart(ReplaceOnRestart(e.store, svc))
	prov.Profiles().OnPreflight(svc.PreflightCredential)
	prov.Profiles().OnStagingWarning(svc.StagingWarning)
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: health, Store: e.store, Provisioning: prov, Replacements: svc,
	})
	for name, kind := range map[string]string{"claude": "claude-acp", "chatgpt": "openai-chatgpt"} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
			map[string]any{"name": name, "kind": kind, "credential_ref": name})
		if _, err := e.store.AddDiscoveredModels(ctx, name, []domain.DiscoveredModel{{ModelID: "m"}}, 100); err != nil {
			t.Fatal(err)
		}
	}
	for id, share := range map[string]string{"w1": "workfort-auth/claude", "w2": "claude", "w3": "workfort-auth/claude"} {
		if err := e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: e.teamA.ID, NexusVMID: "vm-" + id}); err != nil {
			t.Fatal(err)
		}
		e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+id+"/profile", "root-tok", map[string]any{"account": "claude", "model": "m"})
		vm := &fakeNexusVM{VM: domain.VM{ID: "vm-" + id, State: domain.VMStateRunning, Image: "img:v1",
			Env:    map[string]string{replace.AgentNameEnv: id, replace.FlowHoldTargetEnv: "agent:" + id},
			Shares: []string{"models", share}}}
		fake.vms[vm.ID] = vm
		fake.boot(vm)
	}
	return &accountSharesEnv{dbPolicyEnv: e, nexus: fake, svc: svc, prov: prov}
}

func (e *accountSharesEnv) wantShares(id string, want ...string) {
	e.t.Helper()
	if got := e.nexus.shares("vm-" + id); !slices.Equal(got, want) {
		e.t.Errorf("%s: shares = %v, want %v", id, got, want)
	}
}

func (e *accountSharesEnv) account(id string) string {
	e.t.Helper()
	p, err := e.store.GetAgentProfile(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return p.Account
}

// Choosing a new account and applying it needs no operator.
func TestREST_SwitchToUnmountedAccount(t *testing.T) {
	e := newAccountSharesEnv(t)
	own := "/v1/agents/w1/profile"
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/w1/wake-spec", "root-tok",
		map[string]any{"cores": 1, "memory_gib": 1, "shares": []string{"models", "workfort-auth/claude"}})

	// A same-runtime save changes no shares, and says what applying does.
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "claude-2", "kind": "claude-acp", "credential_ref": "claude-2"})
	out := string(e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "claude-2", "model": "m"}))
	if !strings.Contains(out, "restarts the agent") || strings.Contains(out, "operator") || strings.Contains(out, "replacement_queued") {
		t.Errorf("staged: %s", out)
	}
	e.svc.RunPending(context.Background())
	e.wantShares("w1", "models", "workfort-auth/claude")

	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true})
	e.svc.RunPending(context.Background())
	e.wantShares("w1", "models", "workfort-auth/chatgpt")
	if out := string(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/w1/replacements", "root-tok", nil)); !strings.Contains(out, `"state":"applied"`) {
		t.Errorf("replacements: %s", out)
	}
	spec := string(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/w1/wake-spec", "root-tok", nil))
	if !strings.Contains(spec, `"shares":["models","workfort-auth/chatgpt"]`) {
		t.Errorf("wake spec: %s", spec)
	}
}

// An older Nexus, or one that does not let Hive change VMs, refuses the change
// before anything is saved.
func TestREST_SwitchAccountRefusedByNexus(t *testing.T) {
	t.Run("old", func(t *testing.T) {
		testSwitchRefused(t, func(f *fakeNexus) { f.old = true }, "v0.57.0 or later")
	})
	t.Run("forbidden", func(t *testing.T) {
		testSwitchRefused(t, func(f *fakeNexus) { f.forbidden = true }, "needs vm:launch")
	})
}

func testSwitchRefused(t *testing.T, setup func(*fakeNexus), want string) {
	t.Helper()
	e := newAccountSharesEnv(t)
	setup(e.nexus)
	out := string(e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true}))
	if !strings.Contains(out, want) {
		t.Errorf("answer: %s", out)
	}
	if open, err := e.store.ListOpenReplacements(context.Background()); err != nil || len(open) != 0 || e.account("w1") != "claude" {
		t.Errorf("open = %v, %v, account %s", open, err, e.account("w1"))
	}
	e.wantShares("w1", "models", "workfort-auth/claude")
}

// A wake spec never gets the parent share with every account's login.
func TestREST_WakeSpecParentShare(t *testing.T) {
	e := newAccountSharesEnv(t)
	for share, want := range map[string]int{
		"workfort-auth": http.StatusUnprocessableEntity, "workfort-auth/..": http.StatusUnprocessableEntity,
		"workfort-auth/a/b": http.StatusUnprocessableEntity, "workfort-auth/claude": http.StatusOK,
	} {
		e.expect(want, http.MethodPut, "/v1/agents/w1/wake-spec", "root-tok",
			map[string]any{"cores": 1, "memory_gib": 1, "shares": []string{share}})
	}
}

// A rollout moves every agent's folder, one after the other.
func TestRolloutAttachesAccountShares(t *testing.T) {
	e := newAccountSharesEnv(t)
	ctx := context.Background()
	rollouts := NewRollouts(e.store, e.prov.Profiles(), e.svc, nil)
	e.svc.OnRollBack(rollouts.RolledBack)
	run := func(account string) *domain.AccountRollout {
		t.Helper()
		_, r, err := rollouts.Create(ctx, rollout.Request{AgentIDs: []string{"w1", "w2", "w3"}, Account: account, Model: "m", Confirm: true})
		if err != nil {
			t.Fatal(err)
		}
		for range 50 {
			if _, err := rollouts.Step(ctx); err != nil {
				t.Fatal(err)
			}
			e.svc.RunPending(ctx)
			if r, err = rollouts.Get(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
			if r.State != domain.RolloutRunning {
				break
			}
		}
		return r
	}
	if r := run("chatgpt"); r.State != domain.RolloutDone {
		t.Fatalf("rollout = %s %s", r.State, r.Message)
	}
	e.wantShares("w1", "models", "workfort-auth/chatgpt")
	e.wantShares("w2", "claude", "models", "workfort-auth/chatgpt") // the fixed share stays
	e.wantShares("w3", "models", "workfort-auth/chatgpt")

	// And back: w2 has claude from its fixed share, so it only loses the other.
	if r := run("claude"); r.State != domain.RolloutDone {
		t.Fatalf("rollout back = %s %s", r.State, r.Message)
	}
	e.wantShares("w1", "models", "workfort-auth/claude")
	e.wantShares("w2", "claude", "models")
	e.wantShares("w3", "models", "workfort-auth/claude")
	if e.nexus.patches["vm-w1"] != 2 || e.nexus.patches["vm-w2"] != 2 {
		t.Errorf("patches = %v", e.nexus.patches)
	}
}
