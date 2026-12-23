// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/tool_accounts_test.go.

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func newToolAccount(id, tool, name, ref string) *domain.ToolAccount {
	return &domain.ToolAccount{ID: id, Tool: tool, Name: name,
		Credential: domain.ToolCredentialSource{Kind: domain.ToolCredentialSourceFile, Ref: ref}}
}

func TestToolAccountStore(t *testing.T) {
	s := newReplacementStore(t) // agents a1 and a2
	ctx := context.Background()
	const idA, idB = "tac_00000000000000aa", "tac_00000000000000bb"

	a := newToolAccount(idA, "web-search.brave", "search", "brave-config")
	if err := s.CreateToolAccount(ctx, a); err != nil || a.CreatedAt.IsZero() {
		t.Fatalf("create = %+v, %v", a, err)
	}
	if err := s.CreateToolAccount(ctx, newToolAccount(idB, "web-search.brave", "search", "x")); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("duplicate name err = %v", err)
	}
	if err := s.CreateToolAccount(ctx, newToolAccount(idA, "web-search.brave", "other", "x")); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("duplicate ID err = %v", err)
	}
	if err := s.CreateToolAccount(ctx, newToolAccount("tac_x", "t", "n", "r")); !errors.Is(err, domain.ErrInvalidToolAccount) {
		t.Errorf("bad ID err = %v", err)
	}
	if err := s.CreateToolAccount(ctx, newToolAccount(idB, "web-search.gemini", "gemini", "google-search")); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetToolAccount(ctx, idA)
	if err != nil || got.Tool != a.Tool || got.Name != a.Name || got.Credential != a.Credential || !got.CreatedAt.Equal(a.CreatedAt) {
		t.Errorf("get = %+v, %v; want %+v", got, err, a)
	}
	if _, err := s.GetToolAccount(ctx, "tac_0000000000000000"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get missing err = %v", err)
	}
	if list, err := s.ListToolAccounts(ctx); err != nil || len(list) != 2 || list[0].ID != idB || list[1].ID != idA {
		t.Errorf("list = %+v, %v", list, err)
	}

	// The tool never changes.
	moved := *got
	moved.Tool = "other"
	if err := s.UpdateToolAccount(ctx, &moved); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("update tool err = %v", err)
	}
	got.Credential.Ref, got.Description = "brave-config-2", "renewed"
	if err := s.UpdateToolAccount(ctx, got); err != nil {
		t.Fatal(err)
	}
	got.Name = "gemini"
	if err := s.UpdateToolAccount(ctx, got); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("rename onto a taken name err = %v", err)
	}

	// Grants: only to existing accounts and agents; granting again keeps the first.
	for _, g := range []*domain.ToolGrant{{ToolAccountID: idA, AgentID: "nope"}, {ToolAccountID: "tac_0000000000000000", AgentID: "a1"}} {
		if err := s.PutToolGrant(ctx, g); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("grant %+v err = %v", g, err)
		}
	}
	first := &domain.ToolGrant{ToolAccountID: idA, AgentID: "a1", GrantedBy: "kaz"}
	if err := s.PutToolGrant(ctx, first); err != nil || first.GrantedAt.IsZero() {
		t.Fatalf("grant = %+v, %v", first, err)
	}
	again := &domain.ToolGrant{ToolAccountID: idA, AgentID: "a1", GrantedBy: "someone"}
	if err := s.PutToolGrant(ctx, again); err != nil || again.GrantedBy != "kaz" || !again.GrantedAt.Equal(first.GrantedAt) {
		t.Errorf("grant again = %+v, %v", again, err)
	}
	if err := s.PutToolGrant(ctx, &domain.ToolGrant{ToolAccountID: idB, AgentID: "a1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutToolGrant(ctx, &domain.ToolGrant{ToolAccountID: idA, AgentID: "a2"}); err != nil {
		t.Fatal(err)
	}
	b, err := s.ListToolBindings(ctx, "a1")
	if err != nil || len(b) != 2 || b[0].Tool != "web-search.brave" || b[0].ToolAccountID != idA || b[0].CredentialSource.Ref != "brave-config-2" ||
		b[1].ToolAccountID != idB || b[1].CredentialSource.Kind != domain.ToolCredentialSourceFile {
		t.Errorf("bindings = %+v, %v", b, err)
	}
	if grants, err := s.ListToolGrants(ctx, idA, ""); err != nil || len(grants) != 2 || grants[0].AgentID != "a1" || grants[1].AgentID != "a2" {
		t.Errorf("grants of A = %+v, %v", grants, err)
	}
	if grants, err := s.ListToolGrants(ctx, "", "a1"); err != nil || len(grants) != 2 {
		t.Errorf("grants of a1 = %+v, %v", grants, err)
	}

	// Revoke, then delete an agent and an account: their grants go with them.
	if err := s.DeleteToolGrant(ctx, idB, "a1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteToolGrant(ctx, idB, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoke again err = %v", err)
	}
	if b, err := s.ListToolBindings(ctx, "a1"); err != nil || len(b) != 1 || b[0].ToolAccountID != idA {
		t.Errorf("bindings after revoke = %+v, %v", b, err)
	}
	if err := s.DeleteAgent(ctx, "a2", domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	if grants, err := s.ListToolGrants(ctx, idA, ""); err != nil || len(grants) != 1 {
		t.Errorf("grants after agent delete = %+v, %v", grants, err)
	}
	if err := s.DeleteToolAccount(ctx, idA); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteToolAccount(ctx, idA); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete again err = %v", err)
	}
	if b, err := s.ListToolBindings(ctx, "a1"); err != nil || len(b) != 0 {
		t.Errorf("bindings after account delete = %+v, %v", b, err)
	}
	if grants, err := s.ListToolGrants(ctx, "", ""); err != nil || len(grants) != 0 {
		t.Errorf("grants after account delete = %+v, %v", grants, err)
	}

	// Model accounts never see tool accounts.
	if accounts, err := s.ListProviderAccounts(ctx); err != nil || len(accounts) != 0 {
		t.Errorf("model accounts = %+v, %v", accounts, err)
	}
}
