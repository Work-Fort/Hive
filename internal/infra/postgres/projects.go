// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/projects.go.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const projectCols = "id, name, team_id, memory, sharkfin_handle, created_at, updated_at"

func scanProject(row interface{ Scan(dest ...any) error }) (*domain.Project, error) {
	var p domain.Project
	var handle sql.NullString
	if err := row.Scan(&p.ID, &p.Name, &p.TeamID, &p.Memory, &handle, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.SharkfinHandle = handle.String
	return &p, nil
}

func (s *Store) CreateProject(ctx context.Context, p *domain.Project) error {
	return s.withLiveTeamTx(ctx, p.TeamID, func(tx *sql.Tx) error { return insertProject(ctx, tx, p) })
}

// insertProject requires a transaction in which p's team is checked.
func insertProject(ctx context.Context, tx *sql.Tx, p *domain.Project) error {
	if err := domain.ValidateProjectName(p.Name); err != nil {
		return err
	}
	if err := domain.ValidateProjectHandle(p.SharkfinHandle); err != nil {
		return err
	}
	now := time.Now().UTC()
	p.CreatedAt, p.UpdatedAt = now, now
	// Projects are listed in the team directory.
	if err := bumpDirectory(ctx, tx); err != nil {
		return err
	}
	if err := requireFreeHandle(ctx, tx, "teams", p.SharkfinHandle); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, policySQL("INSERT INTO projects ("+projectCols+") VALUES (?, ?, ?, ?, ?, ?, ?)"),
		p.ID, p.Name, p.TeamID, string(p.Memory.Effective()), nullableString(p.SharkfinHandle), now, now)
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: project %q", domain.ErrAlreadyExists, p.Name)
	}
	if err != nil {
		return fmt.Errorf("insert project: %w", err)
	}
	return nil
}

func (s *Store) getProjectBy(ctx context.Context, col, value string) (*domain.Project, error) {
	p, err := scanProject(s.db.QueryRowContext(ctx,
		policySQL("SELECT "+projectCols+" FROM projects WHERE "+col+" = ?"), value))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: project %q", domain.ErrNotFound, value)
	}
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}
	return p, nil
}

func (s *Store) GetProject(ctx context.Context, id string) (*domain.Project, error) {
	return s.getProjectBy(ctx, "id", id)
}

func (s *Store) LookupProjectByName(ctx context.Context, name string) (*domain.Project, error) {
	return s.getProjectBy(ctx, "name", name)
}

func (s *Store) ListProjects(ctx context.Context, teamID string) ([]*domain.Project, error) {
	q, args := "SELECT "+projectCols+" FROM projects", []any{}
	if teamID != "" {
		q, args = q+" WHERE team_id = ?", append(args, teamID)
	}
	rows, err := s.db.QueryContext(ctx, policySQL(q+" ORDER BY name"), args...)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	var out []*domain.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("scan project: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DeleteProject(ctx context.Context, id string, actor domain.Actor) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	if err := deleteProjectTx(ctx, tx, id, actor); err != nil {
		return err
	}
	return tx.Commit()
}

func deleteProjectTx(ctx context.Context, tx *sql.Tx, id string, actor domain.Actor) error {
	// Projects are listed in the team directory; the bump also takes the
	// directory lock first, as lockDirectory requires.
	if err := bumpDirectory(ctx, tx); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx, policySQL(
		"SELECT COUNT(*) FROM agents WHERE project = (SELECT name FROM projects WHERE id = ?)"), id).Scan(&n); err != nil {
		return fmt.Errorf("count project agents: %w", err)
	}
	if n > 0 {
		return fmt.Errorf("%w: %d agent(s) belong to project %q", domain.ErrHasDependencies, n, id)
	}
	if err := lockOwner(ctx, tx, "projects", "id", id); err != nil {
		return err
	}
	if _, err := deleteDocuments(ctx, tx, actor, "d.project_id = ?", id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, policySQL("DELETE FROM projects WHERE id = ?"), id)
	if isForeignKeyViolation(err) {
		return fmt.Errorf("%w: agents belong to project %q", domain.ErrHasDependencies, id)
	}
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: project %q", domain.ErrNotFound, id)
	}
	return nil
}

// UpdateProject renames and/or moves a project; an empty name or teamID keeps
// the current value. Agents refer to their project by name, so a rename is
// refused with ErrHasDependencies while agents belong to the project.
func (s *Store) UpdateProject(ctx context.Context, id, name, teamID string) (*domain.Project, error) {
	if name != "" {
		if err := domain.ValidateProjectName(name); err != nil {
			return nil, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	// Projects are listed in the team directory.
	if err := bumpDirectory(ctx, tx); err != nil {
		return nil, err
	}
	p, err := scanProject(tx.QueryRowContext(ctx,
		policySQL("SELECT "+projectCols+" FROM projects WHERE id = ?"+profileForUpdate), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: project %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}
	if name != "" && name != p.Name {
		var n int
		if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM agents WHERE project = ?"), p.Name).Scan(&n); err != nil {
			return nil, fmt.Errorf("count project agents: %w", err)
		}
		if n > 0 {
			return nil, fmt.Errorf("%w: %d agent(s) belong to project %q; rename refused", domain.ErrHasDependencies, n, p.Name)
		}
		p.Name = name
	}
	if teamID != "" && teamID != p.TeamID {
		if err := requireLiveTeam(ctx, tx, teamID); err != nil {
			return nil, err
		}
		p.TeamID = teamID
		if err := clearProjectLeads(ctx, tx, p.ID); err != nil {
			return nil, err
		}
	}
	p.UpdatedAt = time.Now().UTC()
	_, err = tx.ExecContext(ctx, policySQL("UPDATE projects SET name = ?, team_id = ?, updated_at = ? WHERE id = ?"),
		p.Name, p.TeamID, p.UpdatedAt, p.ID)
	if isUniqueViolation(err) {
		return nil, fmt.Errorf("%w: project %q", domain.ErrAlreadyExists, p.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("update project: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit tx: %w", err)
	}
	return p, nil
}

// SetProjectMemory sets the project's memory switch.
func (s *Store) SetProjectMemory(ctx context.Context, id string, mode domain.MemoryMode) (*domain.Project, error) {
	if _, err := domain.ParseMemoryMode(string(mode)); err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, policySQL("UPDATE projects SET memory = ?, updated_at = ? WHERE id = ?"),
		string(mode), time.Now().UTC(), id)
	if err != nil {
		return nil, fmt.Errorf("update project memory: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("%w: project %q", domain.ErrNotFound, id)
	}
	return s.GetProject(ctx, id)
}
