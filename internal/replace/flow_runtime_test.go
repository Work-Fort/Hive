// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flowruntime"
)

// fakeFlow is Flow's local agent runtime: it answers every request with code
// and body and records what Hive sent.
type fakeFlow struct {
	code   int
	header map[string]string
	body   string
	paths  []string
	starts []map[string]any
	raw    []string
}

func (f *fakeFlow) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	raw, _ := io.ReadAll(r.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	f.raw = append(f.raw, string(raw))
	f.starts = append(f.starts, m)
	for k, v := range f.header {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.code)
	_, _ = w.Write([]byte(f.body))
}

// flowEnv is a wake env whose Service wakes through the fake Flow runtime.
func flowEnv(t *testing.T, f *fakeFlow) *wakeEnv {
	t.Helper()
	e := newWakeEnv(t)
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := flowruntime.New(flowruntime.Config{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Runtime = FlowRuntime{Client: c}
	return e
}

func TestFlowRuntime_StatusMapping(t *testing.T) {
	cases := []struct {
		name      string
		code      int
		header    map[string]string
		body      string
		status    string // wake status of a result
		errStatus string // wake status of a refusal
		retry     int
	}{
		{name: "started", code: 202, body: `{"status":"started"}`, status: WakeWaking},
		{name: "already running", code: 200, body: `{"status":"already_running"}`, status: WakeAlreadyRunning},
		{name: "capacity with retry", code: 503, body: `{"status":"capacity_exceeded","retry_after_seconds":42}`, errStatus: WakeCapacityExceeded, retry: 42},
		{name: "capacity with header", code: 503, header: map[string]string{"Retry-After": "17"}, body: `{"status":"capacity_exceeded"}`, errStatus: WakeCapacityExceeded, retry: 17},
		{name: "capacity default", code: 503, body: `{"status":"capacity_exceeded"}`, errStatus: WakeCapacityExceeded, retry: DefaultRetryAfterSec},
		{name: "not wakeable", code: 422, body: `{"status":"not_wakeable","error":"no image"}`, errStatus: WakeNotWakeable},
		{name: "cluster mode", code: 404, body: `{"detail":"Not Found"}`, errStatus: WakeRuntimeUnavailable},
		{name: "forbidden", code: 403, body: `{"detail":"forbidden"}`, errStatus: WakeRuntimeUnavailable},
		{name: "server error", code: 500, body: `oops`, errStatus: WakeRuntimeUnavailable},
		{name: "unknown status", code: 200, body: `{"status":"maybe"}`, errStatus: WakeRuntimeUnavailable},
		{name: "started on an error code", code: 500, body: `{"status":"started"}`, errStatus: WakeRuntimeUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeFlow{code: c.code, header: c.header, body: c.body}
			e := flowEnv(t, f)
			res, err := e.wake()
			if c.status != "" {
				if err != nil || res.Status != c.status || res.AgentID != "dev" || res.Recreated || res.NexusVMID != "" {
					t.Fatalf("wake = %+v, %v", res, err)
				}
			} else {
				we := e.refused(err, c.errStatus)
				if we.RetryAfterSec != c.retry {
					t.Errorf("retry = %d, want %d", we.RetryAfterSec, c.retry)
				}
			}
			if len(f.paths) != 1 || f.paths[0] != "POST /v1/runtime/agents/dev/start" {
				t.Errorf("flow calls = %v", f.paths)
			}
			// Nexus is never asked.
			e.calls()
			if !strings.Contains(e.logs.String(), "agent.wake") {
				t.Errorf("no audit log: %s", e.logs)
			}
		})
	}
}

func TestFlowRuntime_TransportError(t *testing.T) {
	e := newWakeEnv(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, err := flowruntime.New(flowruntime.Config{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Runtime = FlowRuntime{Client: c}
	_, err = e.wake()
	we := e.refused(err, WakeRuntimeUnavailable)
	if strings.Contains(we.Error(), url) {
		t.Errorf("error names the URL: %v", we)
	}
	e.calls()
}

func TestFlowRuntime_SendsWakeSpecWithoutSecrets(t *testing.T) {
	f := &fakeFlow{code: 202, body: `{"status":"started"}`}
	e := flowEnv(t, f)
	e.spec()
	if _, err := e.wake(); err != nil {
		t.Fatal(err)
	}
	got := f.starts[0]
	if got["agent_id"] != "dev" {
		t.Errorf("agent_id = %v", got["agent_id"])
	}
	spec, ok := got["wake_spec"].(map[string]any)
	if !ok || spec["node_url"] != "https://node-1:8377" || spec["state_drive"] != "dev-state" || spec["cores"] != float64(2) ||
		spec["env"].(map[string]any)["LOG_LEVEL"] != "info" {
		t.Errorf("wake_spec = %v", got["wake_spec"])
	}
	// The runtime env of --runtime-env holds secrets; it is never sent.
	if strings.Contains(f.raw[0], newSecret) {
		t.Errorf("start body leaks a runtime secret: %s", f.raw[0])
	}
}

// Local mode has no Nexus node: a spec without node_url goes to Flow as is.
func TestFlowRuntime_SendsWakeSpecWithoutNodeURL(t *testing.T) {
	f := &fakeFlow{code: 200, body: `{"status":"started"}`}
	e := flowEnv(t, f)
	e.spec(func(w *domain.AgentWakeSpec) { w.NodeURL, w.NodeID = "", "" })
	if _, err := e.wake(); err != nil {
		t.Fatal(err)
	}
	spec, ok := f.starts[0]["wake_spec"].(map[string]any)
	if !ok || spec["state_drive"] != "dev-state" || spec["cores"] != float64(2) {
		t.Fatalf("wake_spec = %v", f.starts[0]["wake_spec"])
	}
	if v, ok := spec["node_url"]; ok {
		t.Errorf("node_url = %v, want absent", v)
	}
}

func TestFlowRuntime_SendsDrives(t *testing.T) {
	f := &fakeFlow{code: 202, body: `{"status":"started"}`}
	e := flowEnv(t, f)
	e.spec(withDrives)
	if _, err := e.wake(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.raw[0], `"drives":[{"id":"dev-workspace"},{"id":"cache","read_only":true}]`) {
		t.Errorf("start body = %s", f.raw[0])
	}
}

func TestFlowRuntime_NoWakeSpecSendsNull(t *testing.T) {
	f := &fakeFlow{code: 202, body: `{"status":"started"}`}
	e := flowEnv(t, f)
	if _, err := e.wake(); err != nil {
		t.Fatal(err)
	}
	if v, ok := f.starts[0]["wake_spec"]; !ok || v != nil {
		t.Errorf("wake_spec = %v (present %t), want null", v, ok)
	}
}

func TestFlowRuntime_RefusalsBeforeFlow(t *testing.T) {
	f := &fakeFlow{code: 202, body: `{"status":"started"}`}
	e := flowEnv(t, f)
	ctx := context.Background()
	a, _ := e.store.GetAgent(ctx, "dev")
	sw := a.Switch
	sw.Enabled, sw.Step = false, domain.SwitchOff
	if err := e.store.UpdateAgentSwitch(ctx, "dev", &sw); err != nil {
		t.Fatal(err)
	}
	_, err := e.wake()
	e.refused(err, WakeDisabled)
	if len(f.paths) != 0 {
		t.Errorf("flow asked for a switched-off agent: %v", f.paths)
	}
}

func TestFlowRuntime_Stop(t *testing.T) {
	for _, c := range []struct {
		code int
		ok   bool
	}{{200, true}, {202, true}, {404, false}, {500, false}} {
		f := &fakeFlow{code: c.code, body: `{"status":"stopped"}`}
		e := flowEnv(t, f)
		a, _ := e.store.GetAgent(context.Background(), "dev")
		_, err := e.svc.Runtime.Stop(context.Background(), a)
		if (err == nil) != c.ok {
			t.Errorf("HTTP %d: stop = %v", c.code, err)
		}
		if len(f.paths) != 1 || f.paths[0] != "POST /v1/runtime/agents/dev/stop" || f.starts[0]["agent_id"] != "dev" {
			t.Errorf("HTTP %d: flow calls = %v %v", c.code, f.paths, f.starts)
		}
	}
}
