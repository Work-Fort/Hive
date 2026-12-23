// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
)

// stubNexus serves one VM whose agent is idle as soon as it is asked to drain.
type stubNexus struct {
	*httptest.Server
	mu       sync.Mutex
	state    string
	image    string
	drained  bool
	revision int
	grace    int      // of the last stop
	busy     bool     // a requested drain does not complete
	ttl      int      // stopped_ttl_sec
	bootErr  string   // reported by images other than the first
	calls    []string // changes and commands, without repeated status reads
	env      map[string]string
	authRefs []string // credential refs Adjutant reports as mounted; nil leaves auth_refs out
}

const stubOldImage, stubNewImage = "localhost/old:1", "localhost/new:1"

func newStubNexus(t *testing.T) *stubNexus {
	s := &stubNexus{state: "running", image: stubOldImage, env: map[string]string{"ADJUTANT_AGENT_NAME": "dev"}, authRefs: []string{"work"}}
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux := http.NewServeMux()
	handle := func(pattern string, fn func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			defer s.mu.Unlock()
			fn(w, r)
		})
	}
	call := func(c string) {
		if len(s.calls) == 0 || s.calls[len(s.calls)-1] != c {
			s.calls = append(s.calls, c)
		}
	}
	handle("GET /v1/peers", func(w http.ResponseWriter, _ *http.Request) { reply(w, map[string]any{"self": "n1"}) })
	handle("GET /v1/images", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"images": []map[string]any{{"ref": stubOldImage}, {"ref": stubNewImage}}})
	})
	handle("GET /v1/vms/vm1", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"id": "vm1", "node_id": "n1", "name": "other-name", "state": s.state, "image": s.image, "stopped_ttl_sec": s.ttl, "tags": []string{"agent"}, "env": s.env})
	})
	handle("PATCH /v1/vms/vm1/env", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Set   map[string]string `json:"set"`
			Unset []string          `json:"unset"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		env := maps.Clone(s.env)
		maps.Copy(env, in.Set)
		for _, k := range in.Unset {
			delete(env, k)
		}
		s.env = env
		reply(w, map[string]any{"id": "vm1"})
	})
	handle("POST /v1/vms/vm1/exec", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Cmd []string `json:"cmd"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		cmd, out := strings.Join(in.Cmd, " "), ""
		call(cmd)
		switch cmd {
		case "adjutant drain":
			s.drained = true
		case "adjutant drain --cancel":
			s.drained = false
		case "adjutant drain --status --json":
			st := map[string]any{"state": "running", "ready": true, "profile_revision": s.revision}
			// Like the generated adjutant.v1.DrainStatus, an empty list is left out.
			if len(s.authRefs) > 0 {
				st["auth_refs"] = s.authRefs
			}
			if s.drained {
				st["state"] = "drained"
				if s.busy {
					st["state"] = "draining"
				}
			}
			if s.bootErr != "" && s.image != stubOldImage {
				st["ready"], st["error"] = false, s.bootErr
			}
			b, _ := json.Marshal(st)
			out = string(b)
		}
		reply(w, map[string]any{"exit_code": 0, "stdout": out})
	})
	handle("POST /v1/vms/vm1/stop", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Async    bool `json:"async"`
			GraceSec int  `json:"grace_sec"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if !in.Async {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call("stop")
		s.grace = in.GraceSec
		s.state = "stopped"
		w.WriteHeader(http.StatusAccepted)
	})
	handle("POST /v1/vms/vm1/start", func(w http.ResponseWriter, _ *http.Request) {
		call("start")
		s.state, s.drained, s.revision = "running", false, 1
		w.WriteHeader(http.StatusNoContent)
	})
	handle("PUT /v1/vms/vm1/image", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Image string `json:"image"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		call("image " + in.Image)
		s.image = in.Image
		reply(w, map[string]any{"id": "vm1"})
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *stubNexus) set(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
}

func awaitSwitch(t *testing.T, c *client.Client, agentID, step string) client.AgentSwitch {
	t.Helper()
	var last client.AgentSwitch
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		a, err := c.GetAgent(context.Background(), agentID)
		if err != nil {
			t.Fatal(err)
		}
		if last = *a.Switch; last.Step == step {
			return last
		}
	}
	t.Fatalf("switch = %+v, want step %s", last, step)
	return last
}

// adminWorkspace returns a directory where the CLI is an administrator.
func adminWorkspace(t *testing.T, h *Harness) string {
	t.Helper()
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".hive", "identities"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".hive", "config.yaml"), fmt.Appendf(nil, "url: http://127.0.0.1:%d\nidentity: admin\n", h.port), 0o600); err != nil {
		t.Fatal(err)
	}
	runHiveCLI(t, "", "", "admin", "key", "create", "--db", h.DBDSN, "--principal", "e2e-admin", "--output-file", filepath.Join(ws, ".hive", "identities", "admin"))
	return ws
}

// An agent is switched off during a turn, stopped early, and brought back on the
// profile and image that changed while it was off.
func TestAgentSwitch(t *testing.T) {
	nexus := newStubNexus(t)
	nexus.busy, nexus.ttl = true, 600
	h := newHarnessWithOpts(t, harnessOptions{ExtraArgs: []string{
		"--nexus-url", nexus.URL, "--runtime-images", `{"adjutant-acp":{"base":"` + stubNewImage + `"},"old":{"base":"` + stubOldImage + `"}}`,
	}})
	ctx := context.Background()
	team, err := h.Client.CreateTeam(ctx, "platform")
	if err != nil {
		t.Fatal(err)
	}
	a, err := h.Client.CreateAgentWithInput(ctx, client.CreateAgentInput{ID: "dev", Name: "dev", TeamID: team.ID, NexusVMID: "vm1"})
	if err != nil || a.Switch == nil || !a.Switch.Enabled || a.Switch.Step != "on" {
		t.Fatalf("agent = %+v, %v", a, err)
	}
	if _, err := h.Client.SwitchOffAgent(ctx, "dev", false); err == nil || !strings.Contains(err.Error(), "do-not-reap") {
		t.Fatalf("VM that would be deleted: err = %v", err)
	}
	nexus.set(func() { nexus.ttl = 0 })

	ws := adminWorkspace(t, h)
	if out := runHiveCLI(t, ws, "", "agents", "disable", "dev"); !strings.Contains(out, "switch=queued\tswitched_by=e2e-admin") {
		t.Errorf("agents disable = %q", out)
	}
	awaitSwitch(t, h.Client, "dev", "draining")
	if _, err := h.Client.ClaimAgent(ctx, "developer", "p", "wf", 60); err == nil {
		t.Error("the pool claimed an agent that is switched off")
	}
	runHiveCLI(t, ws, "", "agents", "disable", "dev", "--now")
	if sw := awaitSwitch(t, h.Client, "dev", "off"); sw.Enabled || sw.Error != "" {
		t.Errorf("switch = %+v", sw)
	}
	nexus.set(func() {
		if nexus.state != "stopped" || nexus.grace != 1 || slices.Contains(nexus.calls, "start") {
			t.Errorf("VM %s, grace %d, calls %q", nexus.state, nexus.grace, nexus.calls)
		}
	})

	// A change with apply_immediately waits for the next start.
	if _, err := h.Client.CreateProviderAccount(ctx, client.CreateProviderAccountRequest{Name: "work", Kind: "claude-acp", CredentialRef: "work"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Client.SetAgentProfile(ctx, "dev", client.SetProfileRequest{Account: "work", Model: "m1", ApplyImmediately: true}); err != nil {
		t.Fatal(err)
	}
	if list, err := h.Client.ListAgentReplacements(ctx, "dev"); err != nil || len(list.Replacements) != 0 {
		t.Errorf("replacements = %+v, %v", list, err)
	}
	if out := runHiveCLI(t, ws, "", "agents", "list"); !strings.Contains(out, "switch=off") {
		t.Errorf("agents list = %q", out)
	}
	runHiveCLI(t, ws, "", "agents", "enable", "dev")
	if sw := awaitSwitch(t, h.Client, "dev", "on"); !sw.Enabled || sw.Error != "" || sw.ChangedBy != "e2e-admin" {
		t.Errorf("switch = %+v", sw)
	}
	nexus.set(func() {
		if nexus.state != "running" || nexus.image != stubNewImage {
			t.Errorf("VM %s on %s, calls %q", nexus.state, nexus.image, nexus.calls)
		}
	})
}

func awaitReplacement(t *testing.T, c *client.Client, agentID string) client.AgentReplacement {
	t.Helper()
	var last client.AgentReplacement
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		list, err := c.ListAgentReplacements(context.Background(), agentID)
		if err != nil {
			t.Fatal(err)
		}
		if len(list.Replacements) > 0 {
			if last = list.Replacements[0]; last.State == "applied" || last.State == "failed" {
				return last
			}
		}
	}
	t.Fatalf("replacement did not finish: %+v", last)
	return last
}

// A profile change with apply_immediately moves the agent to the image of its
// new runtime, and a VM that does not come up is rolled back.
func TestAgentReplacement(t *testing.T) {
	for _, tc := range []struct {
		name, bootErr, wantState, wantImage string
	}{
		{"applied", "", "applied", stubNewImage},
		{"rolled back", "credential not found", "failed", stubOldImage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nexus := newStubNexus(t)
			nexus.bootErr = tc.bootErr
			h := newHarnessWithOpts(t, harnessOptions{ExtraArgs: []string{
				"--nexus-url", nexus.URL, "--runtime-images", `{"adjutant-acp":{"base":"` + stubNewImage + `"},"old":{"base":"` + stubOldImage + `"}}`,
			}})
			ctx := context.Background()
			team, err := h.Client.CreateTeam(ctx, "platform")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.Client.CreateAgentWithInput(ctx, client.CreateAgentInput{ID: "dev", Name: "dev", TeamID: team.ID, NexusVMID: "vm1"}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.Client.CreateProviderAccount(ctx, client.CreateProviderAccountRequest{Name: "work", Kind: "claude-acp", CredentialRef: "work"}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.Client.SetAgentProfile(ctx, "dev", client.SetProfileRequest{Account: "work", Model: "m1", ApplyImmediately: true}); err != nil {
				t.Fatal(err)
			}
			r := awaitReplacement(t, h.Client, "dev")
			nexus.mu.Lock()
			image, state, calls := nexus.image, nexus.state, slices.Clone(nexus.calls)
			hold, hasHold := nexus.env["FLOW_HOLD_TARGET"]
			nexus.mu.Unlock()
			// An applied replacement gives the VM its hold target; a rollback
			// restores the previous env, in which it was not set.
			if wantHold := tc.bootErr == ""; hasHold != wantHold || (wantHold && hold != "agent:dev") {
				t.Errorf("FLOW_HOLD_TARGET = %q (set %v), want set %v", hold, hasHold, wantHold)
			}
			if r.State != tc.wantState || image != tc.wantImage || state != "running" || r.TargetRevision != 1 || r.Source != "profile" {
				t.Errorf("replacement = %+v; image = %s, VM %s, calls %q", r, image, state, calls)
			}
			if !strings.Contains(r.Error, tc.bootErr) || (tc.bootErr == "") != (r.Error == "") {
				t.Errorf("error = %q", r.Error)
			}
			want := []string{"adjutant drain", "adjutant drain --status --json", "stop", "image " + stubNewImage, "start"}
			if i := slices.Index(calls, want[0]); i < 0 || len(calls) < i+len(want) || !slices.Equal(calls[i:i+len(want)], want) {
				t.Errorf("calls = %q, want %q in order", calls, want)
			}
			// The lock is free again.
			if _, err := h.Client.AcquireReplacementLock(ctx, "dev", client.ReplacementLockRequest{Holder: "rollout"}); err != nil {
				t.Errorf("acquire lock: %v", err)
			}
			if err := h.Client.ReleaseReplacementLock(ctx, "dev", "rollout", false); err != nil {
				t.Errorf("release lock: %v", err)
			}

			ws := adminWorkspace(t, h)
			if out := runHiveCLI(t, ws, "", "agents", "replacements", "dev"); !strings.Contains(out, r.ID+"\t"+tc.wantState) {
				t.Errorf("agents replacements = %q", out)
			}
			if out := runHiveCLI(t, ws, "", "agents", "replace", "dev"); !strings.Contains(out, "\tpending\t") {
				t.Errorf("agents replace = %q", out)
			}
		})
	}
}

// A profile change with apply_immediately is refused with 422 when Adjutant
// reports that the profile's credential is not mounted. Adjutant leaves the
// empty auth_refs out, which means that nothing is mounted.
func TestAgentReplacementCredentialNotMounted(t *testing.T) {
	nexus := newStubNexus(t)
	nexus.authRefs = nil
	h := newHarnessWithOpts(t, harnessOptions{ExtraArgs: []string{
		"--nexus-url", nexus.URL, "--runtime-images", `{"adjutant-acp":{"base":"` + stubNewImage + `"},"old":{"base":"` + stubOldImage + `"}}`,
	}})
	ctx := context.Background()
	team, err := h.Client.CreateTeam(ctx, "platform")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Client.CreateAgentWithInput(ctx, client.CreateAgentInput{ID: "dev", Name: "dev", TeamID: team.ID, NexusVMID: "vm1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Client.CreateProviderAccount(ctx, client.CreateProviderAccountRequest{Name: "work", Kind: "claude-acp", CredentialRef: "work"}); err != nil {
		t.Fatal(err)
	}
	_, err = h.Client.SetAgentProfile(ctx, "dev", client.SetProfileRequest{Account: "work", Model: "m1", ApplyImmediately: true})
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(apiErr.Message, `credential_ref "work" is not mounted`) {
		t.Fatalf("set profile: err = %v, want 422 credential not mounted", err)
	}
	if list, err := h.Client.ListAgentReplacements(ctx, "dev"); err != nil || len(list.Replacements) != 0 {
		t.Errorf("replacements = %+v, %v", list, err)
	}
	nexus.set(func() {
		if nexus.image != stubOldImage || nexus.state != "running" || slices.Contains(nexus.calls, "stop") {
			t.Errorf("VM %s on %s, calls %q", nexus.state, nexus.image, nexus.calls)
		}
	})
}
