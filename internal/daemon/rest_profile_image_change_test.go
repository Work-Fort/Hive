// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

type imageChangeAnswer struct {
	Warnings          []string `json:"warnings"`
	ReplacementQueued bool     `json:"replacement_queued"`
	PendingReason     string   `json:"pending_reason"`
}

type replacementsAnswer struct {
	Replacements []struct {
		State string `json:"state"`
		Error string `json:"error"`
	} `json:"replacements"`
}

func (e *accountSharesEnv) saveAccount(id, account string) imageChangeAnswer {
	e.t.Helper()
	var out imageChangeAnswer
	raw := e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+id+"/profile", "root-tok", map[string]any{"account": account, "model": "m"})
	if err := json.Unmarshal(raw, &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *accountSharesEnv) latestReplacement(id string) (state, msg string) {
	e.t.Helper()
	var out replacementsAnswer
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+id+"/replacements", "root-tok", nil), &out); err != nil {
		e.t.Fatal(err)
	}
	if len(out.Replacements) == 0 {
		return "", ""
	}
	return out.Replacements[0].State, out.Replacements[0].Error
}

// Moving an awake agent from Claude (adjutant-acp) to ChatGPT
// (adjutant-native) with a plain save, without apply_immediately, replaces it
// by itself: nobody runs a command.
func TestREST_RuntimeChangeReplacesAwakeAgent(t *testing.T) {
	e := newAccountSharesEnv(t)
	got := e.saveAccount("w1", "chatgpt")
	if !got.ReplacementQueued || got.PendingReason != "" || len(got.Warnings) != 0 {
		t.Fatalf("save = %+v", got)
	}
	e.svc.RunPending(context.Background())
	if state, msg := e.latestReplacement("w1"); state != "applied" {
		t.Fatalf("replacement = %s %s", state, msg)
	}
	e.wantShares("w1", "models", "workfort-auth/chatgpt")
	if e.nexus.vms["vm-w1"].State != domain.VMStateRunning {
		t.Errorf("vm state = %s", e.nexus.vms["vm-w1"].State)
	}
	// A same-runtime change queues nothing more: the agent picks it up at its
	// next turn.
	if got := e.saveAccount("w1", "chatgpt"); got.ReplacementQueued {
		t.Errorf("same runtime = %+v", got)
	}
	if open, _ := e.store.ListOpenReplacements(context.Background()); len(open) != 0 {
		t.Errorf("open = %d", len(open))
	}
}

// A deliberately stopped (sleeping) agent is switched while it sleeps: its VM
// is changed but not started, and the change is unverified until it wakes.
func TestREST_RuntimeChangeSwitchesSleepingAgent(t *testing.T) {
	e := newAccountSharesEnv(t)
	vm := e.nexus.vms["vm-w1"]
	vm.State, vm.ExitReason = domain.VMStateStopped, "stopped"
	if got := e.saveAccount("w1", "chatgpt"); !got.ReplacementQueued {
		t.Fatalf("save = %+v", got)
	}
	e.svc.RunPending(context.Background())
	state, msg := e.latestReplacement("w1")
	if state != "applied" || msg == "" {
		t.Fatalf("replacement = %s %q", state, msg)
	}
	if vm.State != domain.VMStateStopped {
		t.Errorf("the sleeping agent was woken: %s", vm.State)
	}
	e.wantShares("w1", "models", "workfort-auth/chatgpt")
}

// When the replacement cannot be done, the saved profile stays as pending with
// the replacement's reason, and saving again retries.
func TestREST_RuntimeChangeFailureStaysPending(t *testing.T) {
	e := newAccountSharesEnv(t)
	e.nexus.forbidden = true
	if got := e.saveAccount("w1", "chatgpt"); !got.ReplacementQueued {
		t.Fatalf("save = %+v", got)
	}
	e.svc.RunPending(context.Background())
	if state, msg := e.latestReplacement("w1"); state != "failed" || msg == "" {
		t.Fatalf("replacement = %s %q", state, msg)
	}
	if e.account("w1") != "chatgpt" {
		t.Errorf("profile rolled back to %s; it should stay saved and pending", e.account("w1"))
	}
	e.wantShares("w1", "models", "workfort-auth/claude")

	e.nexus.forbidden = false
	if got := e.saveAccount("w1", "chatgpt"); !got.ReplacementQueued {
		t.Fatalf("retry = %+v", got)
	}
	e.svc.RunPending(context.Background())
	if state, msg := e.latestReplacement("w1"); state != "applied" {
		t.Fatalf("retry replacement = %s %q", state, msg)
	}
	e.wantShares("w1", "models", "workfort-auth/chatgpt")
}

// apply_immediately keeps its own path: one replacement, not two.
func TestREST_RuntimeChangeApplyImmediatelyQueuesOnce(t *testing.T) {
	e := newAccountSharesEnv(t)
	var got imageChangeAnswer
	raw := e.expect(http.StatusOK, http.MethodPut, "/v1/agents/w1/profile", "root-tok",
		map[string]any{"account": "chatgpt", "model": "m", "apply_immediately": true})
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.ReplacementQueued {
		t.Errorf("apply_immediately reported an automatic replacement: %s", raw)
	}
	var all replacementsAnswer
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/w1/replacements", "root-tok", nil), &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Replacements) != 1 {
		t.Errorf("replacements = %+v", all.Replacements)
	}
}

// An agent without a VM of its own is not replaced: the change waits for its
// next start, and the answer says so.
func TestREST_RuntimeChangeWithoutVMIsPending(t *testing.T) {
	e := newAccountSharesEnv(t)
	ctx := context.Background()
	a, err := e.store.GetAgent(ctx, "w1")
	if err != nil {
		t.Fatal(err)
	}
	a.NexusVMID = ""
	if err := e.store.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	got := e.saveAccount("w1", "chatgpt")
	if got.ReplacementQueued || got.PendingReason == "" || len(got.Warnings) != 1 {
		t.Errorf("save = %+v", got)
	}
	if open, _ := e.store.ListOpenReplacements(ctx); len(open) != 0 {
		t.Errorf("open = %d", len(open))
	}
}
