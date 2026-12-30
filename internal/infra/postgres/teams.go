// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores; only the dialect hooks differ.

const teamCols = "id, name, slug, display_name, sharkfin_handle, roles_locked, memory, org_memory, created_seq, creation_history_digest, created_at, updated_at"

func scanTeam(row interface{ Scan(dest ...any) error }) (*domain.Team, error) {
	var t domain.Team
	var handle sql.NullString
	if err := row.Scan(&t.ID, &t.Name, &t.Slug, &t.DisplayName, &handle, &t.RolesLocked, &t.Memory, &t.OrgMemory,
		&t.CreatedSeq, &t.CreationHistoryDigest,
		tsScan{&t.CreatedAt}, tsScan{&t.UpdatedAt}); err != nil {
		return nil, err
	}
	t.SharkfinHandle = handle.String
	return &t, nil
}

// lockDirectory serializes directory writers. Take it before any other lock in
// the transaction so that writers cannot deadlock.
func lockDirectory(ctx context.Context, tx *sql.Tx) error {
	var rev int64
	if err := tx.QueryRowContext(ctx,
		"SELECT revision FROM directory_meta WHERE id = 1"+profileForUpdate).Scan(&rev); err != nil {
		return fmt.Errorf("lock team directory: %w", err)
	}
	return nil
}

// bumpDirectory increments the directory revision, which also locks it.
func bumpDirectory(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "UPDATE directory_meta SET revision = revision + 1 WHERE id = 1"); err != nil {
		return fmt.Errorf("bump directory revision: %w", err)
	}
	return nil
}

// withDirectoryTx runs fn in a transaction that bumps the directory revision and
// adds events to the authorization invalidation log.
func (s *Store) withDirectoryTx(ctx context.Context, fn func(tx *sql.Tx) error, events ...domain.AuthzInvalidation) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	if err := bumpDirectory(ctx, tx); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := s.commitInvalidating(ctx, tx, end, events...); err != nil {
		return fmt.Errorf("commit team directory change: %w", err)
	}
	return nil
}

// requireLiveTeam returns ErrNotFound when the team is missing or deleted.
func requireLiveTeam(ctx context.Context, q policyQuerier, id string) error {
	var one int
	err := q.QueryRowContext(ctx,
		policySQL("SELECT 1 FROM teams WHERE id = ? AND deleted_at IS NULL"), id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: team %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return fmt.Errorf("check team: %w", err)
	}
	return nil
}

// withLiveTeamTx runs fn in a transaction. When teamID is set, the team must be
// live and cannot be deleted before the transaction ends.
func (s *Store) withLiveTeamTx(ctx context.Context, teamID string, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	if teamID != "" {
		if err := lockDirectory(ctx, tx); err != nil {
			return err
		}
		if err := requireLiveTeam(ctx, tx, teamID); err != nil {
			return err
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

func teamConflict(err error, action string) error {
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: team name, slug or sharkfin handle is taken (deleted teams keep their name and slug)", domain.ErrAlreadyExists)
	}
	return fmt.Errorf("%s team: %w", action, err)
}

func (s *Store) CreateTeam(ctx context.Context, t *domain.Team) error {
	return s.withDirectoryTx(ctx, func(tx *sql.Tx) error { return insertTeam(ctx, tx, t) })
}

// readTeamHistoryTip returns the epoch of the directory, the number of the last
// team ever created and the history digest there.
func readTeamHistoryTip(ctx context.Context, tx *sql.Tx, lock string) (*domain.TeamCreationCheckpoint, error) {
	var c domain.TeamCreationCheckpoint
	if err := tx.QueryRowContext(ctx,
		"SELECT epoch, team_creation_seq, team_creation_digest FROM directory_meta WHERE id = 1"+lock).
		Scan(&c.Epoch, &c.Watermark, &c.WatermarkDigest); err != nil {
		return nil, fmt.Errorf("get team creation history: %w", err)
	}
	return &c, nil
}

// insertTeam adds t to the creation history. It requires a transaction that
// bumps the directory revision: the row lock of that makes creators wait for
// each other, so that the history has neither gaps nor forks.
func insertTeam(ctx context.Context, tx *sql.Tx, t *domain.Team) error {
	if err := t.Normalize(); err != nil {
		return err
	}
	if err := requireFreeHandle(ctx, tx, "projects", t.SharkfinHandle); err != nil {
		return err
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = now
	}
	tip, err := readTeamHistoryTip(ctx, tx, profileForUpdate)
	if err != nil {
		return err
	}
	t.CreatedSeq = tip.Watermark + 1
	t.CreationHistoryDigest = domain.NextTeamHistoryDigest(tip.WatermarkDigest, t.CreatedSeq, t.ID)
	if _, err := tx.ExecContext(ctx,
		policySQL("INSERT INTO teams ("+teamCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		t.ID, t.Name, t.Slug, t.DisplayName, nullableString(t.SharkfinHandle), t.RolesLocked, string(t.Memory.Effective()), string(t.OrgMemory),
		t.CreatedSeq, t.CreationHistoryDigest, t.CreatedAt.UTC(), t.UpdatedAt.UTC()); err != nil {
		return teamConflict(err, "insert")
	}
	if _, err := tx.ExecContext(ctx,
		policySQL("UPDATE directory_meta SET team_creation_seq = ?, team_creation_digest = ? WHERE id = 1"),
		t.CreatedSeq, t.CreationHistoryDigest); err != nil {
		return fmt.Errorf("advance team creation history: %w", err)
	}
	return nil
}

func (s *Store) getTeamBy(ctx context.Context, col, value string) (*domain.Team, error) {
	t, err := scanTeam(s.db.QueryRowContext(ctx,
		policySQL("SELECT "+teamCols+" FROM teams WHERE "+col+" = ? AND deleted_at IS NULL"), value))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: team with %s %q", domain.ErrNotFound, col, value)
	}
	if err != nil {
		return nil, fmt.Errorf("get team by %s: %w", col, err)
	}
	return t, nil
}

func (s *Store) GetTeam(ctx context.Context, id string) (*domain.Team, error) {
	return s.getTeamBy(ctx, "id", id)
}

func (s *Store) LookupTeamByName(ctx context.Context, name string) (*domain.Team, error) {
	return s.getTeamBy(ctx, "name", name)
}

func listTeams(ctx context.Context, q policyQuerier, orderBy string) ([]*domain.Team, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+teamCols+" FROM teams WHERE deleted_at IS NULL ORDER BY "+orderBy)
	if err != nil {
		return nil, fmt.Errorf("list teams: %w", err)
	}
	defer rows.Close()

	var teams []*domain.Team
	for rows.Next() {
		t, err := scanTeam(rows)
		if err != nil {
			return nil, fmt.Errorf("scan team: %w", err)
		}
		teams = append(teams, t)
	}
	return teams, rows.Err()
}

func (s *Store) ListTeams(ctx context.Context) ([]*domain.Team, error) {
	return listTeams(ctx, s.db, "name")
}

func (s *Store) UpdateTeam(ctx context.Context, id string, u domain.TeamUpdate) error {
	if err := u.Validate(); err != nil {
		return err
	}
	set := []string{"updated_at = ?"}
	args := []any{time.Now().UTC()}
	var events []domain.AuthzInvalidation
	if u.Name != nil {
		// Policy rules go by team name.
		events = append(events, policyInvalidation())
		set, args = append(set, "name = ?"), append(args, *u.Name)
	}
	if u.DisplayName != nil {
		set, args = append(set, "display_name = ?"), append(args, *u.DisplayName)
	}
	if u.SharkfinHandle != nil {
		set, args = append(set, "sharkfin_handle = ?"), append(args, nullableString(*u.SharkfinHandle))
	}
	if u.RolesLocked != nil {
		set, args = append(set, "roles_locked = ?"), append(args, policyBool(*u.RolesLocked))
	}
	if u.Memory != nil {
		set, args = append(set, "memory = ?"), append(args, string(u.Memory.Effective()))
	}
	if u.OrgMemory != nil {
		set, args = append(set, "org_memory = ?"), append(args, string(*u.OrgMemory))
	}
	return s.withDirectoryTx(ctx, func(tx *sql.Tx) error {
		if u.SharkfinHandle != nil {
			if err := requireFreeHandle(ctx, tx, "projects", *u.SharkfinHandle); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx,
			policySQL("UPDATE teams SET "+strings.Join(set, ", ")+" WHERE id = ? AND deleted_at IS NULL"),
			append(args, id)...)
		if err != nil {
			return teamConflict(err, "update")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: team %q", domain.ErrNotFound, id)
		}
		return nil
	}, events...)
}

func (s *Store) DeleteTeam(ctx context.Context, id string, actor domain.Actor) error {
	return s.withDirectoryTx(ctx, func(tx *sql.Tx) error {
		// Lock the row so in-flight inserts that reference it finish first.
		var locked string
		err := tx.QueryRowContext(ctx,
			policySQL("SELECT id FROM teams WHERE id = ? AND deleted_at IS NULL"+profileForUpdate), id).Scan(&locked)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: team %q", domain.ErrNotFound, id)
		}
		if err != nil {
			return fmt.Errorf("lock team: %w", err)
		}
		for _, table := range []string{"agents", "tasks"} {
			var count int
			if err := tx.QueryRowContext(ctx,
				policySQL("SELECT COUNT(*) FROM "+table+" WHERE team_id = ?"), id).Scan(&count); err != nil {
				return fmt.Errorf("count %s for team: %w", table, err)
			}
			if count > 0 {
				return fmt.Errorf("%w: team has %d %s", domain.ErrHasDependencies, count, table)
			}
		}
		var ownedRoles int
		if err := tx.QueryRowContext(ctx,
			policySQL("SELECT COUNT(*) FROM roles WHERE owner_team_id = ?"), id).Scan(&ownedRoles); err != nil {
			return fmt.Errorf("count roles of team: %w", err)
		}
		if ownedRoles > 0 {
			return fmt.Errorf("%w: team owns %d roles; move or delete them first", domain.ErrHasDependencies, ownedRoles)
		}
		var projectAgents int
		if err := tx.QueryRowContext(ctx, policySQL(
			"SELECT COUNT(*) FROM agents WHERE project IN (SELECT name FROM projects WHERE team_id = ?)"), id).Scan(&projectAgents); err != nil {
			return fmt.Errorf("count project agents for team: %w", err)
		}
		if projectAgents > 0 {
			return fmt.Errorf("%w: %d agents belong to projects of the team", domain.ErrHasDependencies, projectAgents)
		}
		if err := lockOwner(ctx, tx, "projects", "team_id", id); err != nil {
			return err
		}
		if _, err := deleteDocuments(ctx, tx, actor,
			"(d.team_id = ? OR d.project_id IN (SELECT id FROM projects WHERE team_id = ?))", id, id); err != nil {
			return err
		}
		// The row stays as a tombstone, so nothing cascades by itself.
		for _, q := range []string{
			"DELETE FROM team_members WHERE team_id = ?",
			"DELETE FROM team_roles WHERE team_id = ?",
			"DELETE FROM team_profiles WHERE team_id = ?",
			"DELETE FROM agent_permissions WHERE scope_team_id = ?",
			"DELETE FROM base_prompts WHERE team_id = ?",
			"DELETE FROM device_grants WHERE team_id = ?",
			"DELETE FROM projects WHERE team_id = ?",
		} {
			if _, err := tx.ExecContext(ctx, policySQL(q), id); err != nil {
				return fmt.Errorf("clear team data: %w", err)
			}
		}
		now := time.Now().UTC()
		if _, err := tx.ExecContext(ctx,
			policySQL("UPDATE teams SET deleted_at = ?, updated_at = ?, sharkfin_handle = NULL WHERE id = ?"),
			now, now, id); err != nil {
			return fmt.Errorf("delete team: %w", err)
		}
		return nil
	}, memberInvalidation(id, ""))
}

// effectiveMembersSQL unions explicit members with agents whose primary team
// has no explicit row for them, for all live teams.
const effectiveMembersSQL = `
SELECT team_id, kind, principal, username, can_hold_handle, explicit FROM (
    SELECT m.team_id, m.kind, m.principal, m.username, m.can_hold_handle, 1 AS explicit
    FROM team_members m
    UNION ALL
    SELECT a.team_id, 'agent', a.id, a.id, NULL, 0
    FROM agents a
    WHERE NOT EXISTS (
        SELECT 1 FROM team_members m
        WHERE m.team_id = a.team_id AND m.kind = 'agent' AND m.principal = a.id)
) AS members
WHERE team_id IN (SELECT id FROM teams WHERE deleted_at IS NULL)`

func queryMembers(ctx context.Context, q policyQuerier, query string, args ...any) ([]domain.TeamMember, error) {
	rows, err := q.QueryContext(ctx, policySQL(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list team members: %w", err)
	}
	defer rows.Close()
	var out []domain.TeamMember
	for rows.Next() {
		var m domain.TeamMember
		if err := rows.Scan(&m.TeamID, &m.Kind, &m.Principal, &m.Username,
			boolScan{&m.CanHoldHandle}, boolScan{&m.Explicit}); err != nil {
			return nil, fmt.Errorf("scan team member: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) ListTeamMembers(ctx context.Context, teamID string) ([]domain.TeamMember, error) {
	if err := requireLiveTeam(ctx, s.db, teamID); err != nil {
		return nil, err
	}
	return queryMembers(ctx, s.db, effectiveMembersSQL+" AND team_id = ? ORDER BY kind, principal", teamID)
}

func (s *Store) ListTeamMemberships(ctx context.Context, kind domain.MemberKind, principal string) ([]domain.TeamMember, error) {
	return queryMembers(ctx, s.db, effectiveMembersSQL+" AND kind = ? AND principal = ? ORDER BY team_id", string(kind), principal)
}

func (s *Store) UpsertTeamMember(ctx context.Context, m *domain.TeamMember) error {
	if err := m.Normalize(); err != nil {
		return err
	}
	return s.withDirectoryTx(ctx, func(tx *sql.Tx) error {
		if err := requireLiveTeam(ctx, tx, m.TeamID); err != nil {
			return err
		}
		if m.Kind == domain.MemberKindAgent {
			var one int
			err := tx.QueryRowContext(ctx, policySQL("SELECT 1 FROM agents WHERE id = ?"), m.Principal).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: agent %q", domain.ErrNotFound, m.Principal)
			}
			if err != nil {
				return fmt.Errorf("check member agent: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, policySQL(
			`INSERT INTO team_members (team_id, kind, principal, username, can_hold_handle, created_at)
			 VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT (team_id, kind, principal) DO UPDATE
			 SET username = excluded.username, can_hold_handle = excluded.can_hold_handle`),
			m.TeamID, string(m.Kind), m.Principal, m.Username, policyBool(m.CanHoldHandle), time.Now().UTC()); err != nil {
			return fmt.Errorf("upsert team member: %w", err)
		}
		m.Explicit = true
		return nil
	}, teamMemberInvalidation(m.TeamID, m.Kind, m.Principal))
}

func (s *Store) RemoveTeamMember(ctx context.Context, teamID string, kind domain.MemberKind, principal string) error {
	return s.withDirectoryTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			policySQL("DELETE FROM team_members WHERE team_id = ? AND kind = ? AND principal = ?"),
			teamID, string(kind), principal)
		if err != nil {
			return fmt.Errorf("remove team member: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: explicit %s member %q of team %q", domain.ErrNotFound, kind, principal, teamID)
		}
		if kind == domain.MemberKindAgent {
			return endIneligibleLeads(ctx, tx, principal)
		}
		return nil
	}, teamMemberInvalidation(teamID, kind, principal))
}

func (s *Store) GetTeamDirectory(ctx context.Context) (*domain.TeamDirectory, error) {
	tx, end, err := s.begin(ctx, policySnapshotTxOptions())
	if err != nil {
		return nil, fmt.Errorf("begin directory snapshot: %w", err)
	}
	defer end.Rollback() //nolint:errcheck

	dir := &domain.TeamDirectory{}
	if err := tx.QueryRowContext(ctx,
		"SELECT epoch, revision, team_creation_seq, team_creation_digest FROM directory_meta WHERE id = 1").
		Scan(&dir.Epoch, &dir.Revision, &dir.CreationWatermark, &dir.CreationDigest); err != nil {
		return nil, fmt.Errorf("get directory revision: %w", err)
	}
	teams, err := listTeams(ctx, tx, "slug")
	if err != nil {
		return nil, err
	}
	members, err := queryMembers(ctx, tx, effectiveMembersSQL+" ORDER BY kind, principal")
	if err != nil {
		return nil, err
	}
	byTeam := make(map[string][]domain.TeamMember, len(teams))
	for _, m := range members {
		byTeam[m.TeamID] = append(byTeam[m.TeamID], m)
	}
	if dir.UserRoleIDs, err = userRoleIDs(ctx, tx); err != nil {
		return nil, err
	}
	projects, err := tx.QueryContext(ctx, policySQL("SELECT "+projectCols+" FROM projects ORDER BY name"))
	if err != nil {
		return nil, fmt.Errorf("list directory projects: %w", err)
	}
	defer projects.Close()
	projectsByTeam := make(map[string][]domain.Project, len(teams))
	for projects.Next() {
		p, err := scanProject(projects)
		if err != nil {
			return nil, fmt.Errorf("scan directory project: %w", err)
		}
		projectsByTeam[p.TeamID] = append(projectsByTeam[p.TeamID], *p)
	}
	if err := projects.Err(); err != nil {
		return nil, fmt.Errorf("list directory projects: %w", err)
	}
	holders, err := handleHolders(ctx, tx)
	if err != nil {
		return nil, err
	}
	leads, err := projectLeads(ctx, tx, "")
	if err != nil {
		return nil, err
	}
	for _, list := range projectsByTeam {
		for i := range list {
			list[i].HandleHolders, list[i].Leads = holders[list[i].ID], leads[list[i].ID]
		}
	}
	for _, t := range teams {
		dir.Teams = append(dir.Teams, domain.DirectoryTeam{Team: *t, Members: byTeam[t.ID], Projects: projectsByTeam[t.ID]})
	}
	if err := end.Commit(); err != nil {
		return nil, fmt.Errorf("commit directory snapshot: %w", err)
	}
	return dir, nil
}

func (s *Store) GetTeamCreationCheckpoint(ctx context.Context, seq int64) (*domain.TeamCreationCheckpoint, error) {
	tx, end, err := s.begin(ctx, policySnapshotTxOptions())
	if err != nil {
		return nil, fmt.Errorf("begin team history snapshot: %w", err)
	}
	defer end.Rollback() //nolint:errcheck

	c, err := readTeamCheckpoint(ctx, tx, seq)
	if err != nil {
		return nil, err
	}
	if err := end.Commit(); err != nil {
		return nil, fmt.Errorf("commit team history snapshot: %w", err)
	}
	return c, nil
}

// readTeamCheckpoint: see domain.TeamStore.GetTeamCreationCheckpoint.
func readTeamCheckpoint(ctx context.Context, tx *sql.Tx, seq int64) (*domain.TeamCreationCheckpoint, error) {
	c, err := readTeamHistoryTip(ctx, tx, "")
	if err != nil {
		return nil, err
	}
	c.Seq = seq
	if seq == 0 {
		c.Digest = domain.TeamHistoryGenesis(c.Epoch)
	} else {
		// Deleted teams count: they keep their place in the history.
		err := tx.QueryRowContext(ctx,
			policySQL("SELECT creation_history_digest FROM teams WHERE created_seq = ?"), seq).Scan(&c.Digest)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: team number %d in the creation history", domain.ErrNotFound, seq)
		}
		if err != nil {
			return nil, fmt.Errorf("get team history digest: %w", err)
		}
	}
	return c, nil
}
