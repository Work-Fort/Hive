package transfer_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/transfer"
)

func TestImportRoundTrip(t *testing.T) {
	// Export from a seeded store
	srcStore, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer srcStore.Close()
	seedTestData(t, srcStore)

	dir := t.TempDir()
	srcDS := transfer.NewDBDataSource(srcStore)
	if _, err := transfer.Export(context.Background(), srcDS, dir); err != nil {
		t.Fatal(err)
	}

	// Import into a fresh store
	dstStore, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer dstStore.Close()

	dstDS := transfer.NewDBDataSource(dstStore)
	result, err := transfer.Import(context.Background(), dstDS, dir, transfer.ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if result.Teams != 1 {
		t.Errorf("teams = %d, want 1", result.Teams)
	}
	if result.Roles != 2 {
		t.Errorf("roles = %d, want 2", result.Roles)
	}
	if result.Agents != 1 {
		t.Errorf("agents = %d, want 1", result.Agents)
	}
	if result.Documents != 2 {
		t.Errorf("documents = %d, want 2", result.Documents)
	}
	if result.Tasks != 1 {
		t.Errorf("tasks = %d, want 1", result.Tasks)
	}
}

func TestImportConflictFails(t *testing.T) {
	s, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	seedTestData(t, s)

	dir := t.TempDir()
	ds := transfer.NewDBDataSource(s)
	if _, err := transfer.Export(context.Background(), ds, dir); err != nil {
		t.Fatal(err)
	}

	// Import into same store — should fail on conflicts
	_, err = transfer.Import(context.Background(), ds, dir, transfer.ImportOptions{})
	if err == nil {
		t.Fatal("expected conflict error, got nil")
	}
}

func TestImportUpsert(t *testing.T) {
	s, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	seedTestData(t, s)

	dir := t.TempDir()
	ds := transfer.NewDBDataSource(s)
	if _, err := transfer.Export(context.Background(), ds, dir); err != nil {
		t.Fatal(err)
	}

	// Import with upsert — should succeed
	result, err := transfer.Import(context.Background(), ds, dir, transfer.ImportOptions{Upsert: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Updated == 0 {
		t.Error("expected some updates with upsert")
	}
}

func TestImportDryRun(t *testing.T) {
	srcStore, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer srcStore.Close()
	seedTestData(t, srcStore)

	dir := t.TempDir()
	srcDS := transfer.NewDBDataSource(srcStore)
	if _, err := transfer.Export(context.Background(), srcDS, dir); err != nil {
		t.Fatal(err)
	}

	dstStore, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer dstStore.Close()

	dstDS := transfer.NewDBDataSource(dstStore)
	result, err := transfer.Import(context.Background(), dstDS, dir, transfer.ImportOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}

	// Dry run should report creates but not actually create
	if result.Teams != 1 {
		t.Errorf("teams = %d, want 1", result.Teams)
	}

	// Verify nothing was actually created
	teams, _ := dstDS.ListTeams(context.Background())
	if len(teams) != 0 {
		t.Errorf("expected 0 teams in store after dry run, got %d", len(teams))
	}
}

func TestImportValidationFailure(t *testing.T) {
	srcStore, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer srcStore.Close()
	seedTestData(t, srcStore)

	dir := t.TempDir()
	srcDS := transfer.NewDBDataSource(srcStore)
	if _, err := transfer.Export(context.Background(), srcDS, dir); err != nil {
		t.Fatal(err)
	}

	// Tamper with the exported task file: change status to an invalid value
	tasksDir := filepath.Join(dir, "tasks")
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no task files found")
	}
	taskFile := filepath.Join(tasksDir, entries[0].Name())
	data, err := os.ReadFile(taskFile)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(data), "status: pending", "status: bogus", 1)
	if tampered == string(data) {
		t.Fatal("failed to tamper with task file — status: pending not found")
	}
	if err := os.WriteFile(taskFile, []byte(tampered), 0644); err != nil {
		t.Fatal(err)
	}

	// Import into a fresh store — should fail with validation error
	dstStore, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer dstStore.Close()

	dstDS := transfer.NewDBDataSource(dstStore)
	_, err = transfer.Import(context.Background(), dstDS, dir, transfer.ImportOptions{})
	if err == nil {
		t.Fatal("expected validation error, got nil")
	}
	if !strings.Contains(err.Error(), "status") {
		t.Errorf("error should mention 'status': %v", err)
	}
}

func TestImportKeepsTeamSlugAndHandle(t *testing.T) {
	ctx := context.Background()
	src, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if err := src.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "Core", Slug: "legacy", DisplayName: "Core Team", SharkfinHandle: "core"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := transfer.Export(ctx, transfer.NewDBDataSource(src), dir); err != nil {
		t.Fatal(err)
	}

	dst, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	for _, opts := range []transfer.ImportOptions{{}, {Upsert: true}} {
		if _, err := transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, opts); err != nil {
			t.Fatal(err)
		}
		got, err := dst.LookupTeamByName(ctx, "Core")
		if err != nil || got.Slug != "legacy" || got.DisplayName != "Core Team" || got.SharkfinHandle != "core" {
			t.Fatalf("imported team = %+v, %v", got, err)
		}
	}

	// A slug cannot be changed by an import.
	other, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "Core"}); err != nil {
		t.Fatal(err)
	}
	_, err = transfer.Import(ctx, transfer.NewDBDataSource(other), dir, transfer.ImportOptions{Upsert: true})
	if err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("slug mismatch err = %v", err)
	}
}
