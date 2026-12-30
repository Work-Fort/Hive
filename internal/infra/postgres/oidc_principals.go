// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim (modulo package clause) between the sqlite and
// postgres stores; only the dialect hooks differ.

// normalizeOIDCGroups trims, deduplicates, and sorts groups.
func normalizeOIDCGroups(groups []string) []string {
	set := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		if g = strings.TrimSpace(g); g != "" {
			set[g] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for g := range set {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}

func (s *Store) UpsertOIDCPrincipal(ctx context.Context, p *domain.OIDCPrincipal) error {
	if p == nil || strings.TrimSpace(p.Subject) == "" {
		return fmt.Errorf("upsert oidc principal: subject is required")
	}
	groups, err := json.Marshal(normalizeOIDCGroups(p.Groups))
	if err != nil {
		return fmt.Errorf("encode oidc principal groups: %w", err)
	}
	seen := p.LastSeenAt
	if seen.IsZero() {
		seen = time.Now()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	// Policy rules go by username and group.
	changed, err := rowExists(ctx, tx, "SELECT 1 FROM oidc_principals WHERE subject = ? AND (username <> ? OR groups_json <> ?)",
		p.Subject, p.Username, string(groups))
	if err != nil {
		return fmt.Errorf("read oidc principal %q: %w", p.Subject, err)
	}
	if _, err := tx.ExecContext(ctx, policySQL(
		`INSERT INTO oidc_principals (subject, username, display_name, groups_json, last_seen_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (subject) DO UPDATE SET username = excluded.username, display_name = excluded.display_name,
		     groups_json = excluded.groups_json, last_seen_at = excluded.last_seen_at`),
		p.Subject, p.Username, p.DisplayName, string(groups), policyTS(seen)); err != nil {
		return fmt.Errorf("upsert oidc principal %q: %w", p.Subject, err)
	}
	var events []domain.AuthzInvalidation
	if changed {
		events = append(events, policyInvalidation())
	}
	if err := s.commitInvalidating(ctx, tx, tx, events...); err != nil {
		return fmt.Errorf("commit oidc principal %q: %w", p.Subject, err)
	}
	return nil
}

func (s *Store) ListOIDCPrincipals(ctx context.Context) ([]domain.OIDCPrincipal, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT subject, username, display_name, groups_json, last_seen_at FROM oidc_principals ORDER BY subject")
	if err != nil {
		return nil, fmt.Errorf("list oidc principals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.OIDCPrincipal{}
	for rows.Next() {
		var p domain.OIDCPrincipal
		var groups string
		if err := rows.Scan(&p.Subject, &p.Username, &p.DisplayName, &groups, tsScan{&p.LastSeenAt}); err != nil {
			return nil, fmt.Errorf("scan oidc principal: %w", err)
		}
		if err := json.Unmarshal([]byte(groups), &p.Groups); err != nil {
			return nil, fmt.Errorf("decode groups of oidc principal %q: %w", p.Subject, err)
		}
		p.Groups = normalizeOIDCGroups(p.Groups)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list oidc principals: %w", err)
	}
	return out, nil
}
