// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores.

func inClause(n int) string {
	return "(" + strings.TrimSuffix(strings.Repeat("?,", n), ",") + ")"
}

// RecordLoadedDocuments: see domain.DocumentStore.
func (s *Store) RecordLoadedDocuments(ctx context.Context, agentID string, documentIDs []string, at time.Time) (bool, error) {
	ids := slices.Clone(documentIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	nums, err := s.currentVersions(ctx, ids)
	if err != nil {
		return false, err
	}

	h := sha256.New()
	items := make([]domain.LoadedDocument, 0, len(ids))
	for _, id := range ids {
		n, ok := nums[id]
		if !ok {
			continue // not a versioned document
		}
		fmt.Fprintf(h, "%s\x00%d\n", id, n)
		items = append(items, domain.LoadedDocument{DocumentID: id, Number: n})
	}
	hash := hex.EncodeToString(h.Sum(nil))

	var last sql.NullString
	var lastSeq sql.NullInt64
	err = s.db.QueryRowContext(ctx, policySQL(
		"SELECT set_hash, seq FROM agent_loaded_sets WHERE agent_id = ? ORDER BY seq DESC LIMIT 1"), agentID).Scan(&last, &lastSeq)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("last loaded set: %w", err)
	}
	// An empty set counts once there was another: the agent no longer has those.
	if last.String == hash || (!last.Valid && len(items) == 0) {
		return false, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	seq := lastSeq.Int64 + 1
	// A concurrent recorder of the same seq loses on the primary key.
	if _, err := tx.ExecContext(ctx, policySQL(
		"INSERT INTO agent_loaded_sets (agent_id, seq, set_hash, recorded_at) VALUES (?, ?, ?, ?)"),
		agentID, seq, hash, at.UTC()); err != nil {
		if isUniqueViolation(err) {
			return false, nil
		}
		return false, fmt.Errorf("record loaded set: %w", err)
	}
	for _, it := range items {
		if _, err := tx.ExecContext(ctx, policySQL(
			"INSERT INTO agent_loaded_documents (agent_id, seq, document_id, number) VALUES (?, ?, ?, ?)"),
			agentID, seq, it.DocumentID, it.Number); err != nil {
			return false, fmt.Errorf("record loaded document: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	return true, nil
}

// currentVersions returns the current version number of each document in ids
// that has versions.
func (s *Store) currentVersions(ctx context.Context, ids []string) (map[string]int, error) {
	nums := map[string]int{}
	if len(ids) == 0 {
		return nums, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, policySQL(
		"SELECT document_id, MAX(number) FROM document_revisions WHERE document_id IN "+inClause(len(ids))+" GROUP BY document_id"), args...)
	if err != nil {
		return nil, fmt.Errorf("current document versions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("scan document version: %w", err)
		}
		nums[id] = n
	}
	return nums, rows.Err()
}

// GetLoadedDocuments: see domain.DocumentStore.
func (s *Store) GetLoadedDocuments(ctx context.Context, agentID string, at time.Time) (*domain.LoadedSet, error) {
	var seq int64
	var recorded time.Time
	err := s.db.QueryRowContext(ctx, policySQL(
		"SELECT seq, recorded_at FROM agent_loaded_sets WHERE agent_id = ? AND recorded_at <= ? ORDER BY seq DESC LIMIT 1"),
		agentID, at.UTC()).Scan(&seq, &recorded)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: no documents recorded for agent %q by then", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return nil, fmt.Errorf("get loaded set: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, policySQL(`
		SELECT l.document_id, l.number, r.document_id, COALESCE(r.kind, ''), COALESCE(r.owner_id, ''), COALESCE(r.title, ''), r.purged_at
		FROM agent_loaded_documents l
		LEFT JOIN document_revisions r ON r.document_id = l.document_id AND r.number = l.number
		WHERE l.agent_id = ? AND l.seq = ? ORDER BY l.document_id`), agentID, seq)
	if err != nil {
		return nil, fmt.Errorf("list loaded documents: %w", err)
	}
	defer rows.Close()
	out := &domain.LoadedSet{AgentID: agentID, RecordedAt: recorded.UTC()}
	for rows.Next() {
		var d domain.LoadedDocument
		var revID sql.NullString
		var kind string
		var purgedAt sql.NullTime
		if err := rows.Scan(&d.DocumentID, &d.Number, &revID, &kind, &d.OwnerID, &d.Title, &purgedAt); err != nil {
			return nil, fmt.Errorf("scan loaded document: %w", err)
		}
		d.Kind = domain.DocumentKind(kind)
		d.Gone = !revID.Valid
		d.Purged = purgedAt.Valid
		if d.Purged {
			d.Title = "" // never return a purged title
		}
		out.Documents = append(out.Documents, d)
	}
	return out, rows.Err()
}
