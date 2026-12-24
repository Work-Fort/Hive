// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flow"
	"github.com/Work-Fort/Hive/internal/infra/flowruntime"
	"github.com/Work-Fort/Hive/internal/replace"
)

// fakeFlowRuntime is Flow's local agent runtime. The first startFails starts
// fail; onStop runs during a stop.
type fakeFlowRuntime struct {
	mu         sync.Mutex
	wasRunning *bool
	stopErr    error
	startFails int
	startFail  flowruntime.Answer
	onStop     func()
	calls      []string
	starts     []flowruntime.StartRequest
}

func (f *fakeFlowRuntime) Stop(_ context.Context, req flowruntime.StopRequest) (*flowruntime.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stop "+req.AgentID)
	if f.onStop != nil {
		f.onStop()
	}
	if f.stopErr != nil {
		return nil, f.stopErr
	}
	return &flowruntime.Answer{HTTPStatus: http.StatusOK, Status: "stopped", WasRunning: f.wasRunning}, nil
}

func (f *fakeFlowRuntime) Start(ctx context.Context, req flowruntime.StartRequest) (*flowruntime.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "start "+req.AgentID)
	f.starts = append(f.starts, req)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.startFails > 0 {
		f.startFails--
		a := f.startFail
		return &a, nil
	}
	return &flowruntime.Answer{HTTPStatus: http.StatusAccepted, Status: flowruntime.StatusStarted}, nil
}

type flowRestartEnv struct {
	*dbPolicyEnv
	flow  *fakeFlowRuntime
	holds *agentHolds
	prov  *ProvisioningService
}

// newFlowRestartEnv is a local fort: Flow runs w1 and w2, which have no
// nexus_vm_id and report running adjutant-acp with the claude account.
func newFlowRestartEnv(t *testing.T) *flowRestartEnv {
	t.Helper()
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	health := NewHealthService()
	prov := NewProvisioningService(e.store, health, 10)
	running := true
	fake := &fakeFlowRuntime{wasRunning: &running, startFail: flowruntime.Answer{HTTPStatus: http.StatusInternalServerError, Detail: "no space left"}}
	holds := &agentHolds{answers: map[string]flow.HoldResult{}}
	svc := replace.New(replace.Config{
		Store: e.store, Runtime: replace.FlowRuntime{Client: fake},
		Timing: replace.Timing{LockTTL: time.Minute, StartRetry: time.Millisecond},
	})
	svc.Holds = holds
	prov.Profiles().OnFlowRestart(RestartThroughFlow(svc), svc.RestartHoldSkip)
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: health, Store: e.store, Provisioning: prov, Wake: svc,
	})
	for name, kind := range map[string]string{"claude": "claude-acp", "agy": "agy-acp", "chatgpt": "openai-chatgpt"} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
			map[string]any{"name": name, "kind": kind, "credential_ref": name})
	}
	for _, id := range []string{"w1", "w2"} {
		if err := e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: e.teamA.ID}); err != nil {
			t.Fatal(err)
		}
		if err := e.store.RecordAppliedProfile(ctx, &domain.AppliedProfile{
			AgentID: id, Revision: 1, Runtime: "adjutant-acp", Harness: "claude", Model: "m",
		}); err != nil {
			t.Fatal(err)
		}
	}
	out := &flowRestartEnv{dbPolicyEnv: e, flow: fake, holds: holds, prov: prov}
	out.put("w1", "claude", false)
	return out
}

func (e *flowRestartEnv) put(id, account string, apply bool) runtimeSwitchView {
	e.t.Helper()
	var v runtimeSwitchView
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+id+"/profile", "root-tok",
		map[string]any{"account": account, "model": "m", "apply_immediately": apply}), &v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

func (e *flowRestartEnv) wantCalls(want ...string) {
	e.t.Helper()
	if !slices.Equal(e.flow.calls, want) {
		e.t.Errorf("flow calls = %v, want %v", e.flow.calls, want)
	}
}

func (e *flowRestartEnv) wantAccount(want string) {
	e.t.Helper()
	if p, err := e.store.GetAgentProfile(context.Background(), "w1"); err != nil || p.Account != want {
		e.t.Errorf("saved profile = %+v, %v; want account %s", p, err, want)
	}
}

func TestREST_FlowRuntimeSwitchable(t *testing.T) {
	e := newFlowRestartEnv(t)
	var one runtimeSwitchView
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/w1/profile", "root-tok", nil), &one); err != nil {
		t.Fatal(err)
	}
	if !one.RuntimeSwitchable {
		t.Error("GET /v1/agents/w1/profile: runtime_switchable = false")
	}
	var rows []struct {
		AgentID           string `json:"agent_id"`
		RuntimeSwitchable bool   `json:"runtime_switchable"`
	}
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agent-profiles", "root-tok", nil), &rows); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, r := range rows {
		if r.AgentID == "w1" {
			seen = r.RuntimeSwitchable
		}
	}
	if !seen {
		t.Errorf("GET /v1/agent-profiles = %+v", rows)
	}
}

func TestREST_FlowRestartRunningAgent(t *testing.T) {
	e := newFlowRestartEnv(t)
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/w1/wake-spec", "root-tok", map[string]any{"cores": 3, "memory_gib": 1})
	v := e.put("w1", "chatgpt", true)
	e.wantCalls("stop w1", "start w1")
	if v.PendingReason != "" || len(v.Warnings) != 0 || v.Effective == nil || v.Effective.Runtime != "adjutant-native" || v.Effective.RestartRequestedRevision == 0 {
		t.Errorf("save = %+v", v)
	}
	if s := e.flow.starts[0].WakeSpec; s == nil || s.Cores != 3 {
		t.Errorf("start sent wake spec %+v", s)
	}
	// The lock is free again, and DELETE restarts the same way.
	e.expect(http.StatusOK, http.MethodDelete, "/v1/agents/w1/profile?apply_immediately=true", "root-tok", nil)
	e.wantCalls("stop w1", "start w1", "stop w1", "start w1")
}

func TestREST_FlowRestartLeavesSleepingAgentAsleep(t *testing.T) {
	e := newFlowRestartEnv(t)
	*e.flow.wasRunning = false
	if v := e.put("w1", "chatgpt", true); v.PendingReason != "" || len(v.Warnings) != 0 {
		t.Errorf("save = %+v", v)
	}
	e.wantCalls("stop w1")
}

func TestREST_FlowRestartUnconfirmed(t *testing.T) {
	e := newFlowRestartEnv(t)
	e.flow.wasRunning = nil
	v := e.put("w1", "chatgpt", true)
	e.wantCalls("stop w1")
	if len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], "could not be confirmed") || !strings.Contains(v.Warnings[0], "was_running") {
		t.Errorf("save = %+v", v)
	}
}

func TestREST_FlowRestartRetriesOnlyStart(t *testing.T) {
	e := newFlowRestartEnv(t)
	e.flow.startFails = 2
	e.put("w1", "chatgpt", true)
	e.wantCalls("stop w1", "start w1", "start w1", "start w1")

	e.flow.calls, e.flow.startFails = nil, 100
	raw := string(e.expect(http.StatusBadGateway, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "agy", "model": "m", "apply_immediately": true}))
	e.wantCalls("stop w1", "start w1", "start w1", "start w1")
	for _, want := range []string{"profile saved", "agent w1 is stopped", "no space left"} {
		if !strings.Contains(raw, want) {
			t.Errorf("502 lacks %q: %s", want, raw)
		}
	}
	e.wantAccount("agy")

	// A refusal that a retry cannot change is not retried.
	e.flow.calls = nil
	e.flow.startFail = flowruntime.Answer{HTTPStatus: http.StatusUnprocessableEntity, Status: flowruntime.StatusNotWakeable, Detail: "no image"}
	e.expect(http.StatusBadGateway, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "claude", "model": "m", "apply_immediately": true})
	e.wantCalls("stop w1", "start w1")
}

func TestREST_FlowRestartStopFails(t *testing.T) {
	e := newFlowRestartEnv(t)
	e.flow.stopErr = errors.New("connection refused")
	raw := string(e.expect(http.StatusBadGateway, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true}))
	e.wantCalls("stop w1")
	if !strings.Contains(raw, "did not confirm") || !strings.Contains(raw, "connection refused") {
		t.Errorf("502 = %s", raw)
	}
}

// A caller that goes away during the stop must not leave the agent down.
func TestFlowRestartSurvivesCanceledCaller(t *testing.T) {
	e := newFlowRestartEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.flow.onStop = cancel
	agent, err := e.store.GetAgent(ctx, "w1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.prov.Profiles().SaveAgentProfile(ctx, agent, domain.ProfileSpec{Account: "chatgpt", Model: "m"}, true); err != nil {
		t.Fatal(err)
	}
	e.wantCalls("stop w1", "start w1")
}

func TestREST_FlowRestartHeldAgent(t *testing.T) {
	for _, state := range []flow.HoldResult{{State: flow.HoldHeld}, {State: flow.HoldUnavailable, Err: errors.New("HTTP 503")}} {
		e := newFlowRestartEnv(t)
		e.holds.set("w1", state)
		v := e.put("w1", "chatgpt", true)
		e.wantCalls()
		if len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], "was not restarted") || v.PendingReason == "" ||
			v.Effective.RestartRequestedRevision != 0 {
			t.Errorf("save = %+v", v)
		}
		e.wantAccount("chatgpt")
	}
}

// The hold is checked again right before the stop.
func TestFlowRestartRechecksHold(t *testing.T) {
	e := newFlowRestartEnv(t)
	e.holds.set("w1", flow.HoldResult{State: flow.HoldHeld})
	note, err := e.prov.Profiles().flowRestart(context.Background(), "w1")
	if err != nil || !strings.Contains(note, "was not restarted") {
		t.Errorf("restart = %q, %v", note, err)
	}
	e.wantCalls()
}

func TestREST_FlowRestartLocked(t *testing.T) {
	e := newFlowRestartEnv(t)
	if _, err := e.store.AcquireReplacementLock(context.Background(), "w1", "someone", "", time.Minute); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusConflict, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true})
	e.wantCalls()
}

func TestREST_FlowStagedChangeStaysPending(t *testing.T) {
	e := newFlowRestartEnv(t)
	for _, account := range []string{"chatgpt", "agy"} {
		v := e.put("w1", account, false)
		all := v.PendingReason + strings.Join(v.Warnings, " ")
		if !strings.Contains(v.PendingReason, "next restart or wake") || strings.Contains(all, "VM") || strings.Contains(all, "Nexus") ||
			v.ReplacementQueued || v.Effective.RestartRequestedRevision != 0 {
			t.Errorf("%s: save = %+v", account, v)
		}
	}
	e.wantCalls()
}

// A team default restarts the team's running agents, skips held ones and
// reports a failed restart without stopping the fan-out.
func TestREST_FlowTeamProfile(t *testing.T) {
	e := newFlowRestartEnv(t)
	e.expect(http.StatusOK, http.MethodDelete, "/v1/agents/w1/profile", "root-tok", nil)
	e.holds.set("w1", flow.HoldResult{State: flow.HoldHeld})
	path := "/v1/teams/" + e.teamA.ID + "/profile"
	out := decodeJSON[teamProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, path, "root-tok",
		map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true}))
	if len(out.HeldAgents) != 1 || out.HeldAgents[0].AgentID != "w1" || len(out.Warnings) != 0 {
		t.Errorf("answer = %+v", out)
	}
	if slices.Contains(e.flow.calls, "stop w1") || !slices.Contains(e.flow.calls, "stop w2") || !slices.Contains(e.flow.calls, "start w2") {
		t.Errorf("flow calls = %v", e.flow.calls)
	}

	e.holds.set("w1", flow.HoldResult{State: flow.HoldClear})
	e.flow.calls, e.flow.startFails = nil, 100
	out = decodeJSON[teamProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, path, "root-tok",
		map[string]any{"account": "agy", "model": "m", "apply_immediately": true}))
	all := strings.Join(out.Warnings, "\n")
	if !strings.Contains(all, "agent w1 is stopped") || !strings.Contains(all, "agent w2 is stopped") {
		t.Errorf("warnings = %v", out.Warnings)
	}
}

// Cluster mode, no nexus_vm_id: a harness change needs no new image when the
// running image serves adjutant-acp, but an unserved runtime is still refused.
func TestREST_HarnessSwitchInPlaceWithoutVM(t *testing.T) {
	e := newAccountSharesEnv(t)
	e.hostDeployed([]string{"adjutant-acp"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "agy", "kind": "agy-acp", "credential_ref": "agy"})
	if v := e.runtimeView("w1"); v.RuntimeSwitchable {
		t.Error("runtime_switchable = true without a VM")
	}
	if got := e.saveAccount("w1", "agy"); got.PendingReason != "" || got.ReplacementQueued ||
		strings.Contains(strings.Join(got.Warnings, " "), "harness") {
		t.Errorf("staged harness change = %+v", got)
	}
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "claude", "model": "m", "apply_immediately": true})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true})
}
