// SPDX-License-Identifier: Apache-2.0
package transfer_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/transfer"
)

func openMem(t *testing.T) domain.Store {
	t.Helper()
	s, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLead_ExportImportRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := openMem(t)
	for _, tm := range []*domain.Team{{ID: "t_a", Name: "alpha"}, {ID: "t_b", Name: "beta"}} {
		if err := src.CreateTeam(ctx, tm); err != nil {
			t.Fatal(err)
		}
	}
	// Names chosen so that file order (a-, m-, z-) is the reverse of the
	// required creation order (z-pm, then m-lead, then a-dev).
	for _, a := range []*domain.Agent{
		{ID: "ag_pm", Name: "z-pm", TeamID: "t_b"},
		{ID: "ag_lead", Name: "m-lead", TeamID: "t_a", LeadID: "ag_pm"},
		{ID: "ag_dev", Name: "a-dev", TeamID: "t_a", LeadID: "ag_lead"},
	} {
		if err := src.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if _, err := transfer.Export(ctx, transfer.NewDBDataSource(src), dir); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "agents", "a-dev.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "lead: m-lead"; !strings.Contains(string(b), want) {
		t.Errorf("a-dev.yaml missing %q:\n%s", want, b)
	}

	dst := openMem(t)
	if _, err := transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{}); err != nil {
		t.Fatalf("import: %v", err)
	}
	dev, _ := dst.LookupAgentByName(ctx, "a-dev")
	lead, _ := dst.LookupAgentByName(ctx, "m-lead")
	pm, _ := dst.LookupAgentByName(ctx, "z-pm")
	if dev.LeadID != lead.ID || lead.LeadID != pm.ID || pm.LeadID != "" {
		t.Errorf("imported leads: dev->%q lead->%q pm->%q", dev.LeadID, lead.LeadID, pm.LeadID)
	}

	// Upsert with the lead removed from the file clears it, keeping others.
	writeFile(t, filepath.Join(dir, "agents", "a-dev.yaml"), "name: a-dev\nteam: alpha\n")
	if _, err := transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{Upsert: true}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	dev, _ = dst.LookupAgentByName(ctx, "a-dev")
	lead, _ = dst.LookupAgentByName(ctx, "m-lead")
	if dev.LeadID != "" || lead.LeadID != pm.ID {
		t.Errorf("after upsert: dev->%q lead->%q", dev.LeadID, lead.LeadID)
	}
}

func TestLead_ImportResolvesExternalLead(t *testing.T) {
	ctx := context.Background()
	dst := openMem(t)
	if err := dst.CreateTeam(ctx, &domain.Team{ID: "t_a", Name: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := dst.CreateAgent(ctx, &domain.Agent{ID: "ag_boss", Name: "boss", TeamID: "t_a"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "agents", "worker.yaml"), "name: worker\nteam: alpha\nlead: boss\n")
	if _, err := transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{}); err != nil {
		t.Fatalf("import: %v", err)
	}
	w, err := dst.LookupAgentByName(ctx, "worker")
	if err != nil || w.LeadID != "ag_boss" {
		t.Errorf("worker = %+v, %v; want LeadID ag_boss", w, err)
	}
}

func TestLead_ImportRejectsCycles(t *testing.T) {
	cases := map[string]map[string]string{
		"self":       {"a": "name: a\nteam: alpha\nlead: a\n"},
		"two-node":   {"a": "name: a\nteam: alpha\nlead: b\n", "b": "name: b\nteam: alpha\nlead: a\n"},
		"three-node": {"a": "name: a\nteam: alpha\nlead: b\n", "b": "name: b\nteam: alpha\nlead: c\n", "c": "name: c\nteam: alpha\nlead: a\n"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dst := openMem(t)
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "teams", "alpha.yaml"), "name: alpha\n")
			for n, c := range files {
				writeFile(t, filepath.Join(dir, "agents", n+".yaml"), c)
			}
			_, err := transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{})
			if !errors.Is(err, domain.ErrCycleDetected) {
				t.Fatalf("got %v, want ErrCycleDetected", err)
			}
			// Validation happens before any writes.
			if teams, _ := dst.ListTeams(ctx); len(teams) != 0 {
				t.Errorf("teams written despite cycle: %d", len(teams))
			}
		})
	}
}
