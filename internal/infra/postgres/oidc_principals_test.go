// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/oidc_principals_test.go.

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestOIDCPrincipals_UpsertAndList(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	got, err := s.ListOIDCPrincipals(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty list = %v, %v", got, err)
	}
	if err := s.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{}); err == nil {
		t.Fatal("empty subject accepted")
	}

	t0 := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	if err := s.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{
		Subject: "sub-b", Username: "bob", DisplayName: "Bob B", Groups: []string{"ops", " admin", "ops", ""}, LastSeenAt: t0,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-a", LastSeenAt: t0}); err != nil {
		t.Fatal(err)
	}
	got, err = s.ListOIDCPrincipals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Subject != "sub-a" || got[1].Subject != "sub-b" {
		t.Fatalf("list = %+v", got)
	}
	if got[0].Groups == nil || len(got[0].Groups) != 0 {
		t.Fatalf("groups of sub-a = %#v, want empty", got[0].Groups)
	}
	if got[0].DisplayName != "" {
		t.Fatalf("display name of sub-a = %q, want empty", got[0].DisplayName)
	}
	if got[1].Username != "bob" || got[1].DisplayName != "Bob B" || !slices.Equal(got[1].Groups, []string{"admin", "ops"}) || !got[1].LastSeenAt.Equal(t0) {
		t.Fatalf("sub-b = %+v", got[1])
	}

	t1 := t0.Add(time.Hour)
	if err := s.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{
		Subject: "sub-b", Username: "robert", DisplayName: "Robert B", Groups: []string{"dev"}, LastSeenAt: t1,
	}); err != nil {
		t.Fatal(err)
	}
	got, err = s.ListOIDCPrincipals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Username != "robert" || got[1].DisplayName != "Robert B" || !slices.Equal(got[1].Groups, []string{"dev"}) || !got[1].LastSeenAt.Equal(t1) {
		t.Fatalf("after update = %+v", got)
	}
}

func TestOIDCPrincipalsMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 27); err != nil {
		t.Fatalf("down to 27: %v", err)
	}
	if _, err := s.ListOIDCPrincipals(ctx); err == nil {
		t.Fatal("oidc_principals still present after down migration")
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("up: %v", err)
	}
	if err := s.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-x", Username: "x"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListOIDCPrincipals(ctx)
	if err != nil || len(got) != 1 || got[0].LastSeenAt.IsZero() {
		t.Fatalf("after up = %+v, %v", got, err)
	}
}

func TestOIDCPrincipalDisplayNameMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	if err := s.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-d", Username: "dee", DisplayName: "Dee D", LastSeenAt: t0}); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 31); err != nil {
		t.Fatalf("down to 31: %v", err)
	}
	if _, err := s.ListOIDCPrincipals(ctx); err == nil {
		t.Fatal("display_name still present after down migration")
	}
	var username string
	if err := s.db.QueryRowContext(ctx, "SELECT username FROM oidc_principals WHERE subject = 'sub-d'").Scan(&username); err != nil || username != "dee" {
		t.Fatalf("row after down = %q, %v", username, err)
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("up: %v", err)
	}
	got, err := s.ListOIDCPrincipals(ctx)
	if err != nil || len(got) != 1 || got[0].Username != "dee" || got[0].DisplayName != "" {
		t.Fatalf("after up = %+v, %v", got, err)
	}
}
