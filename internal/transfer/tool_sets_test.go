// SPDX-License-Identifier: Apache-2.0
package transfer_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/transfer"
)

func TestToolSets_ExportImport(t *testing.T) {
	ctx := context.Background()
	src := openMem(t)
	set := &domain.ToolSet{Name: "media", Description: "Audio", ToolSetContent: domain.ToolSetContent{
		Packages: []domain.ToolPackage{{Name: "ffmpeg-free", Source: "rpmfusion"}},
		Binaries: []domain.ToolBinary{{Name: "tool", Version: "1.10", Arch: map[string]domain.ToolDownload{
			"arm64": {URL: "https://example.com/t", SHA256: strings.Repeat("12", 32), Path: "bin/t"}}}},
		Env:    map[string]string{"A": "yes"},
		Checks: []domain.ToolCheck{{Name: "runs", Script: "set -e\ntool --version\n"}},
	}}
	for _, err := range []error{
		src.CreateTeam(ctx, &domain.Team{ID: "t", Name: "alpha"}),
		src.PutToolSet(ctx, set),
		src.CreateAgent(ctx, &domain.Agent{ID: "a", Name: "dev", TeamID: "t", ToolSet: "media"}),
		src.AddToolSetImage(ctx, &domain.ToolSetImage{ToolSet: "media", SetRevision: 1, Runtime: "acp", NodeID: "n", Image: "i:1"}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	if res, err := transfer.Export(ctx, transfer.NewDBDataSource(src), dir); err != nil || res.ToolSets != 1 {
		t.Fatalf("export = %+v, %v", res, err)
	}

	dst := openMem(t)
	ds := transfer.NewDBDataSource(dst)
	if res, err := transfer.Import(ctx, ds, dir, transfer.ImportOptions{DryRun: true}); err != nil || res.ToolSets != 1 {
		t.Fatalf("dry run = %+v, %v", res, err)
	}
	if res, err := transfer.Import(ctx, ds, dir, transfer.ImportOptions{}); err != nil || res.ToolSets != 1 {
		t.Fatalf("import = %+v, %v", res, err)
	}
	got, err := dst.GetToolSet(ctx, "media")
	if err != nil || got.Description != "Audio" || got.Revision != 1 || !reflect.DeepEqual(got.ToolSetContent, set.ToolSetContent) {
		t.Errorf("set = %+v, %v", got, err)
	}
	if a, err := dst.LookupAgentByName(ctx, "dev"); err != nil || a.ToolSet != "media" {
		t.Errorf("agent = %+v, %v", a, err)
	}
	if images, err := dst.ListToolSetImages(ctx, "", ""); err != nil || len(images) != 0 {
		t.Errorf("images = %v, %v", images, err)
	}
	if _, err := transfer.Import(ctx, ds, dir, transfer.ImportOptions{}); err == nil {
		t.Error("a second import without upsert succeeded")
	}

	// An older export says nothing about tool sets, so it keeps the reference.
	old := t.TempDir()
	writeFile(t, filepath.Join(old, "teams", "alpha.yaml"), "name: alpha\n")
	writeFile(t, filepath.Join(old, "agents", "dev.yaml"), "name: dev\nteam: alpha\n")
	if _, err := transfer.Import(ctx, ds, old, transfer.ImportOptions{Upsert: true}); err != nil {
		t.Fatal(err)
	}
	if a, err := dst.LookupAgentByName(ctx, "dev"); err != nil || a.ToolSet != "media" {
		t.Errorf("agent = %+v, %v", a, err)
	}

	writeFile(t, filepath.Join(old, "agents", "dev.yaml"), "name: dev\nteam: alpha\ntool_set: gone\n")
	if _, err := transfer.Import(ctx, ds, old, transfer.ImportOptions{Upsert: true, DryRun: true}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing set err = %v", err)
	}
	for _, content := range []string{"name: x\nrun: make\n", "name: x\nenv: {PATH: /x}\n"} {
		writeFile(t, filepath.Join(old, "tool_sets", "x.yaml"), content)
		if _, err := transfer.Import(ctx, ds, old, transfer.ImportOptions{Upsert: true}); err == nil {
			t.Errorf("%q was imported", content)
		}
	}
}
