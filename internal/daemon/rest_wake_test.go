// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/replace"
)

// wakeNode is one Nexus node with the agent's VM, for wakes.
type wakeNode struct {
	stillVM
	gone      bool
	getErr    error
	createErr error
	calls     []string
}

func (w *wakeNode) GetVM(ctx context.Context, id string) (*domain.VM, error) {
	if w.getErr != nil {
		return nil, w.getErr
	}
	if w.gone && id == w.vm.ID {
		return nil, domain.ErrVMNotFound
	}
	return w.stillVM.GetVM(ctx, id)
}

func (w *wakeNode) Start(_ context.Context, id string) error {
	w.calls = append(w.calls, "start "+id)
	if id == w.vm.ID {
		w.vm.State = domain.VMStateRunning
	}
	return nil
}

func (w *wakeNode) PatchEnv(_ context.Context, id string, set map[string]string, _ []string) error {
	w.calls = append(w.calls, "patch-env "+id)
	if id == w.vm.ID {
		w.vm.Env = maps.Clone(w.vm.Env)
		maps.Copy(w.vm.Env, set)
	}
	return nil
}

func (w *wakeNode) HasImage(context.Context, string, string) (bool, error) { return true, nil }

func (w *wakeNode) CreateVM(_ context.Context, req domain.CreateVMRequest) (*domain.VM, error) {
	w.calls = append(w.calls, "create "+req.Name)
	if w.createErr != nil {
		return nil, w.createErr
	}
	return &domain.VM{ID: "vm-new", Name: req.Name, State: "created", Image: req.Image, Env: req.Env}, nil
}

func (w *wakeNode) AttachDrive(_ context.Context, d, vm string, _ bool) error {
	w.calls = append(w.calls, "attach "+d+" "+vm)
	return nil
}

func (w *wakeNode) DetachDrive(_ context.Context, d, vm string) error {
	w.calls = append(w.calls, "detach "+d+" "+vm)
	return nil
}

func (w *wakeNode) DeleteVM(_ context.Context, id string) error {
	w.calls = append(w.calls, "delete "+id)
	return nil
}

func newWakeRESTEnv(t *testing.T) (*replaceEnv, *wakeNode) {
	t.Helper()
	e := newReplaceEnv(t)
	n := &wakeNode{stillVM: *e.nexus}
	n.vm.Image = "img:v1"
	e.svc.VMs = n
	e.svc.Node = func(string) (replace.WakeVMs, error) { return n, nil }
	e.tokens["flow-tok"] = hiveauth.Identity{Subject: "flow", Username: "flow", AuthMethod: "mtls"}
	e.grant("flow", "*", "agent:wake")
	return e, n
}

// wakeBody checks the status and the exact keys of a wake answer.
func wakeBody(t *testing.T, raw []byte, status string, keys ...string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	delete(m, "$schema") // Huma's schema link
	if m["status"] != status {
		t.Errorf("status = %v, want %s (%s)", m["status"], status, raw)
	}
	got := slices.Sorted(maps.Keys(m))
	want := slices.Sorted(slices.Values(append(keys, "status")))
	if !slices.Equal(got, want) {
		t.Errorf("keys = %v, want %v (%s)", got, want, raw)
	}
	return m
}

func TestREST_WakeAgent(t *testing.T) {
	e, n := newWakeRESTEnv(t)
	path := "/v1/agents/" + e.agentA.ID + "/wake"
	errKeys := []string{"error"}

	// agent:wake or agent:manage, on the agent's team.
	for _, tok := range []string{"agent-tok", "reader-tok", "lead-tok"} {
		wakeBody(t, e.expect(http.StatusForbidden, http.MethodPost, path, tok, nil), "forbidden", errKeys...)
	}
	wakeBody(t, e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents/nope/wake", "agent-tok", nil), "forbidden", errKeys...)
	wakeBody(t, e.expect(http.StatusNotFound, http.MethodPost, "/v1/agents/nope/wake", "flow-tok", nil), "not_wakeable", errKeys...)

	okKeys := []string{"agent_id", "nexus_vm_id", "recreated"}
	m := wakeBody(t, e.expect(http.StatusOK, http.MethodPost, path, "flow-tok", map[string]any{"reason": "mention", "channel": "hive", "message_id": "42"}),
		"already_running", okKeys...)
	if m["recreated"] != false || m["nexus_vm_id"] != "vm1" || m["agent_id"] != e.agentA.ID {
		t.Errorf("answer = %v", m)
	}
	wakeBody(t, e.expect(http.StatusOK, http.MethodPost, path, "carol-tok", nil), "already_running", okKeys...)

	n.vm.State, n.vm.ExitReason = "stopped", "stopped"
	m = wakeBody(t, e.expect(http.StatusAccepted, http.MethodPost, path, "flow-tok", nil), "waking", okKeys...)
	// The VM lacked FLOW_HOLD_TARGET, so the wake adds it.
	if m["recreated"] != false || !slices.Equal(n.calls, []string{"patch-env vm1", "start vm1"}) ||
		n.vm.Env[replace.FlowHoldTargetEnv] != "agent:"+e.agentA.ID {
		t.Errorf("answer = %v, calls = %v", m, n.calls)
	}

	ctx := context.Background()
	if _, err := e.store.AcquireReplacementLock(ctx, e.agentA.ID, "rollout", "", time.Minute); err != nil {
		t.Fatal(err)
	}
	wakeBody(t, e.expect(http.StatusConflict, http.MethodPost, path, "flow-tok", nil), "locked", errKeys...)
	if err := e.store.ReleaseReplacementLock(ctx, e.agentA.ID, "rollout", false); err != nil {
		t.Fatal(err)
	}

	n.getErr = &nexus.APIError{Op: "get VM", Status: http.StatusInternalServerError}
	wakeBody(t, e.expect(http.StatusBadGateway, http.MethodPost, path, "flow-tok", nil), "nexus_unavailable", errKeys...)
	n.getErr = nil

	n.gone = true
	wakeBody(t, e.expect(http.StatusUnprocessableEntity, http.MethodPost, path, "flow-tok", nil), "not_wakeable", errKeys...)

	a, _ := e.store.GetAgent(ctx, e.agentA.ID)
	sw := a.Switch
	sw.Enabled, sw.Step = false, domain.SwitchOff
	if err := e.store.UpdateAgentSwitch(ctx, a.ID, &sw); err != nil {
		t.Fatal(err)
	}
	wakeBody(t, e.expect(http.StatusConflict, http.MethodPost, path, "flow-tok", nil), "disabled", errKeys...)
}

func TestREST_WakeSpecAndRecreate(t *testing.T) {
	e, n := newWakeRESTEnv(t)
	base := "/v1/agents/" + e.agentA.ID
	spec := map[string]any{
		"node_url": "https://node-1:8377", "node_id": "node-1", "cores": 2, "memory_gib": 4,
		"state_drive": "alpha-state", "secrets_drive": "alpha-secrets", "env": map[string]string{"LOG_LEVEL": "info"},
		"drives": []map[string]any{{"id": "alpha-workspace"}, {"id": "cache", "read_only": true}},
	}

	e.expect(http.StatusNotFound, http.MethodGet, base+"/wake-spec", "flow-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, base+"/wake-spec", "agent-tok", nil)
	for _, tok := range []string{"flow-tok", "lead-tok", "reader-tok", "agent-tok"} {
		e.expect(http.StatusForbidden, http.MethodPut, base+"/wake-spec", tok, spec)
		e.expect(http.StatusForbidden, http.MethodDelete, base+"/wake-spec", tok, nil)
	}
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/nope/wake-spec", "agent-tok", spec)
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/nope/wake-spec", "carol-tok", spec)
	e.expect(http.StatusNotFound, http.MethodPut, "/v1/agents/nope/wake-spec", "root-tok", spec)

	for _, bad := range []map[string]any{
		{"node_url": "https://node-1", "cores": 0, "memory_gib": 4},
		{"node_url": "https://u:p@node-1", "cores": 1, "memory_gib": 4},
		{"node_url": "https://node-1", "cores": 1, "memory_gib": 4, "tags": []string{"agent", "do-not-reap"}},
		{"node_url": "https://node-1", "cores": 1, "memory_gib": 4, "tags": []string{"dev"}},
		{"node_url": "https://node-1", "cores": 1, "memory_gib": 4, "env": map[string]string{"BAD KEY": "hunter22"}},
		{"cores": 1, "memory_gib": 4, "drives": []map[string]any{{"id": "ws"}, {"id": "ws"}}},
		{"cores": 1, "memory_gib": 4, "state_drive": "st", "drives": []map[string]any{{"id": "st"}}},
		{"cores": 1, "memory_gib": 4, "drives": []map[string]any{{"id": "a/b"}}},
		{"cores": 1, "memory_gib": 4, "drives": []map[string]any{{"id": "1"}, {"id": "2"}, {"id": "3"}, {"id": "4"}, {"id": "5"}, {"id": "6"}, {"id": "7"}, {"id": "8"}, {"id": "9"}}},
	} {
		if raw := string(e.expect(http.StatusUnprocessableEntity, http.MethodPut, base+"/wake-spec", "carol-tok", bad)); strings.Contains(raw, "hunter22") {
			t.Errorf("error echoes an env value: %s", raw)
		}
	}

	// Local mode has no Nexus node: a spec without node_url is accepted.
	local := decodeJSON[wakeSpecResponse](t, e.expect(http.StatusOK, http.MethodPut, base+"/wake-spec", "carol-tok",
		map[string]any{"cores": 1, "memory_gib": 2}))
	if local.NodeURL != "" || local.Cores != 1 || local.Drives == nil || len(local.Drives) != 0 {
		t.Errorf("spec without node_url = %+v", local)
	}

	got := decodeJSON[wakeSpecResponse](t, e.expect(http.StatusOK, http.MethodPut, base+"/wake-spec", "carol-tok", spec))
	if got.NodeURL != "https://node-1:8377" || !got.SecretsDriveReadOnly || !slices.Equal(got.Tags, []string{"agent"}) ||
		got.StoppedTTLSec != 600 || got.UpdatedBy != "carol" || got.Env["LOG_LEVEL"] != "info" {
		t.Errorf("spec = %+v", got)
	}
	for _, tok := range []string{"reader-tok", "flow-tok", "carol-tok"} {
		got = decodeJSON[wakeSpecResponse](t, e.expect(http.StatusOK, http.MethodGet, base+"/wake-spec", tok, nil))
		if got.Cores != 2 || got.StateDrive != "alpha-state" ||
			!slices.Equal(got.Drives, []domain.WakeDrive{{ID: "alpha-workspace"}, {ID: "cache", ReadOnly: true}}) {
			t.Errorf("spec as %s = %+v", tok, got)
		}
	}

	// A verified image to recreate the reaped VM on.
	if err := e.store.UpsertAgentVerifiedState(context.Background(), &domain.AgentVerifiedState{
		AgentID: e.agentA.ID, VerifiedImage: "img:v1", LastManagedImage: "img:v1", VerifiedSource: "external",
	}); err != nil {
		t.Fatal(err)
	}
	n.gone = true
	m := wakeBody(t, e.expect(http.StatusAccepted, http.MethodPost, base+"/wake", "flow-tok", nil), "waking", "agent_id", "nexus_vm_id", "recreated")
	if m["recreated"] != true || m["nexus_vm_id"] != "vm-new" {
		t.Errorf("answer = %v", m)
	}
	if want := []string{"create " + e.agentA.ID, "attach alpha-state vm-new", "attach alpha-secrets vm-new",
		"attach alpha-workspace vm-new", "attach cache vm-new", "start vm-new"}; !slices.Equal(n.calls, want) {
		t.Errorf("calls = %v", n.calls)
	}
	if a, _ := e.store.GetAgent(context.Background(), e.agentA.ID); a.NexusVMID != "vm-new" {
		t.Errorf("nexus_vm_id = %q", a.NexusVMID)
	}

	e.expect(http.StatusNoContent, http.MethodDelete, base+"/wake-spec", "carol-tok", nil)
	e.expect(http.StatusNotFound, http.MethodDelete, base+"/wake-spec", "carol-tok", nil)
	e.expect(http.StatusNotFound, http.MethodGet, base+"/wake-spec", "carol-tok", nil)
}

func TestREST_WakeCapacityExceeded(t *testing.T) {
	e, n := newWakeRESTEnv(t)
	base := "/v1/agents/" + e.agentA.ID
	e.expect(http.StatusOK, http.MethodPut, base+"/wake-spec", "carol-tok", map[string]any{"node_url": "https://node-1:8377", "cores": 1, "memory_gib": 1})
	if err := e.store.UpsertAgentVerifiedState(context.Background(), &domain.AgentVerifiedState{
		AgentID: e.agentA.ID, VerifiedImage: "img:v1", VerifiedSource: "external",
	}); err != nil {
		t.Fatal(err)
	}
	n.gone = true
	for _, tc := range []struct {
		err    error
		status int
		body   string
		retry  string
	}{
		{&nexus.APIError{Op: "create VM", Status: 403, Detail: "vm count quota exceeded (3 > 2): forbidden"}, 503, "capacity_exceeded", "60"},
		{&nexus.APIError{Op: "create VM", Status: 429, RetryAfter: 30}, 503, "capacity_exceeded", "30"},
		{&nexus.APIError{Op: "create VM", Status: 403, Detail: "principal lacks vm:launch"}, 502, "nexus_unavailable", ""},
	} {
		n.createErr = tc.err
		r := httptest.NewRequest(http.MethodPost, base+"/wake", bytes.NewReader(nil))
		r.Header.Set("Authorization", "Bearer flow-tok")
		rr := httptest.NewRecorder()
		e.srv.Handler.ServeHTTP(rr, r)
		if rr.Code != tc.status || rr.Header().Get("Retry-After") != tc.retry {
			t.Errorf("%v: %d Retry-After=%q (%s)", tc.err, rr.Code, rr.Header().Get("Retry-After"), rr.Body)
		}
		keys := []string{"error"}
		if tc.retry != "" {
			keys = append(keys, "retry_after_seconds")
		}
		m := wakeBody(t, rr.Body.Bytes(), tc.body, keys...)
		if tc.retry != "" && m["retry_after_seconds"] != mustFloat(tc.retry) {
			t.Errorf("retry_after_seconds = %v", m["retry_after_seconds"])
		}
	}
}

func mustFloat(s string) float64 {
	var f float64
	_ = json.Unmarshal([]byte(s), &f)
	return f
}

func TestWakeErrorOut_RuntimeUnavailable(t *testing.T) {
	out := wakeErrorOut(&replace.WakeError{Status: replace.WakeRuntimeUnavailable, Err: errors.New("Flow's agent runtime cannot be reached")})
	if out.Status != http.StatusBadGateway || out.Body.Status != "runtime_unavailable" || out.RetryAfter != "" {
		t.Errorf("runtime_unavailable = %d %+v", out.Status, out.Body)
	}
	// Unknown statuses stay nexus_unavailable, as before.
	out = wakeErrorOut(&replace.WakeError{Status: "something", Err: errors.New("x")})
	if out.Status != http.StatusBadGateway || out.Body.Status != "nexus_unavailable" {
		t.Errorf("unknown = %d %+v", out.Status, out.Body)
	}
}

func TestWakeErrorOut_Holds(t *testing.T) {
	out := wakeErrorOut(&replace.WakeError{Status: replace.WakeHeld, HoldCheck: replace.HoldCheckHeld, HoldID: "hld_1", Err: errors.New("held by Flow hold hld_1")})
	if out.Status != http.StatusConflict || out.Body.Status != replace.WakeHeld || out.Body.HoldCheck != "held" || out.Body.HoldID != "hld_1" {
		t.Errorf("held = %d %+v", out.Status, out.Body)
	}
	out = wakeErrorOut(&replace.WakeError{Status: replace.WakeHoldUnavailable, HoldCheck: replace.HoldCheckUnavailable, Err: errors.New("the Flow hold lookup is unavailable")})
	if out.Status != http.StatusServiceUnavailable || out.Body.Status != replace.WakeHoldUnavailable || out.Body.HoldCheck != "unavailable" || out.Body.HoldID != "" {
		t.Errorf("unavailable = %d %+v", out.Status, out.Body)
	}
}

func TestREST_WakeSpecAllowRoot(t *testing.T) {
	e, _ := newWakeRESTEnv(t)
	base := "/v1/agents/" + e.agentA.ID

	for _, bad := range []map[string]any{
		{"cores": 1, "memory_gib": 1, "allow_root": true},
		{"cores": 1, "memory_gib": 1, "allow_root_reason": "why"},
		{"cores": 1, "memory_gib": 1, "allow_root": true, "allow_root_reason": "one\ntwo"},
		{"cores": 1, "memory_gib": 1, "allow_root": true, "allow_root_reason": strings.Repeat("x", domain.MaxAllowRootReason+1)},
		{"cores": 1, "memory_gib": 1, "allow_root": "yes", "allow_root_reason": "why"},
	} {
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, base+"/wake-spec", "carol-tok", bad)
	}

	// Without allow_root the answer leaves both out.
	raw := string(e.expect(http.StatusOK, http.MethodPut, base+"/wake-spec", "carol-tok", map[string]any{"cores": 1, "memory_gib": 1}))
	if strings.Contains(raw, "allow_root") {
		t.Errorf("answer without allow_root = %s", raw)
	}

	for name, body := range map[string]map[string]any{
		"snake_case": {"cores": 1, "memory_gib": 1, "allow_root": true, "allow_root_reason": " adjutant starts as root "},
		"camelCase":  {"cores": 1, "memory_gib": 1, "allowRoot": true, "allowRootReason": "adjutant starts as root"},
	} {
		got := decodeJSON[wakeSpecResponse](t, e.expect(http.StatusOK, http.MethodPut, base+"/wake-spec", "carol-tok", body))
		if !got.AllowRoot || got.AllowRootReason != "adjutant starts as root" {
			t.Errorf("%s: put = %+v", name, got)
		}
		got = decodeJSON[wakeSpecResponse](t, e.expect(http.StatusOK, http.MethodGet, base+"/wake-spec", "carol-tok", nil))
		if !got.AllowRoot || got.AllowRootReason != "adjutant starts as root" {
			t.Errorf("%s: get = %+v", name, got)
		}
	}
}
