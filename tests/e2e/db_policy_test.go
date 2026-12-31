// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

// TestDBPolicy_DefaultDenyWithoutBootstrap verifies there is no open-REST
// window: with no --policy-file, an empty DB policy and no bootstrap admin,
// even an OIDC "admin" group member is denied.
func TestDBPolicy_DefaultDenyWithoutBootstrap(t *testing.T) {
	h := newHarnessWithOpts(t, harnessOptions{NoBootstrapAdmin: true})
	if _, err := h.Client.ListTeams(ctx()); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("ListTeams on empty DB policy: got %v, want ErrForbidden", err)
	}
	if _, err := h.Client.GetPolicy(ctx()); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("GetPolicy on empty DB policy: got %v, want ErrForbidden", err)
	}
}

const cutoverPolicy = `// shared permissions.hujson
{
  "groups": {
    "agent-operations": ["agent-infrastructure-antigravity"],
    "operators": ["agent-alpha-claude"],
  },
  "channels": [{"channel": "*", "read": ["group:admin"]}],
  "hive": [
    {"team": "*", "principals": ["group:admin"], "capabilities": ["*"]},
    {"team": "*", "principals": ["group:agent-operations"], "capabilities": ["policy:manage", "policy:read", "agent:manage", "team:manage"]},
    {"team": "self", "principals": ["group:operators"], "capabilities": ["role:read", "memory:read", "task:read", "task:write"]},
  ],
}`

const cutoverTests = `{
  "tests": [
    {"name": "admin lists teams", "username": "e2e-admin", "groups": ["admin"], "capability": "team:manage", "team": "", "expect": "allow"},
    {"name": "operator own team", "username": "agent-alpha-claude", "capability": "task:write", "team": "alpha", "caller_team": "alpha", "expect": "allow"},
    {"name": "operator other team", "username": "agent-alpha-claude", "capability": "task:read", "team": "beta", "caller_team": "alpha", "expect": "deny"},
    {"name": "ops no admin", "username": "agent-infrastructure-antigravity", "capability": "policy:admin", "team": "", "expect": "deny"},
  ],
}`

// TestDBPolicy_ZeroDowntimeCutover runs a decision matrix under the
// deprecated --policy-file, imports the file into the DB with the CLI
// (parity-checked), restarts without --policy-file on the same database, and
// verifies identical decisions plus runtime edits and the admin boundary.
func TestDBPolicy_ZeroDowntimeCutover(t *testing.T) {
	dir := t.TempDir()
	polPath := filepath.Join(dir, "permissions.hujson")
	testsPath := filepath.Join(dir, "tests.hujson")
	if err := os.WriteFile(polPath, []byte(cutoverPolicy), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(testsPath, []byte(cutoverTests), 0o600); err != nil {
		t.Fatal(err)
	}
	dsn := os.Getenv("HIVE_DB")
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		if err := resetPostgres(dsn); err != nil {
			t.Fatalf("reset postgres: %v", err)
		}
	} else {
		dsn = filepath.Join(dir, "hive.db")
	}

	// Phase 1: deprecated file mode.
	h1 := newHarnessWithOpts(t, harnessOptions{PolicyFile: polPath, NoBootstrapAdmin: true, DBDSN: dsn})
	alpha, err := h1.Client.CreateTeam(ctx(), "alpha")
	if err != nil {
		t.Fatalf("CreateTeam alpha: %v", err)
	}
	beta, err := h1.Client.CreateTeam(ctx(), "beta")
	if err != nil {
		t.Fatalf("CreateTeam beta: %v", err)
	}
	if _, err := h1.Client.CreateAgent(ctx(), "agent-alpha-claude", "agent-alpha", alpha.ID, "", ""); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	if _, err := h1.Client.CreateAgent(ctx(), "agent-infrastructure-antigravity", "agent-infra", alpha.ID, "", ""); err != nil {
		t.Fatalf("CreateAgent ops: %v", err)
	}
	// Mutations are refused while --policy-file is active.
	if _, err := h1.Client.CreatePolicyGroup(ctx(), client.CreatePolicyGroupInput{Name: "x"}); !errors.Is(err, client.ErrConflict) {
		t.Errorf("file-mode CreatePolicyGroup: got %v, want ErrConflict", err)
	}
	if p, err := h1.Client.GetPolicy(ctx()); err != nil || p.Source != "file" {
		t.Errorf("file-mode GetPolicy = %+v, %v", p, err)
	}

	matrix := func(h *Harness) []string {
		t.Helper()
		base := fmt.Sprintf("http://127.0.0.1:%d", h.port)
		tokens := map[string]string{
			"admin":  h.SignJWT("sub-admin", "e2e-admin", "Admin", []string{"admin"}),
			"ops":    h.SignAgentJWT("agent-infrastructure-antigravity", "agent-infrastructure-antigravity", "Ops"),
			"worker": h.SignAgentJWT("agent-alpha-claude", "agent-alpha-claude", "Worker"),
			"human":  h.SignJWT("sub-bob", "bob", "Bob", []string{"human"}),
		}
		paths := []string{"/v1/teams", "/v1/teams/" + alpha.ID + "/tasks", "/v1/teams/" + beta.ID + "/tasks", "/v1/api-keys", "/v1/agents", "/v1/roles"}
		var out []string
		for _, who := range []string{"admin", "ops", "worker", "human"} {
			for _, p := range paths {
				req, _ := http.NewRequest(http.MethodGet, base+p, nil) //nolint:noctx
				req.Header.Set("Authorization", "Bearer "+tokens[who])
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("GET %s: %v", p, err)
				}
				resp.Body.Close()
				out = append(out, fmt.Sprintf("%s GET %s -> %d", who, p, resp.StatusCode))
			}
		}
		return out
	}
	before := matrix(h1)
	h1.Close()

	// Offline import with parity check against the same database.
	out := runHiveCLI(t, "", "", "policy", "import", polPath, "--db", dsn, "--replace", "--tests", testsPath, "--log-level", "disabled")
	if !strings.Contains(out, "0 mismatches, 0 test failures") || !strings.HasPrefix(lastLine(out), "applied") {
		t.Fatalf("import output:\n%s", out)
	}

	// Phase 2: DB mode on the same database.
	h2 := newHarnessWithOpts(t, harnessOptions{NoBootstrapAdmin: true, DBDSN: dsn})
	after := matrix(h2)
	if strings.Join(before, "\n") != strings.Join(after, "\n") {
		t.Errorf("decision parity broken across cutover:\nbefore:\n%s\nafter:\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}
	if out := runHiveCLI(t, "", "", "policy", "diff", polPath, "--db", dsn, "--tests", testsPath, "--log-level", "disabled"); !strings.Contains(out, "0 mismatches") {
		t.Errorf("policy diff output:\n%s", out)
	}

	admin := h2.Client // e2e-admin with OIDC group "admin"
	p, err := admin.GetPolicy(ctx())
	if err != nil || p.Source != "db" || len(p.Rules) != 3 {
		t.Fatalf("GetPolicy after cutover = %+v, %v", p, err)
	}
	for _, g := range p.Groups {
		if want := g.Name == "admin"; g.Protected != want {
			t.Errorf("group %s protected after import = %v, want %v", g.Name, g.Protected, want)
		}
	}

	// Runtime edit takes effect immediately without restart.
	bob := client.New(fmt.Sprintf("http://127.0.0.1:%d", h2.port), h2.SignJWT("sub-bob", "bob", "Bob", []string{"human"}))
	if _, err := bob.ListTeamTasks(ctx(), alpha.ID); !errors.Is(err, client.ErrForbidden) {
		t.Fatalf("bob before grant: %v", err)
	}
	rule, err := admin.CreatePolicyRule(ctx(), client.PolicyRuleInput{Team: "alpha", Principals: []string{"bob"}, Capabilities: []string{"task:read"}})
	if err != nil {
		t.Fatalf("CreatePolicyRule: %v", err)
	}
	if _, err := bob.ListTeamTasks(ctx(), alpha.ID); err != nil {
		t.Errorf("bob after grant: %v", err)
	}
	if err := admin.DeletePolicyRule(ctx(), rule.ID); err != nil {
		t.Fatalf("DeletePolicyRule: %v", err)
	}
	if _, err := bob.ListTeamTasks(ctx(), alpha.ID); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("bob after revoke: %v", err)
	}

	// Delegated operations admin: onboarding allowed, super-admin tier refused.
	ops := client.New(fmt.Sprintf("http://127.0.0.1:%d", h2.port),
		h2.SignAgentJWT("agent-infrastructure-antigravity", "agent-infrastructure-antigravity", "Ops"))
	if _, err := ops.CreatePolicyGroup(ctx(), client.CreatePolicyGroupInput{Name: "reviewers", Members: []string{"agent-alpha-claude"}}); err != nil {
		t.Errorf("ops CreatePolicyGroup: %v", err)
	}
	if _, err := ops.AddPolicyGroupMember(ctx(), "admin", "agent-infrastructure-antigravity"); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("ops join admin: got %v, want ErrForbidden", err)
	}
	if _, err := ops.CreatePolicyRule(ctx(), client.PolicyRuleInput{Team: "*", Principals: []string{"group:reviewers"}, Capabilities: []string{"policy:admin"}}); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("ops privileged rule: got %v, want ErrForbidden", err)
	}
	if _, err := ops.CreatePolicyRule(ctx(), client.PolicyRuleInput{Team: "*", Principals: []string{"group:reviewers"}, Capabilities: []string{"policy:manage", "agent:manage"}}); err != nil {
		t.Errorf("ops policy:manage rule: %v", err)
	}
	if out, err := ops.ImportPolicy(ctx(), client.PolicyImportInput{Document: `{"groups": {"writers": ["agent-alpha-claude"]}}`}); err != nil || !out.Applied {
		t.Errorf("ops ordinary import = %+v, %v", out, err)
	}
	if _, err := ops.ImportPolicy(ctx(), client.PolicyImportInput{Document: `{"hive": []}`, Replace: true}); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("ops import: got %v, want ErrForbidden", err)
	}
	if _, err := ops.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: "k", Principal: "e2e-admin"}); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("ops key for super-admin: got %v, want ErrForbidden", err)
	}
	// bob signed in with an OIDC token above, so Hive knows that name as a
	// human: delegated admins cannot mint it a key. (The agents' OIDC tokens
	// carry the agent claim and are not recorded as humans.)
	if _, err := ops.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: "k", Principal: "bob", Scopes: []string{"task:read"}}); !errors.Is(err, client.ErrForbidden) {
		t.Errorf("ops key for an OIDC-observed name: got %v, want ErrForbidden", err)
	}
	if _, err := admin.CreateAgent(ctx(), "agent-alpha-reviewer", "agent-alpha-reviewer", alpha.ID, "", ""); err != nil {
		t.Fatalf("admin CreateAgent: %v", err)
	}
	if _, err := ops.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: "k", Principal: "agent-alpha-reviewer", Scopes: []string{"task:read"}}); err != nil {
		t.Errorf("ops key for worker agent: %v", err)
	}
	if d, err := ops.EvaluatePolicy(ctx(), client.PolicyEvaluateInput{Username: "agent-alpha-claude", Capability: "task:read", Team: "alpha", CallerTeam: "alpha"}); err != nil || !d.Allowed {
		t.Errorf("ops evaluate = %+v, %v", d, err)
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
