// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/handoffs_test.go.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestAgentHandoffStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if err := s.CreateTeam(ctx, &domain.Team{ID: "tm_1", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "a2"} {
		if err := s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm_1"}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := s.GetAgentHandoff(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get absent err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteAgentHandoff(ctx, "a1"); err != nil {
		t.Fatalf("delete absent: %v", err)
	}
	if _, err := s.PutAgentHandoff(ctx, "missing", "x"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("put for missing agent err = %v, want ErrNotFound", err)
	}

	before := time.Now().Add(-time.Second)
	first, err := s.PutAgentHandoff(ctx, "a1", "first")
	if err != nil {
		t.Fatal(err)
	}
	if first.AgentID != "a1" || first.Content != "first" || first.UpdatedAt.Location() != time.UTC ||
		first.UpdatedAt.Before(before) || first.UpdatedAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("put = %+v", first)
	}
	if _, err := s.PutAgentHandoff(ctx, "a2", "other"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	second, err := s.PutAgentHandoff(ctx, "a1", "second")
	if err != nil {
		t.Fatal(err)
	}
	if !second.UpdatedAt.After(first.UpdatedAt) {
		t.Fatalf("updated_at not advanced: %v -> %v", first.UpdatedAt, second.UpdatedAt)
	}

	// Reading twice returns the same handoff: it is never cleared on read.
	for range 2 {
		got, err := s.GetAgentHandoff(ctx, "a1")
		if err != nil || got.Content != "second" || !got.UpdatedAt.Equal(second.UpdatedAt) {
			t.Fatalf("get = %+v, %v", got, err)
		}
	}

	if err := s.DeleteAgentHandoff(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAgentHandoff(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get after delete err = %v", err)
	}
	if got, err := s.GetAgentHandoff(ctx, "a2"); err != nil || got.Content != "other" {
		t.Fatalf("other agent's handoff = %+v, %v", got, err)
	}

	// Deleting the agent removes its handoff.
	if err := s.DeleteAgent(ctx, "a2", domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAgentHandoff(ctx, "a2"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get after agent delete err = %v", err)
	}
}

func TestAgentHandoffsMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	seed, err := s.GetBasePrompt(ctx, domain.ShutdownHandoffPromptID)
	if err != nil {
		t.Fatal(err)
	}
	if seed.Name != "shutdown-handoff" || !seed.Enabled || !strings.Contains(seed.Content, "hive handoff set --content-file -") {
		t.Fatalf("seed = %+v", seed)
	}

	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 13); err != nil {
		t.Fatalf("down: %v", err)
	}
	// Raw SQL: the store expects the columns of the latest schema.
	var seeds int
	if err := s.db.QueryRow(policySQL("SELECT COUNT(*) FROM base_prompts WHERE id = ?"), seed.ID).Scan(&seeds); err != nil || seeds != 0 {
		t.Fatalf("seeds after down = %d, %v", seeds, err)
	}
	if _, err := s.db.Exec("SELECT 1 FROM agent_handoffs"); err == nil {
		t.Fatal("agent_handoffs still exists after down")
	}

	// An operator's existing row wins over the seed.
	if _, err := s.db.Exec(policySQL("INSERT INTO base_prompts (id, name, content, created_at, updated_at) VALUES (?, ?, ?, ?, ?)"),
		seed.ID, seed.Name, "custom", policyTS(seed.CreatedAt), policyTS(seed.UpdatedAt)); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("up: %v", err)
	}
	if got, err := s.GetBasePrompt(ctx, seed.ID); err != nil || got.Content != "custom" {
		t.Fatalf("after re-up = %+v, %v", got, err)
	}
}
