// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between the sqlite and
// postgres stores; only the functions in policy_dialect.go differ.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// handoffRefMaxAge is how long a writer proof is kept while nothing revokes
// it. Every boot makes one, so that they don't pile up.
const handoffRefMaxAge = 90 * 24 * time.Hour

// randomToken returns prefix and n random bytes in hex.
func randomToken(prefix string, n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails
	return prefix + hex.EncodeToString(b)
}

func hashHandoffRef(ref string) string {
	sum := sha256.Sum256([]byte(ref))
	return hex.EncodeToString(sum[:])
}

// lockAgent locks the agent's row before anything that locks its agent_authz
// row. The order is always agents, then agent_authz; several agents are locked
// by ascending ID.
func lockAgent(ctx context.Context, tx *sql.Tx, agentID string) error {
	if err := lockAgentsTable(ctx, tx); err != nil {
		return err
	}
	var id string
	err := tx.QueryRowContext(ctx, policySQL("SELECT id FROM agents WHERE id = ?"+policyForNoKeyUpdate), agentID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return fmt.Errorf("lock agent: %w", err)
	}
	return nil
}

// lockAuthzGeneration returns the agent's authorization generation and keeps
// it from advancing until tx ends. The triggers of migration 066 advance it, and
// remove the agent's notes, in the transaction of each change that narrows what
// the agent may see.
//
// The agent's row is locked first, as in every change of an agent: writing a
// note also updates that row, and the triggers go from it to agent_authz.
func lockAuthzGeneration(ctx context.Context, tx *sql.Tx, agentID string) (int64, error) {
	if err := lockAgent(ctx, tx, agentID); err != nil {
		return 0, err
	}
	var gen int64
	err := tx.QueryRowContext(ctx,
		policySQL("SELECT authz_generation FROM agent_authz WHERE agent_id = ?"+policyForUpdate), agentID).Scan(&gen)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return 0, fmt.Errorf("lock authorization generation: %w", err)
	}
	return gen, nil
}

// MintHandoffContextRef: see domain.HandoffStore. Only a hash is stored.
func (s *Store) MintHandoffContextRef(ctx context.Context, agentID string) (string, error) {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	gen, err := lockAuthzGeneration(ctx, tx, agentID)
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		policySQL("DELETE FROM handoff_context_refs WHERE agent_id = ? AND created_at < ?"),
		agentID, policyTS(now.Add(-handoffRefMaxAge))); err != nil {
		return "", fmt.Errorf("remove old handoff proofs: %w", err)
	}
	ref := randomToken("hcr_", 32)
	if _, err := tx.ExecContext(ctx,
		policySQL("INSERT INTO handoff_context_refs (ref_hash, agent_id, source_session, authz_generation, created_at) VALUES (?, ?, ?, ?, ?)"),
		hashHandoffRef(ref), agentID, randomToken("hs_", 16), gen, policyTS(now)); err != nil {
		return "", fmt.Errorf("save handoff proof: %w", err)
	}
	if err := end.Commit(); err != nil {
		return "", fmt.Errorf("commit handoff proof: %w", err)
	}
	return ref, nil
}

// PutAgentHandoff: see domain.HandoffStore.
func (s *Store) PutAgentHandoff(ctx context.Context, w domain.HandoffWrite) (*domain.AgentHandoff, error) {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	gen, err := lockAuthzGeneration(ctx, tx, w.AgentID)
	if err != nil {
		return nil, err
	}
	h := &domain.AgentHandoff{AgentID: w.AgentID, Content: w.Content, UpdatedAt: time.Now().UTC().Truncate(time.Microsecond)}
	if w.ContextRef == "" {
		err = putUnverifiedHandoff(ctx, tx, h)
	} else {
		err = putVerifiedHandoff(ctx, tx, h, w.ContextRef, gen)
	}
	if err != nil {
		return nil, err
	}
	if err := end.Commit(); err != nil {
		return nil, fmt.Errorf("commit agent handoff: %w", err)
	}
	return h, nil
}

func putVerifiedHandoff(ctx context.Context, tx *sql.Tx, h *domain.AgentHandoff, ref string, gen int64) error {
	var valid bool
	if err := tx.QueryRowContext(ctx,
		policySQL("SELECT EXISTS (SELECT 1 FROM handoff_context_refs WHERE ref_hash = ? AND agent_id = ? AND authz_generation = ?)"),
		hashHandoffRef(ref), h.AgentID, gen).Scan(boolScan{&valid}); err != nil {
		return fmt.Errorf("check handoff proof: %w", err)
	}
	if !valid {
		return domain.ErrHandoffProofStale
	}
	h.NoteVersion = randomToken("nv_", 16)
	if _, err := tx.ExecContext(ctx, policySQL(
		`INSERT INTO agent_handoffs (agent_id, content, updated_at, verified, verified_generation, note_version) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (agent_id) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at, verified = excluded.verified,
		 verified_generation = excluded.verified_generation, note_version = excluded.note_version`),
		h.AgentID, h.Content, policyTS(h.UpdatedAt), policyBool(true), gen, h.NoteVersion); err != nil {
		return fmt.Errorf("put agent handoff: %w", err)
	}
	return deleteUnverifiedHandoff(ctx, tx, h.AgentID)
}

// putUnverifiedHandoff keeps the note of a client from before the proof apart
// from verified ones; nothing returns it.
func putUnverifiedHandoff(ctx context.Context, tx *sql.Tx, h *domain.AgentHandoff) error {
	required, err := handoffProofRequired(ctx, tx)
	if err != nil {
		return err
	}
	if required {
		return domain.ErrHandoffProofRequired
	}
	version, err := handoffVersion(ctx, tx, h.AgentID)
	if err != nil {
		return err
	}
	if version != "" {
		return fmt.Errorf("%w: it would replace a verified handoff", domain.ErrHandoffProofRequired)
	}
	if _, err := tx.ExecContext(ctx, policySQL(
		`INSERT INTO agent_handoffs_unverified (agent_id, content, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT (agent_id) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`),
		h.AgentID, h.Content, policyTS(h.UpdatedAt)); err != nil {
		return fmt.Errorf("put unverified agent handoff: %w", err)
	}
	return nil
}

// handoffVersion returns the version of the agent's verified note, "" when
// there is none.
func handoffVersion(ctx context.Context, tx *sql.Tx, agentID string) (string, error) {
	var version string
	err := tx.QueryRowContext(ctx, policySQL("SELECT note_version FROM agent_handoffs WHERE agent_id = ?"), agentID).Scan(&version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("get handoff version: %w", err)
	}
	return version, nil
}

func deleteUnverifiedHandoff(ctx context.Context, tx *sql.Tx, agentID string) error {
	if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM agent_handoffs_unverified WHERE agent_id = ?"), agentID); err != nil {
		return fmt.Errorf("delete unverified agent handoff: %w", err)
	}
	return nil
}

// GetAgentHandoff: see domain.HandoffStore.
func (s *Store) GetAgentHandoff(ctx context.Context, agentID string) (*domain.AgentHandoff, error) {
	var h domain.AgentHandoff
	err := s.db.QueryRowContext(ctx, policySQL(
		`SELECT h.agent_id, h.content, h.updated_at, h.note_version FROM agent_handoffs h
		 JOIN agent_authz a ON a.agent_id = h.agent_id AND a.authz_generation = h.verified_generation
		 WHERE h.agent_id = ? AND h.verified`), agentID).
		Scan(&h.AgentID, &h.Content, tsScan{&h.UpdatedAt}, &h.NoteVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: handoff for agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get agent handoff: %w", err)
	}
	return &h, nil
}

// DeleteAgentHandoff: see domain.HandoffStore.
func (s *Store) DeleteAgentHandoff(ctx context.Context, agentID, noteVersion string) error {
	tx, end, err := s.begin(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer end.Rollback() //nolint:errcheck
	if _, err := lockAuthzGeneration(ctx, tx, agentID); err != nil {
		return err
	}
	version, err := handoffVersion(ctx, tx, agentID)
	if err != nil {
		return err
	}
	switch {
	case version == "":
		err = deleteUnverifiedHandoff(ctx, tx, agentID)
	case version != noteVersion:
		return domain.ErrHandoffVersionMismatch
	default:
		if err := allowHandoffDelete(ctx, tx, version); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, policySQL("DELETE FROM agent_handoffs WHERE agent_id = ? AND note_version = ?"), agentID, version)
	}
	if err != nil {
		return fmt.Errorf("delete agent handoff: %w", err)
	}
	if err := end.Commit(); err != nil {
		return fmt.Errorf("commit agent handoff: %w", err)
	}
	return nil
}

func handoffProofRequired(ctx context.Context, q policyQuerier) (bool, error) {
	var required bool
	if err := q.QueryRowContext(ctx, "SELECT require_proof FROM handoff_settings WHERE id = 1").Scan(boolScan{&required}); err != nil {
		return false, fmt.Errorf("get handoff settings: %w", err)
	}
	return required, nil
}

// HandoffProofRequired: see domain.HandoffStore.
func (s *Store) HandoffProofRequired(ctx context.Context) (bool, error) {
	return handoffProofRequired(ctx, s.db)
}

// SetHandoffProofRequired: see domain.HandoffStore.
func (s *Store) SetHandoffProofRequired(ctx context.Context, required bool, actor domain.Actor) error {
	if _, err := s.db.ExecContext(ctx,
		policySQL("UPDATE handoff_settings SET require_proof = ?, updated_at = ?, updated_by = ? WHERE id = 1"),
		policyBool(required), policyTS(time.Now()), actor.Name()); err != nil {
		return fmt.Errorf("set handoff settings: %w", err)
	}
	return nil
}
