// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/tool_sets_test.go.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func putToolSet(t *testing.T, s *Store, name, description string, packages ...string) *domain.ToolSet {
	t.Helper()
	ts := &domain.ToolSet{Name: name, Description: description}
	for _, p := range packages {
		ts.Packages = append(ts.Packages, domain.ToolPackage{Name: p})
	}
	if err := s.PutToolSet(context.Background(), ts); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetToolSet(context.Background(), name)
	if err != nil || got.Revision != ts.Revision || got.Description != description || len(got.Packages) != len(packages) ||
		got.CreatedAt.IsZero() {
		t.Fatalf("stored %+v, %v; put %+v", got, err, ts)
	}
	return got
}

func TestToolSetStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	for i, step := range []struct {
		description string
		packages    []string
		revision    int64
	}{
		{"", []string{"git"}, 1},
		{"", []string{"git"}, 1},
		{"new text", []string{"git"}, 1},
		{"new text", []string{"git", "jq"}, 2},
		{"", nil, 3},
		{"", nil, 3},
	} {
		if got := putToolSet(t, s, "base", step.description, step.packages...); got.Revision != step.revision {
			t.Errorf("step %d: revision %d, want %d", i, got.Revision, step.revision)
		}
	}
	// No entries and empty lists are the same content.
	empty := &domain.ToolSet{Name: "base", ToolSetContent: domain.ToolSetContent{Packages: []domain.ToolPackage{}, Env: map[string]string{}}}
	if err := s.PutToolSet(ctx, empty); err != nil || empty.Revision != 3 {
		t.Errorf("empty lists: revision %d, %v", empty.Revision, err)
	}
	if err := s.PutToolSet(ctx, &domain.ToolSet{Name: "No"}); !errors.Is(err, domain.ErrInvalidToolSet) {
		t.Errorf("invalid name err = %v", err)
	}
	putToolSet(t, s, "another", "")
	if list, err := s.ListToolSets(ctx); err != nil || len(list) != 2 || list[0].Name != "another" {
		t.Errorf("list = %v, %v", list, err)
	}

	a, err := s.GetAgent(ctx, "a1")
	if err != nil || a.ToolSet != "" {
		t.Fatalf("agent = %+v, %v", a, err)
	}
	a.ToolSet = "missing"
	if err := s.UpdateAgent(ctx, a); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing set err = %v", err)
	}
	if err := s.CreateAgent(ctx, &domain.Agent{ID: "a3", Name: "a3", TeamID: "tm_1", ToolSet: "missing"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("create with missing set err = %v", err)
	}
	a.ToolSet = "base"
	if err := s.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	if a, err = s.GetAgent(ctx, "a1"); err != nil || a.ToolSet != "base" || a.NexusVMID != "vm-a1" {
		t.Errorf("agent = %+v, %v", a, err)
	}
	if err := s.DeleteToolSet(ctx, "base"); !errors.Is(err, domain.ErrHasDependencies) {
		t.Errorf("delete while referenced err = %v", err)
	}
	a.ToolSet = ""
	if err := s.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteToolSet(ctx, "base"); err != nil {
		t.Errorf("delete: %v", err)
	}
	if err := s.DeleteToolSet(ctx, "base"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete again err = %v", err)
	}
	if _, err := s.GetToolSet(ctx, "base"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get deleted err = %v", err)
	}
}

func TestToolSetImageStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	putToolSet(t, s, "base", "", "git")
	putToolSet(t, s, "media", "", "ffmpeg-free")
	add := func(set, runtime, node, image string, revision int64) error {
		return s.AddToolSetImage(ctx, &domain.ToolSetImage{ToolSet: set, Runtime: runtime, NodeID: node, Image: image, SetRevision: revision, ReportedBy: "kim"})
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	current := func(want ...string) {
		t.Helper()
		reports, err := s.ListToolSetImages(ctx, "base", "")
		must(err)
		var got []string
		for _, i := range domain.CurrentToolSetImages(reports) {
			got = append(got, i.Runtime+"@"+i.NodeID+"="+i.Image)
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("current = %v, want %v", got, want)
		}
	}
	must(add("base", "ACP", "n1", "acp:1", 1))
	must(add("base", "acp", "n1", "acp:2", 1))
	must(add("base", "acp", "n2", "acp:1", 1))
	must(add("base", "openai", "n1", "openai:1", 1))
	current("acp@n1=acp:2", "acp@n2=acp:1", "openai@n1=openai:1")
	must(add("base", "acp", "n1", "acp:1", 1)) // back to the older one
	current("acp@n1=acp:1", "acp@n2=acp:1", "openai@n1=openai:1")

	for name, tc := range map[string]struct {
		err  error
		want error
	}{
		"other set":       {add("media", "acp", "n1", "acp:1", 1), domain.ErrAlreadyExists},
		"other runtime":   {add("base", "openai", "n2", "acp:1", 1), domain.ErrAlreadyExists},
		"missing set":     {add("nope", "acp", "n1", "acp:9", 1), domain.ErrNotFound},
		"future revision": {add("base", "acp", "n1", "acp:9", 2), domain.ErrInvalidToolSet},
		"no revision":     {add("base", "acp", "n1", "acp:9", 0), domain.ErrInvalidToolSet},
		"no node":         {add("base", "acp", "", "acp:9", 1), domain.ErrInvalidToolSet},
		"bad image":       {add("base", "acp", "n1", "acp 9", 1), domain.ErrInvalidToolSet},
	} {
		if !errors.Is(tc.err, tc.want) {
			t.Errorf("%s: err = %v", name, tc.err)
		}
	}

	// A failed image takes what is queued for it along, and nothing else.
	create := func(id, agent, source, image string) *domain.AgentReplacement {
		t.Helper()
		r, err := s.CreateAgentReplacement(ctx, &domain.AgentReplacement{ID: id, AgentID: agent, NexusVMID: "vm", Source: source, TargetImage: image, Actor: id})
		must(err)
		return r
	}
	create("r1", "a1", domain.ReplacementSourceToolSet, "acp:2")
	if r := create("r2", "a1", domain.ReplacementSourceToolSet, "acp:1"); r.ID != "r1" || r.TargetImage != "acp:1" || r.Version != 2 {
		t.Errorf("queued for a newer image: %+v", r)
	}
	create("r3", "a2", domain.ReplacementSourceToolSet, "openai:1")
	failed, err := s.FailToolSetImage(ctx, "acp:1", "it broke", "Not started")
	if err != nil || len(failed) != 1 || failed[0].ID != "r1" || failed[0].State != domain.ReplacementFailed || failed[0].Error != "Not started" {
		t.Fatalf("failed = %+v, %v", failed, err)
	}
	current("acp@n1=acp:2", "openai@n1=openai:1")
	if reports, err := s.ListToolSetImages(ctx, "", "acp:1"); err != nil || len(reports) != 3 || reports[0].Failed != "it broke" || reports[0].ReportedBy != "kim" || reports[0].ReportedAt.IsZero() {
		t.Errorf("history = %+v, %v", reports, err)
	}
	must(add("base", "acp", "n1", "acp:1", 1))
	current("acp@n1=acp:1", "openai@n1=openai:1")

	// Another request takes a tool_set replacement over, not the other way round.
	if r := create("r4", "a2", domain.ReplacementSourceManual, ""); r.ID != "r3" || r.Source != domain.ReplacementSourceManual || r.Actor != "r4" {
		t.Errorf("manual over tool_set = %+v", r)
	}
	if r := create("r5", "a2", domain.ReplacementSourceToolSet, "openai:1"); r.ID != "r3" || r.Source != domain.ReplacementSourceManual {
		t.Errorf("tool_set over manual = %+v", r)
	}
	if failed, err := s.FailToolSetImage(ctx, "openai:1", "x", "x"); err != nil || len(failed) != 0 {
		t.Errorf("a manual replacement was failed: %+v, %v", failed, err)
	}

	must(s.DeleteToolSet(ctx, "base"))
	if reports, err := s.ListToolSetImages(ctx, "", ""); err != nil || len(reports) != 0 {
		t.Errorf("reports of a deleted set = %v, %v", reports, err)
	}
}

func TestToolSetMigrationDown(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	putToolSet(t, s, "base", "", "git")
	a, err := s.GetAgent(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	a.ToolSet = "base"
	if err := s.UpdateAgent(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.AddToolSetImage(ctx, &domain.ToolSetImage{ToolSet: "base", Runtime: "acp", NodeID: "n1", Image: "acp:1", SetRevision: 1}); err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 20); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("up: %v", err)
	}
	if a, err := s.GetAgent(ctx, "a1"); err != nil || a.ToolSet != "" || a.NexusVMID != "vm-a1" {
		t.Errorf("agent = %+v, %v", a, err)
	}
	if list, err := s.ListToolSets(ctx); err != nil || len(list) != 0 {
		t.Errorf("sets = %v, %v", list, err)
	}
}
