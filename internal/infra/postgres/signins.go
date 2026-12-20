// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: this file is shared verbatim (modulo the package clause) with
// internal/infra/postgres/signins.go. Dialect differences live in
// profiles_dialect.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const accountSignInCols = "account, state, connected, reason, request, sealed_request_id, sealed, sealed_at, updated_at, start_id, start_requested_at"

func scanAccountSignIn(row rowScanner) (*domain.AccountSignIn, error) {
	var s domain.AccountSignIn
	var request, sealedRequestID, sealed, startID sql.NullString
	var sealedAt time.Time
	if err := row.Scan(&s.Account, &s.State, &s.Connected, &s.Reason, &request, &sealedRequestID, &sealed,
		replacementTime{&sealedAt}, profileTime{&s.UpdatedAt}, &startID, replacementTime{&s.StartRequestedAt}); err != nil {
		return nil, err
	}
	if request.Valid {
		var r domain.SignInRequest
		if json.Unmarshal([]byte(request.String), &r) != nil {
			return nil, fmt.Errorf("account %s: sign-in request is corrupt", s.Account)
		}
		s.Request = &r
	}
	s.StartID = startID.String
	if sealed.Valid {
		s.Delivery = &domain.SignInDelivery{RequestID: sealedRequestID.String, Sealed: sealed.String, DeliveredAt: sealedAt}
	}
	return &s, nil
}

func (s *Store) GetAccountSignIn(ctx context.Context, account string) (*domain.AccountSignIn, error) {
	si, err := scanAccountSignIn(s.db.QueryRowContext(ctx, profileQ(
		"SELECT "+accountSignInCols+" FROM account_sign_ins WHERE account = ?"), account))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: sign-in of account %q", domain.ErrNotFound, account)
	}
	if err != nil {
		return nil, fmt.Errorf("get account sign-in: %w", err)
	}
	return si, nil
}

func (s *Store) UpdateAccountSignIn(ctx context.Context, account string, fn func(*domain.AccountSignIn) error) (*domain.AccountSignIn, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	// Lock the account row (Postgres) so concurrent changes serialize.
	var locked string
	err = tx.QueryRowContext(ctx, profileQ("SELECT name FROM provider_accounts WHERE name = ?"+profileForUpdate), account).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: provider account %q", domain.ErrNotFound, account)
	}
	if err != nil {
		return nil, fmt.Errorf("check provider account: %w", err)
	}
	si, err := scanAccountSignIn(tx.QueryRowContext(ctx, profileQ(
		"SELECT "+accountSignInCols+" FROM account_sign_ins WHERE account = ?"), account))
	if errors.Is(err, sql.ErrNoRows) {
		si = domain.NewAccountSignIn(account)
	} else if err != nil {
		return nil, fmt.Errorf("get account sign-in: %w", err)
	}
	if err := fn(si); err != nil {
		return nil, err
	}
	if si.UpdatedAt.IsZero() {
		si.UpdatedAt = time.Now().UTC()
	}
	var request, sealedRequestID, sealed, startID any
	var sealedAt time.Time
	if si.StartID != "" {
		startID = si.StartID
	}
	if si.Request != nil {
		b, err := json.Marshal(si.Request)
		if err != nil {
			return nil, fmt.Errorf("encode sign-in request: %w", err)
		}
		request = string(b)
	}
	if si.Delivery != nil {
		sealedRequestID, sealed, sealedAt = si.Delivery.RequestID, si.Delivery.Sealed, si.Delivery.DeliveredAt
	}
	if _, err := tx.ExecContext(ctx, profileQ(
		"INSERT INTO account_sign_ins ("+accountSignInCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (account) DO UPDATE SET state = excluded.state, connected = excluded.connected,
		 reason = excluded.reason, request = excluded.request, sealed_request_id = excluded.sealed_request_id,
		 sealed = excluded.sealed, sealed_at = excluded.sealed_at, updated_at = excluded.updated_at,
		 start_id = excluded.start_id, start_requested_at = excluded.start_requested_at`),
		account, si.State, si.Connected, si.Reason, request, sealedRequestID, sealed,
		replacementTS(sealedAt), profileTS(si.UpdatedAt), startID, replacementTS(si.StartRequestedAt)); err != nil {
		// Never wrap the driver error with the values: sealed is secret.
		return nil, fmt.Errorf("save account sign-in of %q failed", account)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return si, nil
}

func (s *Store) ListSignInDeliveryAccounts(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT account FROM account_sign_ins WHERE sealed IS NOT NULL ORDER BY account")
	if err != nil {
		return nil, fmt.Errorf("list sign-in deliveries: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, fmt.Errorf("scan sign-in delivery: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
