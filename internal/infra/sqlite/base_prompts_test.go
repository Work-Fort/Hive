// SPDX-License-Identifier: Apache-2.0
package sqlite_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestBasePrompts_SeededGuardrails(t *testing.T) {
	store := newTestStore(t)
	all, err := store.ListBasePrompts(context.Background())
	if err != nil {
		t.Fatalf("ListBasePrompts: %v", err)
	}
	byName := map[string]*domain.BasePrompt{}
	for _, b := range all {
		byName[b.Name] = b
	}
	g := byName["global-bounded-execution"]
	if g == nil || !g.Enabled || g.Priority != 0 || g.RuntimePattern != "" || g.Content == "" {
		t.Fatalf("global-bounded-execution seed = %+v", g)
	}
	if g.CreatedAt.IsZero() {
		t.Fatalf("seeded created_at not parsed")
	}
	n := byName["team-lead-neon"]
	if n == nil || !n.Enabled || n.RuntimePattern != "agy|antigravity*" {
		t.Fatalf("team-lead-neon seed = %+v", n)
	}
	if !n.Matches("google", "agy", "gemini-3-pro") || n.Matches("anthropic", "claude-cli", "claude-opus-5-5") {
		t.Fatalf("team-lead-neon runtime matching wrong")
	}
}

func TestBasePrompts_CRUD(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()

	b := &domain.BasePrompt{
		ID: "bp_test", Name: "opus-coding", ModelPattern: "claude-opus-*",
		Priority: 50, Enabled: true, Content: "be careful",
	}
	if err := store.CreateBasePrompt(ctx, b); err != nil {
		t.Fatalf("create: %v", err)
	}
	dup := *b
	dup.ID = "bp_dup"
	if err := store.CreateBasePrompt(ctx, &dup); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate name err = %v, want ErrAlreadyExists", err)
	}

	got, err := store.GetBasePrompt(ctx, "bp_test")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ModelPattern != "claude-opus-*" || got.Priority != 50 || !got.Enabled || got.Content != "be careful" {
		t.Fatalf("get = %+v", got)
	}

	off, priority, content, actor := false, 7, "updated", domain.ActorNamed("test")
	if _, err := store.UpdateBasePrompt(ctx, "bp_test", "", domain.BasePromptUpdate{Enabled: &off, Priority: &priority, Content: &content}, actor); err != nil {
		t.Fatalf("update: %v", err)
	}
	again, _ := store.GetBasePrompt(ctx, "bp_test")
	if again.Enabled || again.Priority != 7 || again.Content != "updated" {
		t.Fatalf("after update = %+v", again)
	}

	if _, err := store.UpdateBasePrompt(ctx, "missing", "", domain.BasePromptUpdate{Content: &content}, actor); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("update missing err = %v", err)
	}
	if err := store.DeleteBasePrompt(ctx, "bp_test", "", nil); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.GetBasePrompt(ctx, "bp_test"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("get after delete err = %v", err)
	}
	if err := store.DeleteBasePrompt(ctx, "bp_test", "", nil); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete missing err = %v", err)
	}
}
