// SPDX-License-Identifier: GPL-3.0-or-later
package e2e_test

import (
	"bufio"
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

func TestAuthPolicy_OIDCAndMTLS_RESTAndMCP(t *testing.T) {
	polDir := t.TempDir()
	polPath := filepath.Join(polDir, "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`// shared policy fixture
	{
	  "groups": {
	    "agent-operations": ["agent-alpha-claude", "agent-unassigned-claude"],
	  },
	  "channels": [
	    {"channel": "*", "read": ["group:admin"]},
	  ],
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["group:agent-operations"], "capabilities": ["role:read", "memory:read", "task:read", "task:write"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	h := newHarnessWithOpts(t, harnessOptions{
		PolicyFile: polPath,
		EnableMTLS: true,
		SANSuffix:  ".agents.example.internal",
	})

	// Health endpoint must remain unauthenticated even with OIDC + policy active.
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/health", h.port)) //nolint:noctx
	if err != nil {
		t.Fatalf("GET /v1/health: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /v1/health status = %d, want 200", resp.StatusCode)
	}

	// Admin (OIDC groups: ["admin"]) seeds teams, roles, docs, and agent.
	teamA, err := h.Client.CreateTeam(ctx(), "alpha")
	if err != nil {
		t.Fatalf("CreateTeam alpha: %v", err)
	}
	teamB, err := h.Client.CreateTeam(ctx(), "beta")
	if err != nil {
		t.Fatalf("CreateTeam beta: %v", err)
	}
	role, err := h.Client.CreateRole(ctx(), "operator", "")
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if _, err := h.Client.CreateRoleDocument(ctx(), role.ID, "Handbook", "# Ops Handbook"); err != nil {
		t.Fatalf("CreateRoleDocument: %v", err)
	}

	agent, err := h.Client.CreateAgent(ctx(), "agent-alpha-claude", "agent-alpha", teamA.ID, "claude-sonnet", "claude-cli")
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	if _, err := h.Client.SetAgentRoles(ctx(), agent.ID, []client.RoleAssignment{{RoleID: role.ID, Priority: 1}}); err != nil {
		t.Fatalf("SetAgentRoles: %v", err)
	}
	// Grant team:manage in DB to prove policy file overrides DB RBAC completely.
	if _, err := h.Client.SetAgentPermissions(ctx(), agent.ID, []client.PermissionGrant{{Permission: "team:manage"}}); err != nil {
		t.Fatalf("SetAgentPermissions: %v", err)
	}

	// OIDC caller without admin/matching rule gets 403 Forbidden.
	humanToken := h.SignJWT("sub-human-1", "bob", "Bob Human", []string{"human"})
	humanClient := client.New(fmt.Sprintf("http://127.0.0.1:%d", h.port), humanToken)
	if _, err := humanClient.ListTeams(ctx()); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("human ListTeams: got %v, want ErrForbidden", err)
	}

	// mTLS agent authenticates via dedicated mTLS listener with SAN suffix extraction.
	agentCert, agentKey := h.MintAgentCert(t, "agent-alpha-claude")
	mtlsClient, err := client.NewWithMTLS(h.MTLSURL, agentCert, agentKey, h.CACertPath)
	if err != nil {
		t.Fatalf("NewWithMTLS: %v", err)
	}

	me, err := mtlsClient.GetMe(ctx())
	if err != nil {
		t.Fatalf("mTLS GetMe: %v", err)
	}
	if me.ID != "agent-alpha-claude" {
		t.Errorf("GetMe ID = %q, want agent-alpha-claude", me.ID)
	}

	// Policy overrides DB team:manage -> listing all teams is forbidden.
	if _, err := mtlsClient.ListTeams(ctx()); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("agent ListTeams: got %v, want ErrForbidden", err)
	}
	// Agent can create/list tasks on own team (team: "self"), denied on teamB.
	if _, err := mtlsClient.CreateTask(ctx(), client.CreateTaskInput{TeamID: teamA.ID, Title: "Own team task"}); err != nil {
		t.Fatalf("agent CreateTask on own team: %v", err)
	}
	if _, err := mtlsClient.ListTeamTasks(ctx(), teamB.ID); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("agent ListTeamTasks on other team: got %v, want ErrForbidden", err)
	}

	// Unassigned agent (not in any team) gets NO team rights from team: "self".
	unassignedCert, unassignedKey := h.MintAgentCert(t, "agent-unassigned-claude")
	unassignedClient, err := client.NewWithMTLS(h.MTLSURL, unassignedCert, unassignedKey, h.CACertPath)
	if err != nil {
		t.Fatalf("unassigned NewWithMTLS: %v", err)
	}
	if _, err := unassignedClient.ListTeamTasks(ctx(), teamA.ID); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("unassigned agent ListTeamTasks: got %v, want ErrForbidden", err)
	}

	// mcp-bridge over mTLS: verify tools/list obeys policy and get_provisioning works.
	bridgeCmd := exec.Command(hiveBin, "mcp-bridge",
		"--url", h.MTLSURL,
		"--client-cert", agentCert,
		"--client-key", agentKey,
		"--ca-cert", h.CACertPath,
		"--log-level", "disabled",
	)
	stdin, err := bridgeCmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := bridgeCmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := bridgeCmd.Start(); err != nil {
		t.Fatalf("start mcp-bridge: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = bridgeCmd.Wait()
	})

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1024*1024), 1024*1024)

	sendRPC := func(payload string) string {
		t.Helper()
		if _, err := fmt.Fprintln(stdin, payload); err != nil {
			t.Fatalf("write stdin: %v", err)
		}
		if !scanner.Scan() {
			t.Fatalf("read stdout failed: %v", scanner.Err())
		}
		return scanner.Text()
	}

	initResp := sendRPC(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"e2e","version":"1.0"}}}`)
	if !strings.Contains(initResp, `"result"`) {
		t.Fatalf("unexpected initialize response: %s", initResp)
	}
	_, _ = fmt.Fprintln(stdin, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	toolsResp := sendRPC(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	var toolsObj struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(toolsResp), &toolsObj); err != nil {
		t.Fatalf("unmarshal tools/list: %v (%s)", err, toolsResp)
	}
	toolNames := map[string]bool{}
	for _, tl := range toolsObj.Result.Tools {
		toolNames[tl.Name] = true
	}
	if !toolNames["get_provisioning"] || !toolNames["list_tasks"] || !toolNames["create_task"] {
		t.Errorf("expected provisioning and task tools, got %v", toolNames)
	}
	if toolNames["create_memory"] {
		t.Errorf("create_memory should be filtered out by policy: %v", toolNames)
	}

	provResp := sendRPC(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_provisioning","arguments":{}}}`)
	if !strings.Contains(provResp, "Handbook") || !strings.Contains(provResp, "agent-alpha-claude") {
		t.Errorf("unexpected get_provisioning response: %s", provResp)
	}
}

func TestAuthPolicy_HotReloadAndSIGHUP(t *testing.T) {
	polDir := t.TempDir()
	polPath := filepath.Join(polDir, "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write initial policy: %v", err)
	}

	h := newHarnessWithOpts(t, harnessOptions{PolicyFile: polPath})

	bobToken := h.SignJWT("sub-bob", "bob", "Bob", []string{"human"})
	bobClient := client.New(fmt.Sprintf("http://127.0.0.1:%d", h.port), bobToken)

	if _, err := bobClient.ListRoles(ctx(), ""); !errors.Is(err, client.ErrForbidden) {
		t.Fatalf("before reload ListRoles: got %v, want ErrForbidden", err)
	}

	// 1) Atomic rename hot-reload via fsnotify.
	tmpPath := filepath.Join(polDir, "permissions.hujson.tmp")
	if err := os.WriteFile(tmpPath, []byte(`{
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "*", "principals": ["bob"], "capabilities": ["role:read"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write tmp policy: %v", err)
	}
	if err := os.Rename(tmpPath, polPath); err != nil {
		t.Fatalf("rename policy: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		_, lastErr = bobClient.ListRoles(ctx(), "")
		if lastErr == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if lastErr != nil {
		t.Fatalf("ListRoles after fsnotify reload: %v", lastErr)
	}

	// 2) Explicit SIGHUP reload back to deny bob.
	if err := os.WriteFile(polPath, []byte(`{
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("rewrite policy: %v", err)
	}
	if err := syscall.Kill(h.cmd.Process.Pid, syscall.SIGHUP); err != nil {
		t.Fatalf("send SIGHUP: %v", err)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, lastErr = bobClient.ListRoles(ctx(), "")
		if errors.Is(lastErr, client.ErrForbidden) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !errors.Is(lastErr, client.ErrForbidden) {
		t.Fatalf("ListRoles after SIGHUP: got %v, want ErrForbidden", lastErr)
	}
}

func TestCLI_PolicyCheck(t *testing.T) {
	dir := t.TempDir()
	polPath := filepath.Join(dir, "permissions.hujson")
	testsPath := filepath.Join(dir, "hive-policy-tests.hujson")
	badTestsPath := filepath.Join(dir, "bad-tests.hujson")

	if err := os.WriteFile(polPath, []byte(`{
	  "groups": {
	    "admin": ["alice"],
	    "agent-operations": ["agent-hive-antigravity"],
	  },
	  "channels": [{"channel": "*", "read": ["group:admin"]}],
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["group:agent-operations"], "capabilities": ["role:read", "memory:read", "task:read"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	if err := os.WriteFile(testsPath, []byte(`{
	  "tests": [
	    {"name": "admin global", "username": "alice", "team": "alpha", "capability": "team:manage", "expect": "allow"},
	    {"name": "agent self read", "username": "agent-hive-antigravity", "caller_team": "alpha", "team": "alpha", "capability": "task:read", "expect": "allow"},
	    {"name": "agent cross-team denied", "username": "agent-hive-antigravity", "caller_team": "alpha", "team": "beta", "capability": "task:read", "expect": "deny"},
	    {"name": "unassigned agent denied", "username": "agent-hive-antigravity", "team": "alpha", "capability": "task:read", "expect": "deny"},
	  ]
	}`), 0o600); err != nil {
		t.Fatalf("write tests: %v", err)
	}

	if err := os.WriteFile(badTestsPath, []byte(`{
	  "tests": [
	    {"name": "should fail", "username": "stranger", "team": "alpha", "capability": "team:manage", "expect": "allow"},
	  ]
	}`), 0o600); err != nil {
		t.Fatalf("write bad tests: %v", err)
	}

	out, err := exec.Command(hiveBin, "policy", "check", polPath, testsPath).CombinedOutput()
	if err != nil {
		t.Fatalf("hive policy check failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "all 4 policy tests passed") {
		t.Errorf("unexpected policy check output: %s", out)
	}

	badOut, badErr := exec.Command(hiveBin, "policy", "check", polPath, badTestsPath).CombinedOutput()
	if badErr == nil {
		t.Fatalf("expected failing policy test suite to return non-zero exit code\n%s", badOut)
	}
}

func TestAPIKeys_WorkspaceDiscoveryScopeAndRevoke(t *testing.T) {
	polDir := t.TempDir()
	polPath := filepath.Join(polDir, "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "groups": {
	    "admin": ["e2e-admin"],
	  },
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	h := newHarnessWithOpts(t, harnessOptions{PolicyFile: polPath})
	team, err := h.Client.CreateTeam(ctx(), "alpha")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}

	wsDir := t.TempDir()
	nestedDir := filepath.Join(wsDir, "repo", "pkg")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(wsDir, ".hive", "identities"), 0o700); err != nil {
		t.Fatalf("mkdir .hive: %v", err)
	}

	keyOutPath := filepath.Join(wsDir, ".hive", "identities", "e2e-ops")
	hiveURL := fmt.Sprintf("http://127.0.0.1:%d", h.port)
	if err := os.WriteFile(filepath.Join(wsDir, ".hive", "config.yaml"),
		[]byte(fmt.Sprintf("url: %s\nidentity: e2e-ops\n", hiveURL)), 0o600); err != nil {
		t.Fatalf("write .hive/config.yaml: %v", err)
	}

	// 1) Bootstrap hvk_ key via `hive admin key create --db ... --output-file ...`
	createCmd := exec.Command(hiveBin, "admin", "key", "create",
		"--db", h.DBDSN,
		"--principal", "e2e-admin",
		"--name", "e2e-scoped",
		"--scope", "team:manage",
		"--scope", "role:read",
		"--scope", "task:read",
		"--scope", "memory:read",
		"--scope", "agent:manage",
		"--output-file", keyOutPath,
		"--json",
		"--log-level", "disabled",
	)
	var createStderr strings.Builder
	createCmd.Stderr = &createStderr
	createOut, err := createCmd.Output()
	if err != nil {
		t.Fatalf("hive admin key create: %v\nstdout: %s\nstderr: %s", err, createOut, createStderr.String())
	}
	var created struct {
		ID         string `json:"id"`
		Key        string `json:"key"`
		OutputFile string `json:"output_file"`
	}
	if err := json.Unmarshal(createOut, &created); err != nil {
		t.Fatalf("unmarshal create json: %v\n%s", err, createOut)
	}
	if created.Key != "" {
		t.Errorf("expected key omitted from stdout when --output-file set, got %q", created.Key)
	}
	if created.OutputFile != keyOutPath {
		t.Errorf("output_file = %q, want %q", created.OutputFile, keyOutPath)
	}

	rawBytes, err := os.ReadFile(keyOutPath)
	if err != nil {
		t.Fatalf("read key file: %v", err)
	}
	rawKey := strings.TrimSpace(string(rawBytes))
	if !strings.HasPrefix(rawKey, "hvk_") {
		t.Fatalf("unexpected key prefix in %q", keyOutPath)
	}

	// 2) Walk-up discovery from nestedDir drives `hive export` with zero CLI secrets.
	exportDir := filepath.Join(t.TempDir(), "out")
	exportCmd := exec.Command(hiveBin, "export", exportDir, "--log-level", "disabled")
	exportCmd.Dir = nestedDir
	if out, err := exportCmd.CombinedOutput(); err != nil {
		t.Fatalf("hive export with .hive walk-up failed: %v\n%s", err, out)
	}
	assertFileExists(t, filepath.Join(exportDir, "teams", "alpha.yaml"))

	// 3) Scope narrowing: key lacks task:write so CreateTask returns 403 Forbidden.
	scopedClient := client.New(hiveURL, rawKey)
	_, err = scopedClient.CreateTask(ctx(), client.CreateTaskInput{TeamID: team.ID, Title: "denied"})
	if !errors.Is(err, client.ErrForbidden) {
		t.Fatalf("scoped CreateTask err = %v, want ErrForbidden", err)
	}

	// 4) List & revoke via `hive admin key` then confirm 401 Unauthorized.
	revokeCmd := exec.Command(hiveBin, "admin", "key", "revoke", "--db", h.DBDSN, created.ID, "--log-level", "disabled")
	if out, err := revokeCmd.CombinedOutput(); err != nil {
		t.Fatalf("hive admin key revoke failed: %v\n%s", err, out)
	}
	if _, err := scopedClient.ListTeams(ctx()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected 401 after revocation, got: %v", err)
	}
}
