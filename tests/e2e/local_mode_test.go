// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
)

const (
	// localIssuer is unreachable, as Pylon's host URL is from inside a
	// container. A daemon that contacts it cannot verify any token.
	localIssuer = "http://127.0.0.1:1"
	localSub    = "6f1c0000-0000-4000-8000-000000000001"
	localWorker = "local-worker-wi-31249bf0"
)

var localFlowKey = "hvk_" + strings.Repeat("0a1b2c3d", 8)

// writeLocalSeed writes a workfort.local-seed/v1 file as Pylon does.
func writeLocalSeed(t *testing.T, jwksURL string) string {
	t.Helper()
	return writeLocalSeedWithPeers(t, jwksURL, map[string]any{})
}

func writeLocalSeedWithPeers(t *testing.T, jwksURL string, peers map[string]any, identities ...any) string {
	t.Helper()
	seed, err := json.Marshal(map[string]any{
		"schema": "workfort.local-seed/v1", "service": "hive", "generated_at": "2026-12-14T00:00:00Z",
		"oidc":  map[string]any{"issuer": localIssuer, "jwks_url": jwksURL, "audience": "workfort-local", "client_id": "workfort-app"},
		"human": map[string]any{"sub": localSub, "username": "localuser", "display_name": "Local User", "role": "super_admin"},
		"identities": append([]any{map[string]any{
			"username": "flow", "type": "service", "display_name": "Flow", "role": "admin", "keys": []string{localFlowKey},
		}}, identities...),
		"worker_policy": map[string]any{"principal_prefix": "local-worker-", "role": "local-worker"},
		"peers":         peers, "config": map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "seed.json")
	if err := os.WriteFile(path, seed, 0o400); err != nil {
		t.Fatal(err)
	}
	return path
}

// freshDB returns the DSN of an empty database on the selected backend.
func freshDB(t *testing.T) string {
	t.Helper()
	if !usingPostgres() {
		return freshSQLite(t)
	}
	dsn := os.Getenv("HIVE_DB")
	if err := resetPostgres(dsn); err != nil {
		t.Fatalf("reset postgres: %v", err)
	}
	return dsn
}

func freshSQLite(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "hive.db")
}

type localDaemon struct {
	t        *testing.T
	cmd      *exec.Cmd
	url      string
	stateDir string
	out      bytes.Buffer
}

// startLocalDaemon starts a daemon with only a database and args. Unlike the
// harness it keeps the log and does not wait for the daemon to become healthy.
func startLocalDaemon(t *testing.T, dsn string, args ...string) *localDaemon {
	t.Helper()
	return startLocalDaemonIn(t, t.TempDir(), dsn, args...)
}

// startLocalDaemonIn is startLocalDaemon with a state directory that can
// outlive the daemon.
func startLocalDaemonIn(t *testing.T, stateDir, dsn string, args ...string) *localDaemon {
	t.Helper()
	return startLocalDaemonEnv(t, stateDir, dsn, []string{"XDG_CONFIG_HOME=" + t.TempDir()}, args...)
}

// startLocalDaemonEnv is startLocalDaemonIn with more environment variables and
// without a config directory of its own.
func startLocalDaemonEnv(t *testing.T, stateDir, dsn string, env []string, args ...string) *localDaemon {
	t.Helper()
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	d := &localDaemon{t: t, url: fmt.Sprintf("http://127.0.0.1:%d", port), stateDir: stateDir}
	d.cmd = exec.Command(hiveBin, append([]string{"daemon", "--port", fmt.Sprint(port), "--db", dsn}, args...)...)
	d.cmd.Env = append(append(os.Environ(), "XDG_STATE_HOME="+d.stateDir), env...)
	d.cmd.Stdout, d.cmd.Stderr = &d.out, &d.out
	d.cmd.WaitDelay = 10 * time.Second
	if err := d.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.stop)
	return d
}

func (d *localDaemon) stop() {
	if d.cmd.ProcessState != nil {
		return
	}
	_ = d.cmd.Process.Signal(syscall.SIGTERM)
	kill := time.AfterFunc(10*time.Second, func() { _ = d.cmd.Process.Kill() })
	defer kill.Stop()
	_ = d.cmd.Wait()
	if strings.Contains(d.out.String(), "DATA RACE") {
		d.t.Errorf("data race:\n%s", d.out.String())
	}
}

func (d *localDaemon) waitHealthy() {
	d.t.Helper()
	for deadline := time.Now().Add(startupTimeout); time.Now().Before(deadline); time.Sleep(pollInterval) {
		resp, err := http.Get(d.url + "/v1/health") //nolint:noctx
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 300 {
				return
			}
		}
	}
	d.stop()
	d.t.Fatalf("daemon did not become healthy:\n%s", d.logs())
}

// expectExit waits for the daemon to fail and returns its output.
func (d *localDaemon) expectExit() string {
	d.t.Helper()
	kill := time.AfterFunc(startupTimeout, func() { _ = d.cmd.Process.Kill() })
	defer kill.Stop()
	if err := d.cmd.Wait(); err == nil || d.cmd.ProcessState.ExitCode() <= 0 {
		d.t.Fatalf("daemon did not exit with an error: %v\n%s", err, d.logs())
	}
	return d.out.String()
}

// logs returns the log file and, once the daemon has stopped, its output.
func (d *localDaemon) logs() string {
	b, _ := os.ReadFile(filepath.Join(d.stateDir, "hive", "debug.log"))
	if d.cmd.ProcessState != nil {
		b = append(b, d.out.Bytes()...)
	}
	return string(b)
}

func TestLocalMode_FirstStartAndRestart(t *testing.T) {
	stub, stop, sign := startOIDCStubFor(localIssuer, "workfort-local")
	defer stop()
	dsn := freshDB(t)
	seed := writeLocalSeed(t, stub+"/jwks")

	d := startLocalDaemon(t, dsn, "--local-mode", "--seed-file", seed)
	d.waitHealthy()

	human := client.New(d.url, sign(localSub, "localuser", "Local User", nil))
	if p, err := human.GetPolicy(ctx()); err != nil || len(p.Rules) != 3 {
		t.Fatalf("human GetPolicy = %+v, %v", p, err)
	}
	if _, err := human.CreatePolicyGroup(ctx(), client.CreatePolicyGroupInput{Name: "vips", Protected: true}); err != nil {
		t.Errorf("human creates a protected group: %v", err)
	}
	other := client.New(d.url, sign("someone-else", "localuser", "Local User", []string{"admin"}))
	if _, err := other.ListTeams(ctx()); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("same username, other sub: %v", err)
	}
	if _, err := client.New(d.url, sign("someone-else", localSub, "", nil)).ListTeams(ctx()); !errors.Is(err, client.ErrUnauthorized) {
		t.Errorf("username equal to the human's sub: %v", err)
	}

	// Same signing key, but a token for another service.
	otherStub, otherStop, otherSign := startOIDCStubFor(localIssuer, "another-service")
	defer otherStop()
	aud := startLocalDaemon(t, freshSQLite(t), "--local-mode", "--seed-file", writeLocalSeed(t, otherStub+"/jwks"))
	aud.waitHealthy()
	if _, err := client.New(aud.url, otherSign(localSub, "localuser", "", nil)).GetPolicy(ctx()); !errors.Is(err, client.ErrUnauthorized) {
		t.Errorf("token with another audience: %v", err)
	}
	aud.stop()

	// Flow mints, lists and revokes a key for a worker nobody has registered.
	flow := client.New(d.url, localFlowKey)
	scopes := []string{"role:read", "memory:read", "memory:write", "task:read", "task:write"}
	minted, err := flow.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: localWorker, Principal: localWorker, Scopes: scopes, Runtime: "acp"})
	if err != nil {
		t.Fatalf("flow mints a worker key: %v", err)
	}
	keys, err := flow.ListAPIKeys(ctx(), localWorker)
	if err != nil || len(keys) != 1 || keys[0].Principal != localWorker {
		t.Fatalf("flow lists worker keys = %+v, %v", keys, err)
	}
	if _, err := flow.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: "x", Principal: "stranger", Scopes: scopes}); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("flow mints a key for an unregistered agent: %v", err)
	}
	if _, err := flow.GetPolicy(ctx()); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("flow reads the policy: %v", err)
	}
	if _, err := flow.ListRoles(ctx(), ""); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("flow reads roles: %v", err)
	}

	agent, err := human.GetAgent(ctx(), localWorker)
	if err != nil {
		t.Fatalf("worker agent: %v", err)
	}
	team, err := human.GetTeam(ctx(), agent.TeamID)
	if err != nil || team.Name != "local-workers" {
		t.Errorf("worker team = %+v, %v", team, err)
	}

	// A new account that becomes the worker team's default, as the app's Add
	// account saves it, is used by local workers right away.
	candidates := func() []client.RoutingCandidate {
		t.Helper()
		rc, err := flow.ResolveCandidates(ctx(), client.ResolveCandidatesRequest{Agent: localWorker})
		if err != nil {
			t.Fatalf("resolve candidates: %v", err)
		}
		return rc.Candidates
	}
	settings, err := human.GetSignInSettings(ctx())
	if err != nil || settings.LocalWorkerTeamID != agent.TeamID {
		t.Fatalf("settings = %+v, %v, want worker team %s", settings, err, agent.TeamID)
	}
	if _, err := human.CreateProviderAccount(ctx(), client.CreateProviderAccountRequest{Name: "chatgpt", Kind: "openai-chatgpt"}); err != nil {
		t.Fatal(err)
	}
	if got := candidates(); len(got) != 0 {
		t.Errorf("candidates before a team default = %+v", got)
	}
	if _, err := human.SetTeamProfile(ctx(), settings.LocalWorkerTeamID, client.SetProfileRequest{Account: "chatgpt", Model: "gpt-5.5"}); err != nil {
		t.Fatal(err)
	}
	if got := candidates(); len(got) != 1 || got[0].ID != "chatgpt:gpt-5.5" {
		t.Errorf("candidates = %+v, want chatgpt with gpt-5.5", got)
	}

	checkWorker := func(d *localDaemon, key string) {
		t.Helper()
		for _, c := range []struct {
			method, path, body string
			want               int
		}{
			{"GET", "/v1/roles", "", 200},
			{"GET", "/v1/agents/" + localWorker + "/memory", "", 200},
			{"POST", "/v1/agents/" + localWorker + "/memory", `{"title":"notes","content":"text"}`, 201},
			{"GET", "/v1/teams/" + agent.TeamID + "/tasks", "", 200},
			{"POST", "/v1/tasks", `{"team_id":"` + agent.TeamID + `","title":"a task"}`, 201},
			{"POST", "/v1/roles", `{"name":"r"}`, 403},
			{"GET", "/v1/agents", "", 403},
			{"GET", "/v1/api-keys", "", 403},
			{"POST", "/v1/teams", `{"name":"t"}`, 403},
			{"GET", "/v1/policy", "", 403},
		} {
			req, err := http.NewRequest(c.method, d.url+c.path, strings.NewReader(c.body)) //nolint:noctx
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != c.want {
				t.Errorf("worker %s %s = %d, want %d", c.method, c.path, resp.StatusCode, c.want)
			}
		}
	}
	checkWorker(d, minted.Key)

	// The worker sees the runtime that Flow last sent.
	checkRuntime := func(key, want string) {
		t.Helper()
		worker := client.New(d.url, key)
		if me, err := worker.GetMe(ctx()); err != nil || me.Runtime != want {
			t.Errorf("worker's own agent = %+v, %v, want runtime %q", me, err, want)
		}
		if p, err := worker.GetMyProvisioning(ctx()); err != nil || p.Agent.Runtime != want {
			t.Errorf("worker provisioning = %+v, %v, want runtime %q", p, err, want)
		}
	}
	checkRuntime(minted.Key, "acp")
	second, err := flow.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: localWorker, Principal: localWorker, Scopes: scopes, Runtime: "openai"})
	if err != nil {
		t.Fatalf("flow mints a second worker key: %v", err)
	}
	checkRuntime(second.Key, "openai")

	// No agent can take the human's sub, and a key named like it does not
	// inherit their rights.
	if _, err := human.CreateAgent(ctx(), localSub, "namesake", agent.TeamID, "", ""); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("agent named like the human's sub: got %v, want ErrForbidden", err)
	}
	if _, err := flow.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: "x", Principal: localSub, Scopes: scopes}); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("flow mints a key for the human's name: %v", err)
	}
	namesake, err := human.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: "x", Principal: localSub})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.New(d.url, namesake.Key).GetPolicy(ctx()); !errors.Is(err, client.ErrUnauthorized) {
		t.Errorf("key named like the human: %v", err)
	}

	d.stop()
	if strings.Contains(d.logs(), localFlowKey[4:]) {
		t.Error("the daemon logged a key")
	}

	// The seed volume is gone after the first start.
	if err := os.Remove(seed); err != nil {
		t.Fatal(err)
	}
	d = startLocalDaemon(t, dsn, "--local-mode", "--seed-file", seed)
	d.waitHealthy()
	if !strings.Contains(d.logs(), "seed ignored: already initialized") {
		t.Errorf("restart log:\n%s", d.logs())
	}
	if _, err := client.New(d.url, sign(localSub, "localuser", "Local User", nil)).GetPolicy(ctx()); err != nil {
		t.Errorf("human after restart: %v", err)
	}
	checkWorker(d, minted.Key)
	flow = client.New(d.url, localFlowKey)
	if err := flow.RevokeAPIKey(ctx(), keys[0].ID); err != nil {
		t.Errorf("flow revokes the worker key: %v", err)
	}
	if _, err := client.New(d.url, minted.Key).ListRoles(ctx(), ""); !errors.Is(err, client.ErrUnauthorized) {
		t.Errorf("revoked worker key: %v", err)
	}
	d.stop()

	// Without --local-mode the saved OIDC settings and worker keys are off.
	d = startLocalDaemon(t, dsn)
	d.waitHealthy()
	if _, err := client.New(d.url, sign(localSub, "localuser", "", nil)).GetPolicy(ctx()); !errors.Is(err, client.ErrUnauthorized) {
		t.Errorf("human without local mode: %v", err)
	}
	if _, err := client.New(d.url, localFlowKey).CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: "x", Principal: "local-worker-wi-2", Scopes: scopes}); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("new worker without local mode: %v", err)
	}
	d.stop()

	// Nor does a certificate named like the human's sub.
	h := newHarnessWithOpts(t, harnessOptions{DBDSN: dsn, NoBootstrapAdmin: true, EnableMTLS: true})
	for name, want := range map[string]error{localSub: client.ErrUnauthorized, "flow": client.ErrForbidden} {
		cert, key := h.MintAgentCert(t, name)
		c, err := client.NewWithMTLS(h.MTLSURL, cert, key, h.CACertPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.GetPolicy(ctx()); !errors.Is(err, want) {
			t.Errorf("certificate %s: %v, want %v", name, err, want)
		}
	}
}

func TestLocalMode_RefusesToStart(t *testing.T) {
	dsn := freshDB(t)
	missing := filepath.Join(t.TempDir(), "seed.json")
	readable := writeLocalSeed(t, "http://127.0.0.1:1/jwks")
	if err := os.Chmod(readable, 0o444); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, want string
		args       []string
	}{
		{"missing seed", "there is no seed file", []string{"--local-mode", "--seed-file", missing}},
		{"readable seed", "must have no access", []string{"--local-mode", "--seed-file", readable}},
		{"seed without local mode", "--seed-file requires --local-mode", []string{"--seed-file", missing}},
		{"policy file", "cannot be combined with --policy-file", []string{"--local-mode", "--policy-file", "x"}},
		{"bootstrap admin", "cannot be combined with --bootstrap-admin", []string{"--local-mode", "--bootstrap-admin", "x"}},
		{"JWKS URL without issuer", "requires --oidc-issuer", []string{"--oidc-jwks-url", "http://127.0.0.1:1/jwks"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out := startLocalDaemon(t, dsn, c.args...).expectExit(); !strings.Contains(out, c.want) {
				t.Errorf("output = %q, want %q", out, c.want)
			}
		})
	}

	// None of the failures initialized the database.
	stub, stop, sign := startOIDCStubFor(localIssuer, "workfort-local")
	defer stop()
	d := startLocalDaemon(t, dsn, "--local-mode", "--seed-file", writeLocalSeed(t, stub+"/jwks"))
	d.waitHealthy()
	if _, err := client.New(d.url, sign(localSub, "localuser", "", nil)).GetPolicy(ctx()); err != nil {
		t.Errorf("human after a valid seed: %v", err)
	}
}

// TestLocalMode_TwoDaemonsAtOnce starts two daemons on one empty database.
func TestLocalMode_TwoDaemonsAtOnce(t *testing.T) {
	if !usingPostgres() {
		t.Skip("SQLite databases belong to one daemon; runs when HIVE_DB is a postgres:// DSN")
	}
	stub, stop, sign := startOIDCStubFor(localIssuer, "workfort-local")
	defer stop()
	dsn := freshDB(t)
	args := []string{"--local-mode", "--seed-file", writeLocalSeed(t, stub+"/jwks")}
	a, b := startLocalDaemon(t, dsn, args...), startLocalDaemon(t, dsn, args...)
	imported := 0
	for _, d := range []*localDaemon{a, b} {
		d.waitHealthy()
		if p, err := client.New(d.url, sign(localSub, "localuser", "", nil)).GetPolicy(ctx()); err != nil || len(p.Rules) != 3 {
			t.Errorf("human GetPolicy = %+v, %v", p, err)
		}
		if strings.Contains(d.logs(), "seed imported") {
			imported++
		}
	}
	if imported != 1 {
		t.Errorf("%d daemons imported the seed, want 1", imported)
	}
}
