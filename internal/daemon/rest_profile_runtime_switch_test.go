// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

type runtimeSwitchView struct {
	imageChangeAnswer
	RuntimeSwitchable bool     `json:"runtime_switchable"`
	ServedRuntimes    []string `json:"served_runtimes"`
	Effective         *struct {
		Runtime                  string `json:"runtime"`
		RestartRequestedRevision int64  `json:"restart_requested_revision"`
	} `json:"effective"`
}

// hostDeployed turns w1 into an agent that runs on a host of its own (no
// nexus_vm_id) and reported running adjutant-acp, serving runtimes (nil: an
// older runner that lists none).
func (e *accountSharesEnv) hostDeployed(runtimes []string) {
	e.t.Helper()
	ctx := context.Background()
	a, err := e.store.GetAgent(ctx, "w1")
	if err != nil {
		e.t.Fatal(err)
	}
	a.NexusVMID = ""
	if err := e.store.UpdateAgent(ctx, a); err != nil {
		e.t.Fatal(err)
	}
	if err := e.store.RecordAppliedProfile(ctx, &domain.AppliedProfile{
		AgentID: "w1", Revision: 1, Runtime: "adjutant-acp", Harness: "claude", Model: "m", Runtimes: runtimes,
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *accountSharesEnv) runtimeView(id string) runtimeSwitchView {
	e.t.Helper()
	var v runtimeSwitchView
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+id+"/profile", "root-tok", nil), &v); err != nil {
		e.t.Fatal(err)
	}
	return v
}

// An agent with a VM of its own can switch to any runtime.
func TestREST_RuntimeSwitchableWithVM(t *testing.T) {
	e := newAccountSharesEnv(t)
	if v := e.runtimeView("w1"); !v.RuntimeSwitchable {
		t.Errorf("view = %+v", v)
	}
}

// The case of #infrastructure#6719: an agent on a host of its own whose image
// serves only adjutant-acp. A plain save warns, naming the host limit, instead
// of advising a restart that cannot help; apply_immediately is refused.
func TestREST_RuntimeChangeOnUnswitchableAgent(t *testing.T) {
	e := newAccountSharesEnv(t)
	e.hostDeployed(nil)
	ctx := context.Background()

	v := e.runtimeView("w1")
	if v.RuntimeSwitchable || !slices.Equal(v.ServedRuntimes, []string{"adjutant-acp"}) {
		t.Fatalf("view = %+v", v)
	}
	restartBefore := v.Effective.RestartRequestedRevision

	raw := e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true})
	for _, want := range []string{"runtime changes from adjutant-acp to adjutant-native", "no nexus_vm_id", "serves only adjutant-acp"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("422 lacks %q: %s", want, raw)
		}
	}
	if e.account("w1") != "claude" {
		t.Errorf("refused change was saved: %s", e.account("w1"))
	}
	if v := e.runtimeView("w1"); v.Effective.RestartRequestedRevision != restartBefore {
		t.Errorf("restart requested by a refused change: %d", v.Effective.RestartRequestedRevision)
	}
	// DELETE with apply_immediately to a team default on another runtime is
	// refused the same way.
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", "root-tok", map[string]any{"account": "chatgpt", "model": "m"})
	e.expect(http.StatusUnprocessableEntity, http.MethodDelete, "/v1/agents/w1/profile?apply_immediately=true", "root-tok", nil)
	if e.account("w1") != "claude" {
		t.Errorf("refused delete removed the profile")
	}

	got := e.saveAccount("w1", "chatgpt")
	if got.ReplacementQueued || got.PendingReason != "" || len(got.Warnings) != 1 ||
		!strings.Contains(got.Warnings[0], "has no VM of its own") || !strings.Contains(got.Warnings[0], "serves only adjutant-acp") ||
		strings.Contains(got.Warnings[0], "Apply immediately") {
		t.Errorf("save = %+v", got)
	}
	if open, _ := e.store.ListOpenReplacements(ctx); len(open) != 0 {
		t.Errorf("open = %d", len(open))
	}
}

// An agent whose image serves both runtimes can switch without a replacement.
func TestREST_RuntimeChangeOnServedRuntime(t *testing.T) {
	e := newAccountSharesEnv(t)
	e.hostDeployed([]string{"adjutant-acp", "adjutant-native"})
	v := e.runtimeView("w1")
	if v.RuntimeSwitchable || !slices.Equal(v.ServedRuntimes, []string{"adjutant-acp", "adjutant-native"}) {
		t.Fatalf("view = %+v", v)
	}
	raw := e.expect(http.StatusOK, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true})
	var got runtimeSwitchView
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Effective == nil || got.Effective.Runtime != "adjutant-native" || got.Effective.RestartRequestedRevision == 0 {
		t.Errorf("save = %s", raw)
	}
}

// GET /v1/agent-profiles, which Hive's own profile editor reads, carries the
// same runtime_switchable and served_runtimes as GET /v1/agents/{id}/profile.
func TestREST_AgentProfileListRuntimeSwitch(t *testing.T) {
	e := newAccountSharesEnv(t)
	list := func() map[string]runtimeSwitchView {
		var rows []struct {
			AgentID string `json:"agent_id"`
			runtimeSwitchView
		}
		if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agent-profiles", "root-tok", nil), &rows); err != nil {
			t.Fatal(err)
		}
		out := map[string]runtimeSwitchView{}
		for _, r := range rows {
			out[r.AgentID] = r.runtimeSwitchView
		}
		return out
	}
	if v, ok := list()["w1"]; !ok || !v.RuntimeSwitchable {
		t.Errorf("w1 with a VM = %+v (listed %v)", v, ok)
	}
	e.hostDeployed([]string{"adjutant-acp", "adjutant-native"})
	v := list()["w1"]
	if v.RuntimeSwitchable || !slices.Equal(v.ServedRuntimes, []string{"adjutant-acp", "adjutant-native"}) {
		t.Errorf("w1 on a host = %+v", v)
	}
	if one := e.runtimeView("w1"); one.RuntimeSwitchable != v.RuntimeSwitchable || !slices.Equal(one.ServedRuntimes, v.ServedRuntimes) {
		t.Errorf("list %+v differs from get %+v", v, one)
	}
}
