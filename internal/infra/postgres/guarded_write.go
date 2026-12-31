// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim between the sqlite and postgres stores; only
// beginGuardedWrite in guarded_write_dialect.go differs.

// conn is what the queries of a Store run on: the connection pool or, in a
// guarded write, its transaction.
type conn interface {
	policyQuerier
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// guardedConn runs the queries of a guarded write in its transaction.
type guardedConn struct{ *sql.Tx }

// BeginTx refuses methods that don't join the transaction through Store.begin.
func (guardedConn) BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error) {
	return nil, errors.New("not available in a guarded write")
}

// guardedTx is the open transaction of a guarded write.
type guardedTx struct {
	tx *sql.Tx
	// failed is set when a method that joined the transaction gave up, so
	// that its partial writes are never committed.
	failed bool
	// invalidations are added to the log at the end (see commitInvalidating).
	invalidations []domain.AuthzInvalidation
	// pauseChanged wakes the watchers of the pauses after the commit.
	pauseChanged bool
}

// txEnd ends a transaction that Store.begin returned. As with sql.Tx,
// Rollback after Commit does nothing.
type txEnd interface {
	Commit() error
	Rollback() error
}

// joinedEnd leaves ending the transaction to GuardedWrite.
type joinedEnd struct {
	outer *guardedTx
	done  bool
}

func (e *joinedEnd) Commit() error {
	e.done = true
	return nil
}

func (e *joinedEnd) Rollback() error {
	if !e.done {
		e.done, e.outer.failed = true, true
	}
	return nil
}

// begin starts a transaction or, in a guarded write, joins the one that is
// open. Every method of domain.GuardedTx that needs a transaction uses it.
func (s *Store) begin(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, txEnd, error) {
	if s.guarded != nil {
		return s.guarded.tx, &joinedEnd{outer: s.guarded}, nil
	}
	tx, err := s.db.BeginTx(ctx, opts)
	return tx, tx, err
}

// GuardedWrite: see domain.GuardedWriteStore.
func (s *Store) GuardedWrite(ctx context.Context, fn func(tx domain.GuardedTx) error) error {
	if s.guarded != nil {
		return errors.New("guarded writes can't be nested")
	}
	tx, err := s.beginGuardedWrite(ctx)
	if err != nil {
		return fmt.Errorf("begin guarded write: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	outer := &guardedTx{tx: tx}
	if err := fn(&Store{db: guardedConn{tx}, pool: s.pool, guarded: outer, invalidated: s.invalidated, paused: s.paused}); err != nil {
		return err
	}
	if outer.failed {
		return errors.New("guarded write: a write failed, nothing was changed")
	}
	if err := s.commitInvalidating(ctx, tx, tx, outer.invalidations...); err != nil {
		return fmt.Errorf("commit guarded write: %w", err)
	}
	if outer.pauseChanged {
		s.paused.Notify()
	}
	return nil
}
