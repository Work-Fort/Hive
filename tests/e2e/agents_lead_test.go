// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func runHiveAs(t *testing.T, h *Harness, token string, args ...string) (string, error) {
	t.Helper()
	full := append(args, "--host", "127.0.0.1", "--port", fmt.Sprintf("%d", h.port), "--log-level", "disabled")
	cmd := exec.Command(hiveBin, full...)
	cmd.Env = append(os.Environ(), "HIVE_TOKEN="+token)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestAgentLead_CLIAndRESTTransfer(t *testing.T) {
	h := newHarness(t)
	c := h.Client
	tok := h.SignJWT("00000000-0000-0000-0000-000000000000", "e2e-admin", "E2E Admin", []string{"admin"})

	ta, err := c.CreateTeam(ctx(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	tb, err := c.CreateTeam(ctx(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	// Cross-team lead: pm (beta) <- lead (alpha).
	if _, err := c.CreateAgent(ctx(), "z-pm", "z-pm", tb.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateAgentWithInput(ctx(), client.CreateAgentInput{ID: "m-lead", Name: "m-lead", TeamID: ta.ID, LeadID: "z-pm"}); err != nil {
		t.Fatal(err)
	}

	// CLI create --lead.
	out, err := runHiveAs(t, h, tok, "agents", "create", "--id", "a-dev", "--name", "a-dev", "--team", ta.ID, "--lead", "m-lead", "--json")
	if err != nil {
		t.Fatalf("agents create: %v\n%s", err, out)
	}
	var dev client.Agent
	if err := json.Unmarshal([]byte(out), &dev); err != nil || dev.LeadID != "m-lead" {
		t.Fatalf("create --lead = %+v (%v): %s", dev, err, out)
	}

	// CLI update without --lead preserves; legacy client UpdateAgent preserves.
	if out, err := runHiveAs(t, h, tok, "agents", "update", "a-dev", "--model", "m2"); err != nil || !strings.Contains(out, "lead=m-lead") {
		t.Fatalf("update w/o --lead: %v\n%s", err, out)
	}
	if a, err := c.UpdateAgent(ctx(), "a-dev", "a-dev", ta.ID, "m3", ""); err != nil || a.LeadID != "m-lead" {
		t.Fatalf("legacy UpdateAgent: %+v %v", a, err)
	}

	// Cycle rejected (z-pm -> a-dev would close pm <- lead <- dev).
	if out, err := runHiveAs(t, h, tok, "agents", "update", "z-pm", "--lead", "a-dev"); err == nil {
		t.Fatalf("expected cycle rejection, got: %s", out)
	}

	// list --lead filter.
	out, err = runHiveAs(t, h, tok, "agents", "list", "--lead", "z-pm")
	if err != nil || !strings.Contains(out, "m-lead") || strings.Contains(out, "a-dev") {
		t.Fatalf("list --lead z-pm: %v\n%s", err, out)
	}

	// REST export, then REST import into a fresh daemon; leads resolve by name
	// even though file order (a-, m-, z-) is the reverse of creation order.
	exportDir := filepath.Join(t.TempDir(), "export")
	if out, err := runHiveAs(t, h, tok, "export", exportDir); err != nil {
		t.Fatalf("export: %v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(exportDir, "agents", "a-dev.yaml"))
	if err != nil || !strings.Contains(string(b), "lead: m-lead") {
		t.Fatalf("a-dev.yaml: %v\n%s", err, b)
	}

	// CLI update --lead "" clears (after export, so the exported lead stays;
	// before h2, which resets the shared schema on Postgres).
	if out, err := runHiveAs(t, h, tok, "agents", "update", "a-dev", "--lead", ""); err != nil || strings.Contains(out, "lead=") {
		t.Fatalf("update --lead \"\": %v\n%s", err, out)
	}

	h2 := newHarness(t)
	tok2 := h2.SignJWT("00000000-0000-0000-0000-000000000000", "e2e-admin", "E2E Admin", []string{"admin"})
	if out, err := runHiveAs(t, h2, tok2, "import", exportDir); err != nil {
		t.Fatalf("import: %v\n%s", err, out)
	}
	agents, err := h2.Client.ListAgents(ctx(), "")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	leads := map[string]string{}
	for _, a := range agents {
		ids[a.Name] = a.ID
		leads[a.Name] = a.LeadID
	}
	if leads["a-dev"] != ids["m-lead"] || leads["m-lead"] != ids["z-pm"] || leads["z-pm"] != "" || ids["a-dev"] == "" {
		t.Fatalf("imported leads = %v (ids %v)", leads, ids)
	}

}
