// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestAppliedProfile(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if err := s.CreateTeam(ctx, &domain.Team{ID: "tm", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "a2"} {
		if err := s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm"}); err != nil {
			t.Fatal(err)
		}
	}

	// Nothing recorded: nil, also without a revision row.
	if a, err := s.GetAppliedProfile(ctx, "a1"); err != nil || a != nil {
		t.Fatalf("initial applied = %+v, %v", a, err)
	}
	if _, err := s.AdvanceProfileRevision(ctx, "a1", "h1", true, true); err != nil {
		t.Fatal(err)
	}
	if a, err := s.GetAppliedProfile(ctx, "a1"); err != nil || a != nil {
		t.Fatalf("applied with revision row only = %+v, %v", a, err)
	}

	// Recording keeps the revisions.
	at := time.Date(2026, 12, 18, 14, 40, 0, 0, time.UTC)
	if err := s.RecordAppliedProfile(ctx, &domain.AppliedProfile{
		AgentID: "a1", Revision: 1, Runtime: "adjutant-native", Model: "m", AppliedAt: at,
	}); err != nil {
		t.Fatal(err)
	}
	a, err := s.GetAppliedProfile(ctx, "a1")
	if err != nil || a == nil || a.Revision != 1 || a.Runtime != "adjutant-native" || a.Harness != "" || a.Model != "m" || !a.AppliedAt.Equal(at) {
		t.Fatalf("applied = %+v, %v", a, err)
	}
	if r, _ := s.GetProfileRevision(ctx, "a1"); r.ProfileRevision != 1 || r.RestartRequestedRevision != 1 || r.ResolvedHash != "h1" {
		t.Fatalf("revision after record = %+v", r)
	}

	// Without a revision row one is created with zero revisions; revision 0 is
	// a real report.
	if err := s.RecordAppliedProfile(ctx, &domain.AppliedProfile{AgentID: "a2", Revision: 0, Runtime: "adjutant-acp", Harness: "claude"}); err != nil {
		t.Fatal(err)
	}
	a, err = s.GetAppliedProfile(ctx, "a2")
	if err != nil || a == nil || a.Revision != 0 || a.Harness != "claude" || a.AppliedAt.IsZero() {
		t.Fatalf("applied a2 = %+v, %v", a, err)
	}
	if r, _ := s.GetProfileRevision(ctx, "a2"); r.ProfileRevision != 0 || r.ResolvedHash != "" {
		t.Fatalf("revision a2 = %+v", r)
	}
	// A later bump leaves the applied state alone.
	if _, err := s.AdvanceProfileRevision(ctx, "a2", "h", false, false); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.GetAppliedProfile(ctx, "a2"); a == nil || a.Revision != 0 {
		t.Fatalf("applied a2 after bump = %+v", a)
	}

	if err := s.RecordAppliedProfile(ctx, &domain.AppliedProfile{AgentID: "nobody", Revision: 1}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown agent err = %v", err)
	}
}

func TestAppliedProfile_MigrationDownUp(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateTeam(ctx, &domain.Team{ID: "tm", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "tm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AdvanceProfileRevision(ctx, "a1", "h1", true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAppliedProfile(ctx, &domain.AppliedProfile{AgentID: "a1", Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.db, "migrations", 28); err != nil {
		t.Fatalf("migrate down to 28: %v", err)
	}
	if _, err := s.db.Exec("SELECT applied_profile_revision FROM agent_profile_revisions"); err == nil {
		t.Error("applied_profile_revision still exists after down migration")
	}
	if err := goose.Up(s.db, "migrations"); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	if a, err := s.GetAppliedProfile(ctx, "a1"); err != nil || a != nil {
		t.Fatalf("applied after re-up = %+v, %v", a, err)
	}
	if r, _ := s.GetProfileRevision(ctx, "a1"); r.ProfileRevision != 1 {
		t.Fatalf("revision after re-up = %+v", r)
	}
}
