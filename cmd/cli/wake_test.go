// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestAgentsWake(t *testing.T) {
	var got []string
	status := http.StatusAccepted
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(b)))
		w.WriteHeader(status)
		switch status {
		case http.StatusAccepted:
			_, _ = io.WriteString(w, `{"status":"waking","agent_id":"dev","nexus_vm_id":"vm-new","recreated":true}`)
		default:
			_, _ = io.WriteString(w, `{"status":"capacity_exceeded","retry_after_seconds":60,"error":"quota exceeded"}`)
		}
	}))
	defer srv.Close()

	out, err := runAgents(t, srv.URL, "wake", "dev", "--reason", "mention", "--channel", "hive", "--message-id", "42")
	if err != nil || !strings.Contains(out, "waking") || !strings.Contains(out, "nexus_vm_id=vm-new") || !strings.Contains(out, "recreated=true") {
		t.Errorf("wake = %q, %v", out, err)
	}
	if want := `POST /v1/agents/dev/wake {"reason":"mention","channel":"hive","message_id":"42"}`; got[0] != want {
		t.Errorf("request = %q", got[0])
	}

	status = http.StatusServiceUnavailable
	out, err = runAgents(t, srv.URL, "wake", "dev")
	var ae *client.APIError
	if !errors.As(err, &ae) || ae.StatusCode != 503 || !strings.Contains(out, "capacity_exceeded") || !strings.Contains(out, "retry_after_seconds=60") {
		t.Errorf("refused wake = %q, %v", out, err)
	}
	out, err = runAgents(t, srv.URL, "wake", "dev", "--json")
	var js map[string]any
	if err == nil || json.Unmarshal([]byte(out), &js) != nil || js["status"] != "capacity_exceeded" {
		t.Errorf("json = %q, %v", out, err)
	}
}

func TestAgentsWakeSpec(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(b)))
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = io.WriteString(w, `{"agent_id":"dev","node_url":"https://node-1","node_id":"node-1","cores":2,"memory_gib":4,"secrets_drive_read_only":true,"drives":[{"id":"dev-workspace"},{"id":"cache","read_only":true}],"tags":["agent"],"env":{"LOG_LEVEL":"info"},"stopped_ttl_sec":600}`)
	}))
	defer srv.Close()

	out, err := runAgents(t, srv.URL, "wake-spec", "get", "dev")
	if err != nil || !strings.Contains(out, "cores=2") || !strings.Contains(out, "env_keys=LOG_LEVEL") ||
		!strings.Contains(out, "drives=dev-workspace,cache:ro") || strings.Contains(out, "info") {
		t.Errorf("get = %q, %v", out, err)
	}
	file := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(file, []byte(`{"node_url":"https://node-1","cores":1,"memory_gib":2,"tags":["agent"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runAgents(t, srv.URL, "wake-spec", "set", "dev", "--file", file, "--cores", "2", "--state-drive", "dev-state",
		"--secrets-drive", "dev-secrets", "--env", "LOG_LEVEL=info", "--share", "models",
		"--drive", "dev-workspace", "--drive", "cache:ro", "--drive", "ns:cache:rw"); err != nil {
		t.Fatal(err)
	}
	if _, err := runAgents(t, srv.URL, "wake-spec", "set", "dev", "--node-url", "https://node-1", "--cores", "1", "--memory", "1",
		"--secrets-drive-writable"); err != nil {
		t.Fatal(err)
	}
	// node_url is optional: local mode has no Nexus node.
	if _, err := runAgents(t, srv.URL, "wake-spec", "set", "dev", "--cores", "1", "--memory", "2"); err != nil {
		t.Fatal(err)
	}
	if _, err := runAgents(t, srv.URL, "wake-spec", "set", "dev", "--node-url", "https://n", "--env", "hunter22"); err == nil || strings.Contains(err.Error(), "hunter22") {
		t.Errorf("bad --env err = %v", err)
	}
	if _, err := runAgents(t, srv.URL, "wake-spec", "set", "dev", "--cores", "1", "--drive", ":ro"); err == nil {
		t.Error("--drive :ro was accepted")
	}
	if _, err := runAgents(t, srv.URL, "wake-spec", "delete", "dev"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /v1/agents/dev/wake-spec",
		`PUT /v1/agents/dev/wake-spec {"node_url":"https://node-1","state_drive":"dev-state","secrets_drive":"dev-secrets","drives":[{"id":"dev-workspace"},{"id":"cache","read_only":true},{"id":"ns:cache"}],"shares":["models"],"cores":2,"memory_gib":2,"tags":["agent"],"env":{"LOG_LEVEL":"info"}}`,
		`PUT /v1/agents/dev/wake-spec {"node_url":"https://node-1","secrets_drive_read_only":false,"cores":1,"memory_gib":1}`,
		`PUT /v1/agents/dev/wake-spec {"cores":1,"memory_gib":2}`,
		"DELETE /v1/agents/dev/wake-spec",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests =\n%s", strings.Join(got, "\n"))
	}
}

func TestAgentsWakeSpecAllowRoot(t *testing.T) {
	var got []string
	answer := `{"agent_id":"dev","cores":1,"memory_gib":2,"tags":["agent"],"stopped_ttl_sec":600}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(b)))
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()

	out, err := runAgents(t, srv.URL, "wake-spec", "get", "dev")
	if err != nil || strings.Contains(out, "allow_root") {
		t.Errorf("get without allow_root = %q, %v", out, err)
	}
	answer = `{"agent_id":"dev","cores":1,"memory_gib":2,"tags":["agent"],"stopped_ttl_sec":600,"allow_root":true,"allow_root_reason":"starts as root"}`
	out, err = runAgents(t, srv.URL, "wake-spec", "get", "dev")
	if err != nil || !strings.Contains(out, "allow_root=true") || !strings.Contains(out, `allow_root_reason="starts as root"`) {
		t.Errorf("get with allow_root = %q, %v", out, err)
	}

	file := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(file, []byte(`{"cores":1,"memory_gib":2,"allow_root":true,"allow_root_reason":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runAgents(t, srv.URL, "wake-spec", "set", "dev", "--cores", "1", "--memory", "2",
		"--allow-root", "--allow-root-reason", "starts as root"); err != nil {
		t.Fatal(err)
	}
	if _, err := runAgents(t, srv.URL, "wake-spec", "set", "dev", "--file", file, "--allow-root=false"); err != nil {
		t.Fatal(err)
	}
	if _, err := runAgents(t, srv.URL, "wake-spec", "set", "dev", "--file", file, "--allow-root-reason", "new"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"GET /v1/agents/dev/wake-spec",
		"GET /v1/agents/dev/wake-spec",
		`PUT /v1/agents/dev/wake-spec {"cores":1,"memory_gib":2,"allow_root":true,"allow_root_reason":"starts as root"}`,
		`PUT /v1/agents/dev/wake-spec {"cores":1,"memory_gib":2}`,
		`PUT /v1/agents/dev/wake-spec {"cores":1,"memory_gib":2,"allow_root":true,"allow_root_reason":"new"}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests =\n%s", strings.Join(got, "\n"))
	}
}

func TestAgentsDeleteForce(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.String())
		if r.URL.Query().Get("force") != "true" {
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"status":502,"detail":"no answer","code":"nexus_unreachable"}`) //nolint:errcheck
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if _, err := runAgents(t, srv.URL, "delete", "dev"); !errors.Is(err, client.ErrNexusUnreachable) {
		t.Errorf("err = %v", err)
	}
	if out, err := runAgents(t, srv.URL, "delete", "dev", "--force"); err != nil || out != "Deleted agent dev\n" {
		t.Errorf("force = %q, %v", out, err)
	}
	if want := []string{"DELETE /v1/agents/dev", "DELETE /v1/agents/dev?force=true"}; !slices.Equal(got, want) {
		t.Errorf("requests = %v", got)
	}
}
