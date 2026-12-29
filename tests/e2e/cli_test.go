// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func runHiveCLI(t *testing.T, dir string, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command(hiveBin, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("hive %s failed: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), err, out, stderr.String())
	}
	return string(out)
}

func TestBashCLI_FullWorkflowViaHiveWorkspace(t *testing.T) {
	polDir := t.TempDir()
	polPath := filepath.Join(polDir, "permissions.hujson")
	if err := os.WriteFile(polPath, []byte(`{
	  "groups": {
	    "admin": ["e2e-admin"],
	    "operators": ["agent-cli-worker"],
	  },
	  "hive": [
	    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
	    {"team": "self", "principals": ["group:operators"], "capabilities": ["role:read", "memory:read", "memory:write", "task:read", "task:write", "team:memory:write"]},
	  ],
	}`), 0o600); err != nil {
		t.Fatalf("write policy: %v", err)
	}

	h := newHarnessWithOpts(t, harnessOptions{PolicyFile: polPath})

	wsDir := t.TempDir()
	workDir := filepath.Join(wsDir, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("mkdir workDir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(wsDir, ".hive", "identities"), 0o700); err != nil {
		t.Fatalf("mkdir .hive: %v", err)
	}

	hiveURL := fmt.Sprintf("http://127.0.0.1:%d", h.port)
	if err := os.WriteFile(filepath.Join(wsDir, ".hive", "config.yaml"),
		[]byte(fmt.Sprintf("url: %s\nidentity: admin-cli\n", hiveURL)), 0o600); err != nil {
		t.Fatalf("write .hive/config.yaml: %v", err)
	}

	// Provision unscoped admin hvk_ key + scoped agent hvk_ key into .hive/identities/.
	adminKeyFile := filepath.Join(wsDir, ".hive", "identities", "admin-cli")
	agentKeyFile := filepath.Join(wsDir, ".hive", "identities", "agent-cli-worker")
	runHiveCLI(t, "", "", "admin", "key", "create", "--db", h.DBDSN, "--principal", "e2e-admin", "--output-file", adminKeyFile)
	runHiveCLI(t, "", "", "admin", "key", "create", "--db", h.DBDSN, "--principal", "agent-cli-worker",
		"--scope", "role:read", "--scope", "memory:read", "--scope", "memory:write", "--scope", "team:memory:write", "--scope", "task:read", "--scope", "task:write",
		"--output-file", agentKeyFile)

	// 1. Skills & Health (read-only $HOME works cleanly without writing $HOME/.local/state/hive)
	skillsOut := runHiveCLI(t, workDir, "", "skills", "list", "--json")
	if !strings.Contains(skillsOut, "hive-agent-quickstart") || !strings.Contains(skillsOut, "hive-operator-guide") {
		t.Fatalf("unexpected skills list: %s", skillsOut)
	}
	skillShow := runHiveCLI(t, workDir, "", "skills", "show", "hive-agent-quickstart")
	if !strings.Contains(skillShow, "hive get-provisioning") {
		t.Fatalf("unexpected skills show: %s", skillShow)
	}
	healthOut := runHiveCLI(t, workDir, "", "health", "--json")
	var hr client.HealthReport
	if err := json.Unmarshal([]byte(healthOut), &hr); err != nil || hr.Status == "" {
		t.Fatalf("unexpected health output: err=%v out=%s", err, healthOut)
	}

	// 2. Teams, Roles, Docs (including stdin pipe `--content-file -`)
	var team client.Team
	if err := json.Unmarshal([]byte(runHiveCLI(t, workDir, "", "teams", "create", "platform", "--json")), &team); err != nil {
		t.Fatalf("unmarshal team: %v", err)
	}
	if team.Slug != "platform" {
		t.Fatalf("team slug = %q, want platform", team.Slug)
	}
	runHiveCLI(t, workDir, "", "teams", "update", team.ID, "--display-name", "Platform", "--sharkfin-handle", "plat")
	runHiveCLI(t, workDir, "", "teams", "members", "add", team.ID, "--kind", "user", "--principal", "sub-1", "--username", "alice", "--can-hold-handle")
	if out := runHiveCLI(t, workDir, "", "teams", "members", "list", team.ID); !strings.Contains(out, "user\tsub-1\talice\tcan-hold-handle") {
		t.Fatalf("teams members list = %q", out)
	}
	var dir client.TeamDirectory
	if err := json.Unmarshal([]byte(runHiveCLI(t, workDir, "", "teams", "directory", "--json")), &dir); err != nil || len(dir.Teams) != 1 || dir.Teams[0].DisplayName != "Platform" {
		t.Fatalf("teams directory = %+v, %v", dir, err)
	}
	if out := runHiveCLI(t, workDir, "", "teams", "directory", "--if-none-match", dir.ETag); !strings.Contains(out, "Not modified") {
		t.Fatalf("conditional teams directory = %q", out)
	}
	runHiveCLI(t, workDir, "", "teams", "members", "remove", team.ID, "--kind", "user", "--principal", "sub-1")
	var role client.Role
	if err := json.Unmarshal([]byte(runHiveCLI(t, workDir, "", "roles", "create", "developer", "--json")), &role); err != nil {
		t.Fatalf("unmarshal role: %v", err)
	}
	var roleDoc client.Document
	docOut := runHiveCLI(t, workDir, "# Coding Rules\nWrite tests.", "docs", "create", "--role", role.ID, "--title", "Standards", "--content-file", "-", "--json")
	if err := json.Unmarshal([]byte(docOut), &roleDoc); err != nil {
		t.Fatalf("unmarshal doc: %v", err)
	}

	// 3. Agents + SetRoles + Pool Claim/List/Renew/Release
	agentOut := runHiveCLI(t, workDir, "", "agents", "create", "--id", "agent-cli-worker", "--name", "agent-cli-worker", "--team", team.ID, "--model", "claude-sonnet-4-6", "--runtime", "bash", "--json")
	var ag client.Agent
	if err := json.Unmarshal([]byte(agentOut), &ag); err != nil || ag.ID != "agent-cli-worker" {
		t.Fatalf("unexpected agent output: %v %s", err, agentOut)
	}
	runHiveCLI(t, workDir, "", "agents", "set-roles", ag.ID, "--role", role.ID+":1")

	claimOut := runHiveCLI(t, workDir, "", "pool", "claim", "--role", "developer", "--project", "hive", "--workflow", "wf-e2e-1", "--ttl", "600", "--json")
	var claimed client.Agent
	if err := json.Unmarshal([]byte(claimOut), &claimed); err != nil || claimed.CurrentWorkflowID != "wf-e2e-1" {
		t.Fatalf("unexpected claim output: %v %s", err, claimOut)
	}
	poolList := runHiveCLI(t, workDir, "", "pool", "list", "--assigned", "true", "--json")
	if !strings.Contains(poolList, "agent-cli-worker") {
		t.Fatalf("expected claimed agent in pool list: %s", poolList)
	}
	runHiveCLI(t, workDir, "", "pool", "renew", ag.ID, "--workflow", "wf-e2e-1", "--ttl", "900")
	runHiveCLI(t, workDir, "", "pool", "release", ag.ID, "--workflow", "wf-e2e-1")

	// 4. Agent-perspective workflow via `--identity agent-cli-worker`
	meOut := runHiveCLI(t, workDir, "", "agents", "me", "--identity", "agent-cli-worker", "--json")
	var me client.Agent
	if err := json.Unmarshal([]byte(meOut), &me); err != nil || me.ID != "agent-cli-worker" {
		t.Fatalf("agents me: %v %s", err, meOut)
	}

	// Memory create via stdin pipe, get, update, delete
	var memDoc client.Document
	memOut := runHiveCLI(t, workDir, "Initial note", "memory", "create", "--identity", "agent-cli-worker", "--title", "Session", "--content-file", "-", "--json")
	if err := json.Unmarshal([]byte(memOut), &memDoc); err != nil {
		t.Fatalf("memory create: %v", err)
	}
	runHiveCLI(t, workDir, "", "memory", "update", "--identity", "agent-cli-worker", memDoc.ID, "--content", "Updated note")

	provOut := runHiveCLI(t, workDir, "", "get-provisioning", "--identity", "agent-cli-worker", "--json")
	var prov client.ProvisioningResponse
	if err := json.Unmarshal([]byte(provOut), &prov); err != nil {
		t.Fatalf("get-provisioning: %v", err)
	}
	if len(prov.Roles) != 1 || len(prov.Roles[0].Chain[0].Documents) != 1 || len(prov.Memory) != 1 || prov.Memory[0].Content != "Updated note" {
		t.Fatalf("unexpected provisioning payload: %+v", prov)
	}
	runHiveCLI(t, workDir, "", "memory", "delete", "--identity", "agent-cli-worker", memDoc.ID)

	// Handoff set via stdin pipe, provisioning, get, clear; admin targets it with --agent
	asAgent := func(stdin string, args ...string) string {
		t.Helper()
		return runHiveCLI(t, workDir, stdin, append(args, "--identity", "agent-cli-worker")...)
	}
	// The runtime boots the session and passes its proof on in the environment.
	agentKey, err := os.ReadFile(agentKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	boot, err := client.New(hiveURL, strings.TrimSpace(string(agentKey))).GetMyProvisioning(ctx())
	if err != nil || boot.HandoffContextRef == "" {
		t.Fatalf("provisioning without a handoff proof (%v)", err)
	}
	t.Setenv("HIVE_HANDOFF_CONTEXT_REF", boot.HandoffContextRef)
	var ho client.Handoff
	if err := json.Unmarshal([]byte(asAgent("Resume step 3\n", "handoff", "set", "--content-file", "-", "--json")), &ho); err != nil ||
		ho.AgentID != "agent-cli-worker" || ho.Content != "Resume step 3" || ho.UpdatedAt.IsZero() || ho.NoteVersion == "" {
		t.Fatalf("handoff set: %v %+v", err, ho)
	}
	prov = client.ProvisioningResponse{}
	if err := json.Unmarshal([]byte(asAgent("", "get-provisioning", "--json")), &prov); err != nil {
		t.Fatalf("get-provisioning: %v", err)
	}
	if prov.HandoffContextRef != "" {
		t.Error("get-provisioning printed the handoff proof")
	}
	if prov.Handoff == nil || prov.Handoff.Content != "Resume step 3" || prov.Handoff.NoteVersion != ho.NoteVersion || !strings.Contains(prov.ShutdownHandoffPrompt, "hive handoff set") {
		t.Fatalf("unexpected provisioning handoff: %+v", prov)
	}
	if out := asAgent("", "get-provisioning"); !strings.Contains(out, "## Pending Handoff") {
		t.Fatalf("provisioning text missing handoff: %s", out)
	}
	if out := runHiveCLI(t, workDir, "", "handoff", "get", "--agent", "agent-cli-worker"); !strings.Contains(out, "Resume step 3") {
		t.Fatalf("handoff get --agent: %s", out)
	}
	var apiErr *client.APIError
	if err := h.Client.DeleteHandoff(ctx(), "agent-cli-worker"); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("clear without a version err = %v, want 412", err)
	}
	asAgent("", "handoff", "clear", "--if-match", ho.NoteVersion)
	asAgent("", "handoff", "clear")
	if _, err := h.Client.GetHandoff(ctx(), "agent-cli-worker"); !errors.Is(err, client.ErrNotFound) {
		t.Fatalf("handoff after clear err = %v, want ErrNotFound", err)
	}

	// Team memory (own team by default) and team base prompts
	var teamDoc client.Document
	if err := json.Unmarshal([]byte(asAgent("Shared note", "memory", "create", "--team", "--title", "Shared", "--content-file", "-", "--json")), &teamDoc); err != nil ||
		teamDoc.TeamID != team.ID || teamDoc.AuthorID != "agent-cli-worker" {
		t.Fatalf("memory create --team: %v %+v", err, teamDoc)
	}
	runHiveCLI(t, workDir, "", "memory", "update", "--team", team.ID, teamDoc.ID, "--content", "Shared v2")
	if out := asAgent("", "memory", "get", teamDoc.ID, "--json"); !strings.Contains(out, "Shared v2") || !strings.Contains(out, `"UpdatedBy": "e2e-admin"`) {
		t.Fatalf("memory get team doc: %s", out)
	}
	if out := asAgent("", "memory", "list", "--team", "me"); !strings.Contains(out, teamDoc.ID) {
		t.Fatalf("memory list --team me: %s", out)
	}
	var bp client.BasePrompt
	if err := json.Unmarshal([]byte(runHiveCLI(t, workDir, "", "base-prompts", "create", "platform-rules", "--team", team.ID, "--priority", "0", "--content", "Platform rules", "--json")), &bp); err != nil || bp.TeamID != team.ID {
		t.Fatalf("base-prompts create --team: %v %+v", err, bp)
	}
	if out := runHiveCLI(t, workDir, "", "base-prompts", "list", "--team", team.ID); !strings.Contains(out, "team="+team.ID) || strings.Contains(out, "global-bounded") {
		t.Fatalf("base-prompts list --team: %s", out)
	}
	prov = client.ProvisioningResponse{}
	if err := json.Unmarshal([]byte(asAgent("", "get-provisioning", "--json")), &prov); err != nil {
		t.Fatalf("get-provisioning: %v", err)
	}
	if n := len(prov.BasePrompts); len(prov.TeamMemory) != 1 || prov.TeamMemory[0].ID != teamDoc.ID || n != 2 ||
		prov.BasePrompts[1].ID != bp.ID || prov.BasePrompts[1].Priority <= prov.BasePrompts[0].Priority {
		t.Fatalf("unexpected team provisioning: %+v", prov)
	}
	runHiveCLI(t, workDir, "", "base-prompts", "update", bp.ID, "--team", "")
	if got, err := h.Client.GetBasePrompt(ctx(), bp.ID); err != nil || got.TeamID != "" {
		t.Fatalf("base-prompts update --team '': %+v, %v", got, err)
	}
	asAgent("", "memory", "delete", "--team", teamDoc.ID)

	// Organization and project memory
	var proj client.Project
	if err := json.Unmarshal([]byte(runHiveCLI(t, workDir, "", "project", "create", "cli", "--team", team.ID, "--json")), &proj); err != nil || proj.Name != "cli" {
		t.Fatalf("project create: %v %+v", err, proj)
	}
	if out := runHiveCLI(t, workDir, "", "project", "suggest"); !strings.Contains(out, "hive agents update agent-cli-worker --project cli") {
		t.Fatalf("project suggest: %s", out)
	}
	if out := runHiveCLI(t, workDir, "", "agents", "update", "agent-cli-worker", "--project", "cli"); !strings.Contains(out, "project=cli") {
		t.Fatalf("agents update --project: %s", out)
	}
	var orgDoc, projDoc client.Document
	if err := json.Unmarshal([]byte(runHiveCLI(t, workDir, "Be kind", "memory", "create", "--org", "--title", "Org", "--content-file", "-", "--json")), &orgDoc); err != nil || orgDoc.Kind != "org_memory" {
		t.Fatalf("memory create --org: %v %+v", err, orgDoc)
	}
	if err := json.Unmarshal([]byte(asAgent("Ship it", "memory", "create", "--project", "me", "--title", "Proj", "--content-file", "-", "--json")), &projDoc); err != nil ||
		projDoc.ProjectID != proj.ID || projDoc.AuthorID != "agent-cli-worker" {
		t.Fatalf("memory create --project me: %v %+v", err, projDoc)
	}
	if out := asAgent("", "memory", "list", "--org"); !strings.Contains(out, orgDoc.ID) {
		t.Fatalf("memory list --org: %s", out)
	}
	prov = client.ProvisioningResponse{}
	if err := json.Unmarshal([]byte(asAgent("", "get-provisioning", "--json")), &prov); err != nil {
		t.Fatalf("get-provisioning: %v", err)
	}
	if prov.Agent.Project != "cli" || len(prov.OrgMemory) != 1 || prov.OrgMemory[0].ID != orgDoc.ID ||
		len(prov.ProjectMemory) != 1 || prov.ProjectMemory[0].ID != projDoc.ID {
		t.Fatalf("unexpected memory levels in provisioning: %+v", prov)
	}
	if out := asAgent("", "get-provisioning"); !strings.Contains(out, "## Organization Memory (1)") || !strings.Contains(out, "## Project Memory (1)") {
		t.Fatalf("provisioning text missing memory levels: %s", out)
	}
	runHiveCLI(t, workDir, "", "memory", "delete", "--org", orgDoc.ID)
	runHiveCLI(t, workDir, "", "agents", "update", "agent-cli-worker", "--project", "")
	other, err := h.Client.CreateTeam(ctx(), "studio")
	if err != nil {
		t.Fatalf("create second team: %v", err)
	}
	if out := runHiveCLI(t, workDir, "", "project", "update", "cli", "--team", other.ID, "--name", "cli2"); out != proj.ID+"\tcli2\tteam="+other.ID+"\n" {
		t.Fatalf("project update --team --name: %q", out)
	}
	if got, err := h.Client.GetProject(ctx(), proj.ID); err != nil || got.Name != "cli2" || got.TeamID != other.ID {
		t.Fatalf("project after update: %+v, %v", got, err)
	}
	runHiveCLI(t, workDir, "", "project", "delete", "cli2")

	// Tasks create (auto-resolves --team via GetMe!), list, partial update preserves AgentID, delete
	var tk client.Task
	taskOut := runHiveCLI(t, workDir, "", "tasks", "create", "--identity", "agent-cli-worker", "--title", "Run checks", "--agent", "agent-cli-worker", "--status", "pending", "--json")
	if err := json.Unmarshal([]byte(taskOut), &tk); err != nil {
		t.Fatalf("tasks create: %v", err)
	}
	updOut := runHiveCLI(t, workDir, "", "tasks", "update", "--identity", "agent-cli-worker", tk.ID, "--status", "completed", "--json")
	var updTk client.Task
	if err := json.Unmarshal([]byte(updOut), &updTk); err != nil {
		t.Fatalf("tasks update: %v", err)
	}
	if updTk.Status != "completed" || updTk.AgentID != "agent-cli-worker" {
		t.Fatalf("partial task update lost AgentID or status: %+v", updTk)
	}
	listOut := runHiveCLI(t, workDir, "", "tasks", "list", "--identity", "agent-cli-worker", "--status", "completed", "--json")
	if !strings.Contains(listOut, tk.ID) {
		t.Fatalf("expected completed task in list: %s", listOut)
	}
	runHiveCLI(t, workDir, "", "tasks", "delete", "--identity", "agent-cli-worker", tk.ID)
}
