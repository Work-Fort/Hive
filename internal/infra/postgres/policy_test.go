// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestPolicyStore_CRUDAndRevision(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	rev0, err := s.GetPolicyRevision(ctx)
	if err != nil {
		t.Fatalf("GetPolicyRevision: %v", err)
	}
	snap, err := s.GetPolicySnapshot(ctx)
	if err != nil || len(snap.Groups) != 0 || len(snap.Rules) != 0 || snap.Revision != rev0 {
		t.Fatalf("empty snapshot = %+v, %v", snap, err)
	}

	bump := func(step string) {
		t.Helper()
		rev, err := s.GetPolicyRevision(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rev <= rev0 {
			t.Errorf("%s: revision %d did not increase past %d", step, rev, rev0)
		}
		rev0 = rev
	}

	g := &domain.PolicyGroup{Name: "ops", Description: "operators", Members: []string{"b", "a", "a"}}
	if err := s.CreatePolicyGroup(ctx, g); err != nil {
		t.Fatalf("CreatePolicyGroup: %v", err)
	}
	bump("create group")
	if err := s.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: "ops"}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("duplicate group err = %v", err)
	}
	got, err := s.GetPolicyGroup(ctx, "ops")
	if err != nil || len(got.Members) != 2 || got.Members[0] != "a" || got.Description != "operators" || got.Protected {
		t.Fatalf("GetPolicyGroup = %+v, %v", got, err)
	}
	got.Protected = true
	got.Description = "ops team"
	if err := s.UpdatePolicyGroup(ctx, got); err != nil {
		t.Fatalf("UpdatePolicyGroup: %v", err)
	}
	bump("update group")
	if err := s.UpdatePolicyGroup(ctx, &domain.PolicyGroup{Name: "missing"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update missing group err = %v", err)
	}
	if err := s.AddPolicyGroupMember(ctx, "ops", "c"); err != nil {
		t.Fatalf("AddPolicyGroupMember: %v", err)
	}
	bump("add member")
	if err := s.AddPolicyGroupMember(ctx, "ops", "c"); err != nil {
		t.Errorf("idempotent AddPolicyGroupMember: %v", err)
	}
	if err := s.AddPolicyGroupMember(ctx, "missing", "c"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("add member to missing group err = %v", err)
	}
	if err := s.RemovePolicyGroupMember(ctx, "ops", "a"); err != nil {
		t.Fatalf("RemovePolicyGroupMember: %v", err)
	}
	if err := s.RemovePolicyGroupMember(ctx, "ops", "zzz"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("remove missing member err = %v", err)
	}
	got, _ = s.GetPolicyGroup(ctx, "ops")
	if !got.Protected || got.Description != "ops team" || len(got.Members) != 2 || got.Members[0] != "b" || got.Members[1] != "c" {
		t.Errorf("group after edits = %+v", got)
	}

	r := &domain.PolicyRule{ID: "pr_1", Team: "self", Principals: []string{"group:ops"}, Capabilities: []string{"task:read"}, Description: "d"}
	if err := s.CreatePolicyRule(ctx, r); err != nil {
		t.Fatalf("CreatePolicyRule: %v", err)
	}
	bump("create rule")
	r.Capabilities = []string{"task:read", "task:write"}
	if err := s.UpdatePolicyRule(ctx, r); err != nil {
		t.Fatalf("UpdatePolicyRule: %v", err)
	}
	gotRule, err := s.GetPolicyRule(ctx, "pr_1")
	if err != nil || len(gotRule.Capabilities) != 2 || gotRule.Team != "self" || gotRule.Description != "d" {
		t.Errorf("GetPolicyRule = %+v, %v", gotRule, err)
	}
	rules, err := s.ListPolicyRules(ctx)
	if err != nil || len(rules) != 1 {
		t.Errorf("ListPolicyRules = %+v, %v", rules, err)
	}
	if err := s.DeletePolicyRule(ctx, "pr_1"); err != nil {
		t.Fatalf("DeletePolicyRule: %v", err)
	}
	if _, err := s.GetPolicyRule(ctx, "pr_1"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("deleted rule err = %v", err)
	}
	if err := s.DeletePolicyRule(ctx, "pr_1"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("double delete err = %v", err)
	}

	// Cascade: deleting a group removes its members.
	if err := s.DeletePolicyGroup(ctx, "ops"); err != nil {
		t.Fatalf("DeletePolicyGroup: %v", err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM policy_group_members").Scan(&n); err != nil || n != 0 {
		t.Errorf("orphaned members = %d, %v", n, err)
	}
	if err := s.DeletePolicyGroup(ctx, "ops"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("double delete group err = %v", err)
	}
	bump("delete group")
}

func TestPolicyStore_ReplacePolicyAtomic(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if err := s.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: "old", Members: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	rev, err := s.ReplacePolicy(ctx, &domain.PolicySnapshot{
		Groups: []domain.PolicyGroup{{Name: "admin", Protected: true, Members: []string{"root-admin"}}},
		Rules:  []domain.PolicyRule{{ID: "pr_a", Team: "*", Principals: []string{"group:admin"}, Capabilities: []string{"*"}}},
	})
	if err != nil {
		t.Fatalf("ReplacePolicy: %v", err)
	}
	snap, err := s.GetPolicySnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Revision != rev || len(snap.Groups) != 1 || snap.Groups[0].Name != "admin" || !snap.Groups[0].Protected ||
		len(snap.Groups[0].Members) != 1 || len(snap.Rules) != 1 || snap.Rules[0].Capabilities[0] != "*" {
		t.Fatalf("snapshot after replace = %+v", snap)
	}

	// A failing replace (duplicate rule IDs) must leave the previous policy intact.
	_, err = s.ReplacePolicy(ctx, &domain.PolicySnapshot{
		Rules: []domain.PolicyRule{
			{ID: "dup", Team: "*", Principals: []string{"a"}, Capabilities: []string{"task:read"}},
			{ID: "dup", Team: "*", Principals: []string{"b"}, Capabilities: []string{"task:read"}},
		},
	})
	if err == nil {
		t.Fatal("expected duplicate-ID replace to fail")
	}
	after, err := s.GetPolicySnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != rev || len(after.Rules) != 1 || after.Rules[0].ID != "pr_a" || len(after.Groups) != 1 {
		t.Errorf("failed replace was not atomic: %+v", after)
	}
}

func TestPolicyStore_MigrationDownUp(t *testing.T) {
	s := openPolicyTestStore(t)
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 8); err != nil {
		t.Fatalf("migrate down to 8: %v", err)
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM policy_rules").Scan(&n); err == nil {
		t.Error("policy_rules still exists after down migration")
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	if rev, err := s.GetPolicyRevision(context.Background()); err != nil || rev != 1 {
		t.Errorf("revision after re-up = %d, %v", rev, err)
	}
}
