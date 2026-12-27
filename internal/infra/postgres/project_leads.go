// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between the sqlite and
// postgres stores. Everything that ends an assignment takes the directory lock
// first, so it can't race with SetProjectLeads.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// eligibleLeadSQL holds for agent a when it may lead project p: it is on, not
// being removed, and an effective member of the project's team.
const eligibleLeadSQL = `(a.enabled AND a.cleanup_fence = '' AND (a.team_id = p.team_id OR EXISTS (
	SELECT 1 FROM team_members m WHERE m.team_id = p.team_id AND m.kind = 'agent' AND m.principal = a.id)))`

// projectLeads returns the sorted Leads by project ID, of one project when
// projectID is set.
func projectLeads(ctx context.Context, q policyQuerier, projectID string) (map[string][]string, error) {
	query, args := `SELECT l.project_id, l.agent_id FROM project_leads l
		JOIN projects p ON p.id = l.project_id JOIN agents a ON a.id = l.agent_id WHERE `+eligibleLeadSQL, []any{}
	if projectID != "" {
		query, args = query+" AND l.project_id = ?", append(args, projectID)
	}
	rows, err := q.QueryContext(ctx, policySQL(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list project leads: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var project, agent string
		if err := rows.Scan(&project, &agent); err != nil {
			return nil, fmt.Errorf("scan project lead: %w", err)
		}
		out[project] = append(out[project], agent)
	}
	for _, ids := range out {
		slices.Sort(ids)
	}
	return out, rows.Err()
}

// GetProjectLeads: see domain.ProjectStore.
func (s *Store) GetProjectLeads(ctx context.Context, projectID string) (*domain.ProjectLeads, error) {
	tx, err := s.db.BeginTx(ctx, policySnapshotTxOptions())
	if err != nil {
		return nil, fmt.Errorf("begin leads snapshot: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	out := &domain.ProjectLeads{ProjectID: projectID}
	err = tx.QueryRowContext(ctx, policySQL("SELECT leads_revision FROM projects WHERE id = ?"), projectID).Scan(&out.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: project %q", domain.ErrNotFound, projectID)
	}
	if err != nil {
		return nil, fmt.Errorf("get leads revision: %w", err)
	}
	leads, err := projectLeads(ctx, tx, projectID)
	if err != nil {
		return nil, err
	}
	out.AgentIDs = leads[projectID]
	return out, nil
}

// SetProjectLeads: see domain.ProjectStore.
func (s *Store) SetProjectLeads(ctx context.Context, c domain.ProjectLeadsChange) (*domain.ProjectLeads, error) {
	want := slices.Clone(c.AgentIDs)
	slices.Sort(want)
	want = slices.Compact(want)
	out := &domain.ProjectLeads{ProjectID: c.ProjectID, AgentIDs: want}
	err := s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		// Being named is a use of the agent for good, also when the assignment
		// ends. A refusal below rolls it back. Agents are locked before the
		// project, as the first claim of an agent does.
		for _, id := range want {
			if _, err := tx.ExecContext(ctx, policySQL("UPDATE agents SET ever_used = TRUE WHERE id = ? AND NOT ever_used"), id); err != nil {
				return fmt.Errorf("mark project lead used: %w", err)
			}
		}
		var teamID string
		err := tx.QueryRowContext(ctx, policySQL("SELECT team_id, leads_revision FROM projects WHERE id = ?"+profileForUpdate), c.ProjectID).
			Scan(&teamID, &out.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: project %q", domain.ErrNotFound, c.ProjectID)
		}
		if err != nil {
			return fmt.Errorf("lock project: %w", err)
		}
		if teamID != c.TeamID || out.Revision != c.ExpectedRevision {
			return domain.ErrLeadsChanged
		}
		leads, err := projectLeads(ctx, tx, c.ProjectID)
		if err != nil {
			return err
		}
		have := leads[c.ProjectID]
		if c.CallerAgentID != "" && slices.Contains(want, c.CallerAgentID) && !slices.Contains(have, c.CallerAgentID) {
			return domain.ErrLeadSelfAssignment
		}
		for _, id := range want {
			var n int
			if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM agents a, projects p WHERE a.id = ? AND p.id = ? AND "+eligibleLeadSQL),
				id, c.ProjectID).Scan(&n); err != nil {
				return fmt.Errorf("check project lead: %w", err)
			}
			if n == 0 {
				return domain.ErrIneligibleLead
			}
		}
		if _, err := tx.ExecContext(ctx, policySQL("UPDATE projects SET ever_used = TRUE WHERE id = ? AND NOT ever_used"), c.ProjectID); err != nil {
			return fmt.Errorf("mark project used: %w", err)
		}
		if slices.Equal(want, have) {
			return nil
		}
		for _, id := range have {
			if slices.Contains(want, id) {
				continue
			}
			if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM project_leads WHERE project_id = ? AND agent_id = ?"), c.ProjectID, id); err != nil {
				return fmt.Errorf("remove project lead: %w", err)
			}
		}
		for _, id := range want {
			if slices.Contains(have, id) {
				continue
			}
			if err := insertProjectLead(ctx, tx, c.ProjectID, id, c.AssignedBy); err != nil {
				return err
			}
		}
		out.Revision++
		return leadsChanged(ctx, tx, c.ProjectID)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// insertProjectLead adds a row. The caller checks the agent and calls
// leadsChanged.
func insertProjectLead(ctx context.Context, tx *sql.Tx, projectID, agentID, by string) error {
	if _, err := tx.ExecContext(ctx, policySQL("INSERT INTO project_leads (project_id, agent_id, assigned_by, assigned_at) VALUES (?, ?, ?, ?)"),
		projectID, agentID, by, time.Now().UTC()); err != nil {
		return fmt.Errorf("insert project lead: %w", err)
	}
	return nil
}

// leadsChanged raises the revision of the project's Leads and that of the
// team directory, which shows them.
func leadsChanged(ctx context.Context, tx *sql.Tx, projectID string) error {
	if _, err := tx.ExecContext(ctx, policySQL("UPDATE projects SET leads_revision = leads_revision + 1 WHERE id = ?"), projectID); err != nil {
		return fmt.Errorf("raise leads revision: %w", err)
	}
	return bumpDirectory(ctx, tx)
}

// clearProjectLeads ends all assignments of a project that moves to another
// team. The revision rises also when there are none, so that no edit from
// before the move fits afterwards.
func clearProjectLeads(ctx context.Context, tx *sql.Tx, projectID string) error {
	if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM project_leads WHERE project_id = ?"), projectID); err != nil {
		return fmt.Errorf("clear project leads: %w", err)
	}
	return leadsChanged(ctx, tx, projectID)
}

// endIneligibleLeads ends, for good, the assignments that the agent is no
// longer eligible for. Call it in the transaction that turned the agent off,
// fenced it or changed its teams, after that change. The transaction must hold
// the directory lock.
func endIneligibleLeads(ctx context.Context, tx *sql.Tx, agentID string) error {
	return endLeads(ctx, tx, agentID, " AND NOT "+eligibleLeadSQL)
}

// endLeads ends the agent's assignments that match the condition where.
func endLeads(ctx context.Context, tx *sql.Tx, agentID, where string) error {
	projects, err := leadProjects(ctx, tx, agentID, where)
	if err != nil {
		return err
	}
	for _, id := range projects {
		if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM project_leads WHERE project_id = ? AND agent_id = ?"), id, agentID); err != nil {
			return fmt.Errorf("end project lead: %w", err)
		}
		if err := leadsChanged(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}

func leadProjects(ctx context.Context, tx *sql.Tx, agentID, where string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, policySQL(`SELECT l.project_id FROM project_leads l
		JOIN projects p ON p.id = l.project_id JOIN agents a ON a.id = l.agent_id WHERE l.agent_id = ?`+where+" ORDER BY l.project_id"), agentID)
	if err != nil {
		return nil, fmt.Errorf("list led projects: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan led project: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
