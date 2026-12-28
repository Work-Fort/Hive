// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestRoleGrants(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	ann, bob := domain.ActorNamed("ann"), domain.ActorNamed("bob")
	user := func(team, sub string) error {
		return s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: team, Kind: domain.MemberKindUser, Principal: sub})
	}
	mustDo(t,
		s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "t1"}), s.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "t2"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "t1"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "z"}), s.CreateRole(ctx, &domain.Role{ID: "r2", Name: "y", ParentID: "r1"}),
		s.CreateRole(ctx, &domain.Role{ID: "r3", Name: "x"}), user("t1", "u1"), user("t2", "u1"), user("t1", "u2"))
	last := int64(0)
	// step checks the roles of people and whether the revision changed.
	step := func(name string, bumps bool, err error, want map[string][]string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		dir, err := s.GetTeamDirectory(ctx)
		mustDo(t, err)
		if (dir.Revision > last) != bumps {
			t.Errorf("%s: revision %d -> %d, want bump %t", name, last, dir.Revision, bumps)
		}
		if last = dir.Revision; !reflect.DeepEqual(dir.UserRoleIDs, want) {
			t.Errorf("%s: roles %v, want %v", name, dir.UserRoleIDs, want)
		}
	}
	type roles = map[string][]string
	step("start", true, nil, roles{})
	step("grant", true, s.GrantUserRole(ctx, "u1", "r2", ann), roles{"u1": {"r2"}})
	step("again", false, s.GrantUserRole(ctx, "u1", "r2", bob), roles{"u1": {"r2"}})
	var by string
	mustDo(t, s.db.QueryRow("SELECT updated_by FROM user_roles").Scan(&by))
	if by != "ann" {
		t.Errorf("updated_by = %q", by)
	}
	step("team", true, s.GrantTeamRole(ctx, "t2", "r1", ann), roles{"u1": {"r1", "r2"}})
	step("same role", true, s.GrantTeamRole(ctx, "t1", "r2", ann), roles{"u1": {"r1", "r2"}, "u2": {"r2"}})
	step("same role again", false, s.GrantTeamRole(ctx, "t1", "r2", ann), roles{"u1": {"r1", "r2"}, "u2": {"r2"}})

	for name, c := range map[string]struct{ got, want error }{
		"agent":        {s.GrantUserRole(ctx, "a1", "r1", ann), domain.ErrInvalidRole},
		"no principal": {s.GrantUserRole(ctx, "", "r1", ann), domain.ErrInvalidRole},
		"space":        {s.GrantUserRole(ctx, "u1 ", "r1", ann), domain.ErrInvalidRole},
		"no role":      {s.GrantUserRole(ctx, "u1", "nope", ann), domain.ErrNotFound},
		"no team":      {s.GrantTeamRole(ctx, "nope", "r1", ann), domain.ErrNotFound},
		"no team role": {s.GrantTeamRole(ctx, "t1", "nope", ann), domain.ErrNotFound},
		"not direct":   {s.RevokeUserRole(ctx, "u1", "r1"), domain.ErrNotFound},
		"not on team":  {s.RevokeTeamRole(ctx, "t1", "r1"), domain.ErrNotFound},
	} {
		if !errors.Is(c.got, c.want) {
			t.Errorf("%s: %v, want %v", name, c.got, c.want)
		}
	}
	step("refused", false, nil, roles{"u1": {"r1", "r2"}, "u2": {"r2"}})

	step("more", true, errors.Join(s.GrantTeamRole(ctx, "t1", "r3", ann), s.GrantUserRole(ctx, "u2", "r3", ann)),
		roles{"u1": {"r1", "r2", "r3"}, "u2": {"r2", "r3"}})
	names := func(list []*domain.Role, err error) (out []string) {
		t.Helper()
		mustDo(t, err)
		for _, r := range list {
			out = append(out, r.ID+r.Name+r.ParentID)
		}
		return out
	}
	if got := names(s.ListTeamRoles(ctx, "t1")); !reflect.DeepEqual(got, []string{"r3x", "r2yr1"}) {
		t.Errorf("roles of t1 = %v", got)
	}
	if got := names(s.ListUserRoles(ctx, "u1")); !reflect.DeepEqual(got, []string{"r2yr1"}) {
		t.Errorf("roles of u1 = %v", got)
	}
	step("delete role", true, s.DeleteRole(ctx, "r3", ann), roles{"u1": {"r1", "r2"}, "u2": {"r2"}})
	step("leave", true, s.RemoveTeamMember(ctx, "t2", domain.MemberKindUser, "u1"), roles{"u1": {"r2"}, "u2": {"r2"}})
	step("join", true, user("t2", "u1"), roles{"u1": {"r1", "r2"}, "u2": {"r2"}})
	step("delete team", true, s.DeleteTeam(ctx, "t2", ann), roles{"u1": {"r2"}, "u2": {"r2"}})
	if _, err := s.ListTeamRoles(ctx, "t2"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("roles of a deleted team: %v", err)
	}
	var left int
	mustDo(t, s.db.QueryRow("SELECT COUNT(*) FROM team_roles WHERE team_id = 't2'").Scan(&left))
	if left != 0 {
		t.Errorf("%d grants of a deleted team left", left)
	}
	step("revoke", true, s.RevokeTeamRole(ctx, "t1", "r2"), roles{"u1": {"r2"}})
	step("revoke direct", true, s.RevokeUserRole(ctx, "u1", "r2"), roles{})
}
