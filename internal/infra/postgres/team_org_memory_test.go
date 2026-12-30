// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

func TestTeamOrgMemory(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(id string, want domain.OrgMemoryMode) {
		t.Helper()
		team, err := s.GetTeam(ctx, id)
		must(err)
		byName, err := s.LookupTeamByName(ctx, team.Name)
		must(err)
		all, err := s.ListTeams(ctx)
		must(err)
		listed := domain.OrgMemoryMode("not listed")
		for _, l := range all {
			if l.ID == id {
				listed = l.OrgMemory
			}
		}
		if team.OrgMemory != want || byName.OrgMemory != want || listed != want {
			t.Errorf("org_memory of %s = %q, by name %q, listed %q, want %q", id, team.OrgMemory, byName.OrgMemory, listed, want)
		}
	}
	must(s.CreateTeam(ctx, &domain.Team{ID: "tm-dev", Name: "dev"}))
	must(s.CreateTeam(ctx, &domain.Team{ID: "tm-test", Name: "test", OrgMemory: domain.OrgMemoryNone}))
	check("tm-dev", domain.OrgMemoryFull)
	check("tm-test", domain.OrgMemoryNone)
	if err := s.CreateTeam(ctx, &domain.Team{ID: "tm-bad", Name: "bad", OrgMemory: "partial"}); !errors.Is(err, domain.ErrInvalidTeam) {
		t.Errorf("create with an invalid mode = %v", err)
	}

	name, bad, none := "tests", domain.OrgMemoryMode("NONE"), domain.OrgMemoryNone
	must(s.UpdateTeam(ctx, "tm-test", domain.TeamUpdate{Name: &name}))
	check("tm-test", domain.OrgMemoryNone)
	if err := s.UpdateTeam(ctx, "tm-dev", domain.TeamUpdate{OrgMemory: &bad}); !errors.Is(err, domain.ErrInvalidTeam) {
		t.Errorf("update to an invalid mode = %v", err)
	}
	check("tm-dev", domain.OrgMemoryFull)
	must(s.UpdateTeam(ctx, "tm-dev", domain.TeamUpdate{OrgMemory: &none}))
	check("tm-dev", domain.OrgMemoryNone)
}

func TestRestrictedAgentIDs(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	actor := domain.ActorNamed("test")
	for id, mode := range map[string]string{"full": "full", "none": "none", "unknown": "partial"} {
		must(s.CreateTeam(ctx, &domain.Team{ID: "tm-" + id, Name: id}))
		_, err := s.db.ExecContext(ctx, "UPDATE teams SET org_memory = '"+mode+"' WHERE id = 'tm-"+id+"'")
		must(err)
		must(s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm-" + id}))
	}
	check := func(when, id string, want bool) {
		t.Helper()
		got, err := s.IsRestrictedAgentID(ctx, id)
		must(err)
		if got != want {
			t.Errorf("%s: %s is restricted = %v", when, id, got)
		}
	}
	for _, id := range []string{"full", "none", "unknown"} {
		check("live", id, false)
	}

	// A refused transaction leaves the agent and no record.
	refused := errors.New("refused")
	err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		if err := tx.DeleteAgent(ctx, "none", actor); err != nil {
			t.Error(err)
		}
		if in, err := tx.IsRestrictedAgentID(ctx, "none"); err != nil || !in {
			t.Errorf("in the transaction: %v, %v", in, err)
		}
		return refused
	})
	if !errors.Is(err, refused) {
		t.Fatal(err)
	}
	check("rolled back", "none", false)
	if _, err := s.GetAgent(ctx, "none"); err != nil {
		t.Error(err)
	}

	for id, want := range map[string]bool{"full": false, "none": true, "unknown": true} {
		must(s.DeleteAgent(ctx, id, actor))
		check("deleted", id, want)
	}
	// From now on the team of the new agent decides.
	must(s.CreateAgent(ctx, &domain.Agent{ID: "none", Name: "none", TeamID: "tm-full"}))
	check("made again", "none", false)
	must(s.DeleteAgent(ctx, "none", actor))
	check("deleted from a full team", "none", false)
}
