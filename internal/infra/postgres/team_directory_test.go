// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func ptr(s string) *string { return &s }

func mustDo(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func memberStrings(ms []domain.TeamMember) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, fmt.Sprintf("%s:%s:%s:%t:%t", m.Kind, m.Principal, m.Username, m.CanHoldHandle, m.Explicit))
	}
	return out
}

func TestTeamSlugHandleAndTombstone(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	infra := &domain.Team{ID: "tm_1", Name: "Infra & Ops", SharkfinHandle: "infra"}
	mustDo(t, s.CreateTeam(ctx, infra))
	got, err := s.GetTeam(ctx, "tm_1")
	mustDo(t, err)
	if got.Slug != "infra-ops" || got.DisplayName != "Infra & Ops" || got.SharkfinHandle != "infra" || got.CreatedAt.IsZero() {
		t.Fatalf("team = %+v", got)
	}

	for _, bad := range []*domain.Team{
		{ID: "x", Name: "x", Slug: "Bad_Slug"}, {ID: "x", Name: "x", SharkfinHandle: "@x"}, {ID: "x", Name: " ", Slug: "x"},
	} {
		if err := s.CreateTeam(ctx, bad); !errors.Is(err, domain.ErrInvalidTeam) {
			t.Errorf("create %+v err = %v, want ErrInvalidTeam", bad, err)
		}
	}
	if err := s.CreateTeam(ctx, &domain.Team{ID: "tm_2", Name: "other", SharkfinHandle: "infra"}); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("duplicate handle err = %v", err)
	}

	mustDo(t, s.UpdateTeam(ctx, "tm_1", domain.TeamUpdate{Name: ptr("infra"), DisplayName: ptr("Infra")}))
	if got, _ = s.GetTeam(ctx, "tm_1"); got.Name != "infra" || got.DisplayName != "Infra" || got.Slug != "infra-ops" || got.SharkfinHandle != "infra" {
		t.Fatalf("updated team = %+v", got)
	}

	// Agents block deletion; scoped permissions, profiles and members do not.
	mustDo(t,
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "tm_1"}),
		s.CreateTeam(ctx, &domain.Team{ID: "tm_3", Name: "home"}),
		s.SeedPermissions(ctx, []string{"task:read"}),
		s.SetAgentPermissions(ctx, "a1", []domain.AgentPermission{{AgentID: "a1", PermissionID: "task:read", ScopeTeamID: "tm_1"}}),
		s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm_1", Kind: domain.MemberKindUser, Principal: "sub-1"}))
	if err := s.DeleteTeam(ctx, "tm_1"); !errors.Is(err, domain.ErrHasDependencies) {
		t.Fatalf("delete with agents err = %v", err)
	}
	mustDo(t,
		s.UpdateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "tm_3"}),
		s.DeleteTeam(ctx, "tm_1"))

	// The tombstone is invisible and unusable.
	_, getErr := s.GetTeam(ctx, "tm_1")
	_, lookupErr := s.LookupTeamByName(ctx, "infra")
	_, membersErr := s.ListTeamMembers(ctx, "tm_1")
	for i, err := range []error{
		getErr, lookupErr, membersErr,
		s.DeleteTeam(ctx, "tm_1"),
		s.UpdateTeam(ctx, "tm_1", domain.TeamUpdate{Name: ptr("back")}),
		s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm_1", Kind: domain.MemberKindUser, Principal: "sub-1"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a2", Name: "a2", TeamID: "tm_1"}),
		s.UpdateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "tm_1"}),
	} {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("tombstone operation %d err = %v, want ErrNotFound", i, err)
		}
	}
	if teams, err := s.ListTeams(ctx); err != nil || len(teams) != 1 {
		t.Fatalf("live teams = %v, %v", teams, err)
	}

	// Slug and name stay reserved; the handle is free again.
	for _, reuse := range []*domain.Team{{ID: "n", Name: "new", Slug: "infra-ops"}, {ID: "n", Name: "infra", Slug: "new"}} {
		if err := s.CreateTeam(ctx, reuse); !errors.Is(err, domain.ErrAlreadyExists) {
			t.Errorf("reuse %+v err = %v, want ErrAlreadyExists", reuse, err)
		}
	}
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "n", Name: "new", SharkfinHandle: "infra"}))
}

func TestEffectiveMembersAndRevision(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	last := int64(0)
	// step runs a change and checks whether it bumped the revision.
	step := func(name string, bumps bool, err error) *domain.TeamDirectory {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		dir, err := s.GetTeamDirectory(ctx)
		mustDo(t, err)
		if bumped := dir.Revision > last; bumped != bumps {
			t.Errorf("%s: revision %d -> %d, want bump %t", name, last, dir.Revision, bumps)
		}
		last = dir.Revision
		return dir
	}
	members := func(team string, want ...string) {
		t.Helper()
		got, err := s.ListTeamMembers(ctx, team)
		mustDo(t, err)
		if !slices.Equal(memberStrings(got), want) {
			t.Errorf("members of %s = %v, want %v", team, memberStrings(got), want)
		}
	}
	step("initial", true, nil)
	step("team z", true, s.CreateTeam(ctx, &domain.Team{ID: "z", Name: "z", Slug: "a-first"}))
	step("team b", true, s.CreateTeam(ctx, &domain.Team{ID: "b", Name: "b"}))
	step("create agent", true, s.CreateAgent(ctx, &domain.Agent{ID: "id1", Name: "bot", TeamID: "z"}))
	members("z", "agent:bot:bot:false:false")

	add := func(team string, kind domain.MemberKind, principal, username string, hold bool) error {
		return s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: team, Kind: kind, Principal: principal, Username: username, CanHoldHandle: hold})
	}
	step("grant handle", true, add("z", domain.MemberKindAgent, "bot", "", true))
	step("second team", true, add("b", domain.MemberKindAgent, "bot", "bot", false))
	step("user", true, add("z", domain.MemberKindUser, "iss|1/2", "alice", false))
	step("user changed", true, add("z", domain.MemberKindUser, "iss|1/2", "alicia", true))
	members("z", "agent:bot:bot:true:true", "user:iss|1/2:alicia:true:true")
	members("b", "agent:bot:bot:false:true")

	if err := add("z", domain.MemberKindAgent, "ghost", "", false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent err = %v", err)
	}
	for _, err := range []error{
		add("z", "robot", "x", "", false), add("z", domain.MemberKindUser, "", "", false),
		add("z", domain.MemberKindUser, "x ", "", false), add("z", domain.MemberKindAgent, "bot", "other", false),
	} {
		if !errors.Is(err, domain.ErrInvalidTeam) {
			t.Errorf("invalid member err = %v", err)
		}
	}
	step("failed changes", false, nil)

	step("agent metadata", false, s.UpdateAgent(ctx, &domain.Agent{ID: "id1", Name: "bot", TeamID: "z", Model: "m"}))
	step("rename agent", true, s.UpdateAgent(ctx, &domain.Agent{ID: "id1", Name: "bot2", TeamID: "z"}))
	members("z", "agent:bot2:bot2:true:true", "user:iss|1/2:alicia:true:true")
	step("move agent", true, s.UpdateAgent(ctx, &domain.Agent{ID: "id1", Name: "bot2", TeamID: "b"}))
	step("remove member", true, s.RemoveTeamMember(ctx, "z", domain.MemberKindAgent, "bot2"))
	members("z", "user:iss|1/2:alicia:true:true")
	step("remove explicit row", true, s.RemoveTeamMember(ctx, "b", domain.MemberKindAgent, "bot2"))
	members("b", "agent:bot2:bot2:false:false")
	if err := s.RemoveTeamMember(ctx, "b", domain.MemberKindAgent, "bot2"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("remove implicit member err = %v", err)
	}

	// A new agent with a deleted agent's name does not inherit memberships.
	step("grant again", true, add("z", domain.MemberKindAgent, "bot2", "", true))
	step("delete agent", true, s.DeleteAgent(ctx, "id1"))
	step("same name", true, s.CreateAgent(ctx, &domain.Agent{ID: "id2", Name: "bot2", TeamID: "b"}))
	members("z", "user:iss|1/2:alicia:true:true")

	dir := step("update team", true, s.UpdateTeam(ctx, "b", domain.TeamUpdate{SharkfinHandle: ptr("bees")}))
	if len(dir.Teams) != 2 || dir.Teams[0].Slug != "a-first" || dir.Teams[1].SharkfinHandle != "bees" ||
		len(dir.Teams[0].Members) != 1 || len(dir.Teams[1].Members) != 1 || !regexp.MustCompile("^[0-9a-f]{32}$").MatchString(dir.Epoch) {
		t.Fatalf("directory = %+v", dir)
	}
	if dir = step("delete team", true, s.DeleteTeam(ctx, "z")); len(dir.Teams) != 1 {
		t.Fatalf("directory after delete = %+v", dir)
	}
}

// Writers take the directory lock first, so they must never deadlock.
func TestDirectoryConcurrentWriters(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "a", Name: "a"}), s.CreateTeam(ctx, &domain.Team{ID: "b", Name: "b"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "x", Name: "x", TeamID: "a"}))
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for w := range 4 {
		wg.Go(func() {
			for i := range 10 {
				id := fmt.Sprintf("w%d-%d", w, i)
				errs <- s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "a", LeadID: "x"})
				errs <- s.UpdateAgent(ctx, &domain.Agent{ID: "x", Name: "x", TeamID: []string{"a", "b"}[i%2]})
				errs <- s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "b", Kind: domain.MemberKindAgent, Principal: id})
				errs <- s.DeleteAgent(ctx, id)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

func TestTeamDirectoryMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "gone", Name: "gone"}), s.DeleteTeam(ctx, "gone"))
	first, err := s.GetTeamDirectory(ctx)
	mustDo(t, err)

	goose.SetBaseFS(embedMigrations)
	mustDo(t, goose.SetDialect(gooseDialect), goose.DownTo(s.db, "migrations", 14))
	var n int
	mustDo(t, s.db.QueryRow("SELECT COUNT(*) FROM teams").Scan(&n))
	if n != 0 {
		t.Fatal("tombstone came back to life after down")
	}

	want := map[string]string{
		"t1": "core-team", "t_2": "t-2", "T_3": "t-3", "t-3": "team-742d33", "t4": "caf-x", "t5": "t5", "t-2": "team-742d32", "___": "team-5f5f5f",
	}
	for i, team := range [][2]string{
		{"t1", "Core Team"}, {"t_2", "core--team!"}, {"T_3", "***"}, {"t-3", "!!!"}, {"t4", " Café X "}, {"t5", "日本"}, {"t-2", "CORE TEAM"}, {"___", "---"},
	} {
		_, err := s.db.Exec(policySQL("INSERT INTO teams (id, name, created_at, updated_at) VALUES (?, ?, ?, ?)"),
			team[0], team[1], fmt.Sprintf("2026-01-01T00:00:%02dZ", i), "2026-01-01T00:00:00Z")
		mustDo(t, err)
	}
	mustDo(t, goose.Up(s.db, "migrations"))
	teams, err := s.ListTeams(ctx)
	mustDo(t, err)
	if len(teams) != len(want) {
		t.Fatalf("got %d teams, want %d", len(teams), len(want))
	}
	for _, team := range teams {
		if team.Slug != want[team.ID] || team.DisplayName != team.Name {
			t.Errorf("team %s (%q) = slug %q display %q, want slug %q", team.ID, team.Name, team.Slug, team.DisplayName, want[team.ID])
		}
		if s := domain.Slugify(team.Name); s != "" && s != "core-team" && s != team.Slug {
			t.Errorf("Slugify(%q) = %q differs from migration %q", team.Name, s, team.Slug)
		}
	}
	second, err := s.GetTeamDirectory(ctx)
	mustDo(t, err)
	if first.Epoch == second.Epoch {
		t.Error("epoch did not change after re-creating the directory")
	}
}
