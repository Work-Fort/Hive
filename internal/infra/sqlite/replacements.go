// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/replacements.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const replacementCols = "id, agent_id, nexus_vm_id, target_revision, target_runtime, state, prev_image, prev_env, target_image, error, actor, source, prev_profile, prev_profile_saved, target_share, prev_shares, version, drain_started_at, drained_at, created_at, updated_at, hold_check, hold_id, resize"

// replacementTime scans a nullable timestamp; NULL leaves *t unchanged.
type replacementTime struct{ t *time.Time }

func (r replacementTime) Scan(src any) error {
	if src == nil {
		return nil
	}
	return profileTime(r).Scan(src)
}

// replacementTS maps the zero time to NULL.
func replacementTS(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return profileTS(t)
}

func scanReplacement(row interface{ Scan(dest ...any) error }) (*domain.AgentReplacement, error) {
	var r domain.AgentReplacement
	var prevEnv, prevProfile, prevShares, resize sql.NullString
	if err := row.Scan(&r.ID, &r.AgentID, &r.NexusVMID, &r.TargetRevision, &r.TargetRuntime, &r.State, &r.PrevImage, &prevEnv,
		&r.TargetImage, &r.Error, &r.Actor, &r.Source, &prevProfile, &r.PrevProfileSaved, &r.TargetShare, &prevShares, &r.Version, replacementTime{&r.DrainStartedAt}, replacementTime{&r.DrainedAt},
		replacementTime{&r.CreatedAt}, replacementTime{&r.UpdatedAt}, &r.HoldCheck, &r.HoldID, &resize); err != nil {
		return nil, err
	}
	if prevEnv.Valid {
		if json.Unmarshal([]byte(prevEnv.String), &r.PrevEnv) != nil {
			// Never wrap the decoder's error: it can quote the input.
			return nil, fmt.Errorf("replacement %s: prev_env is corrupt", r.ID)
		}
	}
	if prevProfile.Valid {
		var spec rolloutSpec
		if json.Unmarshal([]byte(prevProfile.String), &spec) != nil {
			return nil, fmt.Errorf("replacement %s: prev_profile is corrupt", r.ID)
		}
		r.PrevProfile = spec.toSpec()
	}
	if prevShares.Valid && json.Unmarshal([]byte(prevShares.String), &r.PrevShares) != nil {
		return nil, fmt.Errorf("replacement %s: prev_shares is corrupt", r.ID)
	}
	if resize.Valid && json.Unmarshal([]byte(resize.String), &r.Resize) != nil {
		return nil, fmt.Errorf("replacement %s: resize is corrupt", r.ID)
	}
	return &r, nil
}

func (s *Store) queryReplacements(ctx context.Context, where string, args ...any) ([]*domain.AgentReplacement, error) {
	rows, err := s.db.QueryContext(ctx, profileQ("SELECT "+replacementCols+" FROM agent_replacements WHERE "+where), args...)
	if err != nil {
		return nil, fmt.Errorf("list agent replacements: %w", err)
	}
	defer rows.Close()
	var out []*domain.AgentReplacement
	for rows.Next() {
		r, err := scanReplacement(rows)
		if err != nil {
			return nil, fmt.Errorf("scan agent replacement: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateAgentReplacement queues r, or returns the agent's pending replacement.
func (s *Store) CreateAgentReplacement(ctx context.Context, r *domain.AgentReplacement) (*domain.AgentReplacement, error) {
	now := profileTS(time.Now())
	prevProfile, err := encodePrevProfile(r.PrevProfile)
	if err != nil {
		return nil, err
	}
	// The pending row can start between the insert and the read, so try again.
	for range 3 {
		res, err := s.referringTo(r.AgentID).ExecContext(ctx, profileQ(
			`INSERT INTO agent_replacements (id, agent_id, nexus_vm_id, target_revision, target_image, state, actor, source,
			   prev_profile, prev_profile_saved, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (agent_id) WHERE state = 'pending' DO NOTHING`),
			r.ID, r.AgentID, r.NexusVMID, r.TargetRevision, r.TargetImage, r.Actor, r.Source, prevProfile, r.PrevProfileSaved, now, now)
		if err != nil {
			if isForeignKeyViolation(err) {
				return nil, fmt.Errorf("%w: agent %q", domain.ErrNotFound, r.AgentID)
			}
			return nil, fmt.Errorf("create agent replacement: %w", err)
		}
		where, arg := "agent_id = ? AND state = 'pending'", r.AgentID
		if n, _ := res.RowsAffected(); n == 1 {
			where, arg = "id = ?", r.ID
		} else if err := s.reusePendingReplacement(ctx, r, prevProfile, now); err != nil {
			return nil, err
		}
		got, err := s.queryReplacements(ctx, where, arg)
		if err != nil {
			return nil, err
		}
		if len(got) == 1 {
			return got[0], nil
		}
	}
	return nil, fmt.Errorf("%w: agent %q", domain.ErrReplacementConflict, r.AgentID)
}

// reusePendingReplacement makes the agent's pending replacement cover r too. The
// new version makes a worker that is just starting it read it again. A
// previous profile it recorded already stays: that is the one the agent runs.
func (s *Store) reusePendingReplacement(ctx context.Context, r *domain.AgentReplacement, prevProfile, now any) error {
	q, args := "source = ?, actor = ? WHERE source = 'tool_set' AND", []any{now, r.Source, r.Actor, r.AgentID}
	if r.Source == domain.ReplacementSourceToolSet {
		q, args = "target_image = ? WHERE", []any{now, r.TargetImage, r.AgentID}
	}
	_, err := s.db.ExecContext(ctx, profileQ(
		"UPDATE agent_replacements SET version = version + 1, updated_at = ?, "+q+" agent_id = ? AND state = 'pending'"), args...)
	if err != nil {
		return fmt.Errorf("reuse agent replacement: %w", err)
	}
	if !r.PrevProfileSaved {
		return nil
	}
	_, err = s.db.ExecContext(ctx, profileQ(
		`UPDATE agent_replacements SET version = version + 1, updated_at = ?, prev_profile = ?, prev_profile_saved = TRUE
		 WHERE agent_id = ? AND state = 'pending' AND NOT prev_profile_saved`), now, prevProfile, r.AgentID)
	if err != nil {
		return fmt.Errorf("reuse agent replacement: %w", err)
	}
	return nil
}

// UpdateAgentReplacement saves r if nobody else changed it.
func (s *Store) UpdateAgentReplacement(ctx context.Context, r *domain.AgentReplacement) error {
	var prevEnv any
	if r.PrevEnv != nil && !r.State.Terminal() {
		b, err := json.Marshal(r.PrevEnv)
		if err != nil {
			return fmt.Errorf("replacement %s: encode prev_env failed", r.ID)
		}
		prevEnv = string(b)
	}
	var prevShares any
	if r.PrevShares != nil {
		b, err := json.Marshal(r.PrevShares)
		if err != nil {
			return fmt.Errorf("replacement %s: encode prev_shares failed", r.ID)
		}
		prevShares = string(b)
	}
	var resize any
	if r.Resize != nil {
		b, err := json.Marshal(r.Resize)
		if err != nil {
			return fmt.Errorf("replacement %s: encode resize failed", r.ID)
		}
		resize = string(b)
	}
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, profileQ(
		`UPDATE agent_replacements SET nexus_vm_id = ?, target_revision = ?, target_runtime = ?, state = ?, prev_image = ?,
		 prev_env = ?, target_image = ?, target_share = ?, prev_shares = ?, error = ?, drain_started_at = ?, drained_at = ?, updated_at = ?, hold_check = ?, hold_id = ?, resize = ?, version = version + 1
		 WHERE id = ? AND version = ?`),
		r.NexusVMID, r.TargetRevision, r.TargetRuntime, string(r.State), r.PrevImage,
		prevEnv, r.TargetImage, r.TargetShare, prevShares, r.Error, replacementTS(r.DrainStartedAt), replacementTS(r.DrainedAt), profileTS(now),
		r.HoldCheck, r.HoldID, resize,
		r.ID, r.Version)
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: another replacement is in progress", domain.ErrReplacementConflict)
		}
		return fmt.Errorf("update agent replacement: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: replacement %s changed", domain.ErrReplacementConflict, r.ID)
	}
	r.Version++
	r.UpdatedAt = now
	return nil
}

// ListAgentReplacements returns the agent's replacements, newest first.
func (s *Store) ListAgentReplacements(ctx context.Context, agentID string, limit int) ([]*domain.AgentReplacement, error) {
	return s.queryReplacements(ctx, "agent_id = ? ORDER BY created_at DESC, id DESC LIMIT ?", agentID, limit)
}

// ListOpenReplacements returns unfinished replacements, the active one first.
func (s *Store) ListOpenReplacements(ctx context.Context) ([]*domain.AgentReplacement, error) {
	return s.queryReplacements(ctx,
		"state NOT IN ('applied', 'failed') ORDER BY CASE WHEN state = 'pending' THEN 1 ELSE 0 END, created_at, id")
}

// CountOpenReplacements counts unfinished replacements.
func (s *Store) CountOpenReplacements(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM agent_replacements WHERE state NOT IN ('applied', 'failed')").Scan(&n); err != nil {
		return 0, fmt.Errorf("count open replacements: %w", err)
	}
	return n, nil
}

// AcquireReplacementLock takes or renews the agent's lock. Lock times are whole
// seconds, which also keeps SQLite's text timestamps comparable.
func (s *Store) AcquireReplacementLock(ctx context.Context, agentID, holder, reason string, ttl time.Duration) (*domain.ReplacementLock, error) {
	for range 3 {
		now := time.Now().UTC().Truncate(time.Second)
		l := &domain.ReplacementLock{AgentID: agentID, Holder: holder, Reason: reason, ExpiresAt: now.Add(ttl).Truncate(time.Second), UpdatedAt: now}
		err := s.db.QueryRowContext(ctx, profileQ(
			`INSERT INTO agent_replacement_locks AS l (agent_id, holder, reason, expires_at, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT (agent_id) DO UPDATE SET holder = excluded.holder, reason = excluded.reason,
			   expires_at = excluded.expires_at, updated_at = excluded.updated_at,
			   created_at = CASE WHEN l.holder = excluded.holder THEN l.created_at ELSE excluded.created_at END
			 WHERE l.holder = excluded.holder OR l.expires_at <= excluded.updated_at
			 RETURNING created_at`),
			agentID, holder, reason, profileTS(l.ExpiresAt), profileTS(now), profileTS(now)).Scan(profileTime{&l.CreatedAt})
		if err == nil {
			return l, nil
		}
		if isForeignKeyViolation(err) {
			return nil, fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
		}
		if strings.Contains(err.Error(), domain.AgentFencedMessage) {
			return nil, fmt.Errorf("%w: %s", domain.ErrReplacementLocked, domain.AgentFencedMessage)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("acquire replacement lock: %w", err)
		}
		cur, err := s.GetReplacementLock(ctx, agentID)
		if err == nil {
			return cur, fmt.Errorf("%w by %s until %s", domain.ErrReplacementLocked, cur.Holder, cur.ExpiresAt.Format(time.RFC3339))
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		// It was released or expired in between: try again.
	}
	return nil, fmt.Errorf("%w: agent %q", domain.ErrReplacementConflict, agentID)
}

// GetReplacementLock returns the agent's unexpired lock.
func (s *Store) GetReplacementLock(ctx context.Context, agentID string) (*domain.ReplacementLock, error) {
	l := &domain.ReplacementLock{AgentID: agentID}
	err := s.db.QueryRowContext(ctx, profileQ(
		"SELECT holder, reason, expires_at, created_at, updated_at FROM agent_replacement_locks WHERE agent_id = ? AND expires_at > ?"),
		agentID, profileTS(time.Now().Truncate(time.Second))).
		Scan(&l.Holder, &l.Reason, profileTime{&l.ExpiresAt}, profileTime{&l.CreatedAt}, profileTime{&l.UpdatedAt})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: replacement lock for agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get replacement lock: %w", err)
	}
	return l, nil
}

// ReleaseReplacementLock drops the lock of holder, or of anyone with force.
func (s *Store) ReleaseReplacementLock(ctx context.Context, agentID, holder string, force bool) error {
	q, args := "DELETE FROM agent_replacement_locks WHERE agent_id = ?", []any{agentID}
	if !force {
		q, args = q+" AND holder = ?", append(args, holder)
	}
	res, err := s.db.ExecContext(ctx, profileQ(q), args...)
	if err != nil {
		return fmt.Errorf("release replacement lock: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 || force {
		return nil
	}
	cur, err := s.GetReplacementLock(ctx, agentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%w by %s until %s", domain.ErrReplacementLocked, cur.Holder, cur.ExpiresAt.Format(time.RFC3339))
}
