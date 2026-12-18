// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/verified_states.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// GetAgentVerifiedState returns the agent's last verified state.
func (s *Store) GetAgentVerifiedState(ctx context.Context, agentID string) (*domain.AgentVerifiedState, error) {
	st := &domain.AgentVerifiedState{AgentID: agentID}
	var spec sql.NullString
	err := s.db.QueryRowContext(ctx, profileQ(
		`SELECT verified_image, last_managed_image, verified_profile_spec, verified_profile_saved, verified_profile_revision,
		   verified_profile_hash, verified_at, verified_actor, verified_source, last_recovery_key, last_recovery_at,
		   last_recovery_replacement_id, updated_at
		 FROM agent_verified_states WHERE agent_id = ?`), agentID).
		Scan(&st.VerifiedImage, &st.LastManagedImage, &spec, &st.VerifiedProfileSaved, &st.VerifiedProfileRevision,
			&st.VerifiedProfileHash, profileTime{&st.VerifiedAt}, &st.VerifiedActor, &st.VerifiedSource, &st.LastRecoveryKey,
			replacementTime{&st.LastRecoveryAt}, &st.LastRecoveryReplacementID, profileTime{&st.UpdatedAt})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: verified state of agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get agent verified state: %w", err)
	}
	if spec.Valid {
		var stored rolloutSpec
		if json.Unmarshal([]byte(spec.String), &stored) != nil {
			// Never wrap the decoder's error: it can quote the input.
			return nil, fmt.Errorf("verified state of agent %s: verified_profile_spec is corrupt", agentID)
		}
		st.VerifiedProfile = stored.toSpec()
	}
	return st, nil
}

// UpsertAgentVerifiedState records st as the agent's verified baseline.
func (s *Store) UpsertAgentVerifiedState(ctx context.Context, st *domain.AgentVerifiedState) error {
	spec, err := encodePrevProfile(st.VerifiedProfile)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if st.VerifiedAt.IsZero() {
		st.VerifiedAt = now
	}
	_, err = s.db.ExecContext(ctx, profileQ(
		`INSERT INTO agent_verified_states (agent_id, verified_image, last_managed_image, verified_profile_spec,
		   verified_profile_saved, verified_profile_revision, verified_profile_hash, verified_at, verified_actor,
		   verified_source, last_recovery_key, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)
		 ON CONFLICT (agent_id) DO UPDATE SET verified_image = excluded.verified_image,
		   last_managed_image = excluded.last_managed_image, verified_profile_spec = excluded.verified_profile_spec,
		   verified_profile_saved = excluded.verified_profile_saved,
		   verified_profile_revision = excluded.verified_profile_revision,
		   verified_profile_hash = excluded.verified_profile_hash, verified_at = excluded.verified_at,
		   verified_actor = excluded.verified_actor, verified_source = excluded.verified_source,
		   last_recovery_key = '', updated_at = excluded.updated_at`),
		st.AgentID, st.VerifiedImage, st.LastManagedImage, spec, st.VerifiedProfileSaved, st.VerifiedProfileRevision,
		st.VerifiedProfileHash, profileTS(st.VerifiedAt), st.VerifiedActor, st.VerifiedSource, profileTS(now))
	if err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: agent %q", domain.ErrNotFound, st.AgentID)
		}
		return fmt.Errorf("upsert agent verified state: %w", err)
	}
	st.LastRecoveryKey, st.UpdatedAt = "", now
	return nil
}

// RecordAgentManagedImage sets the image Hive last placed on the agent's VM.
func (s *Store) RecordAgentManagedImage(ctx context.Context, agentID, image string) error {
	_, err := s.db.ExecContext(ctx, profileQ(
		"UPDATE agent_verified_states SET last_managed_image = ?, updated_at = ? WHERE agent_id = ?"),
		image, profileTS(time.Now()), agentID)
	if err != nil {
		return fmt.Errorf("record agent managed image: %w", err)
	}
	return nil
}

// RecordAgentRecoveryAttempt stores the change a recovery was queued for.
func (s *Store) RecordAgentRecoveryAttempt(ctx context.Context, agentID, key, replacementID string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, profileQ(
		`UPDATE agent_verified_states SET last_recovery_key = ?, last_recovery_at = ?, last_recovery_replacement_id = ?,
		   updated_at = ? WHERE agent_id = ?`),
		key, profileTS(at), replacementID, profileTS(time.Now()), agentID)
	if err != nil {
		return fmt.Errorf("record agent recovery attempt: %w", err)
	}
	return nil
}
