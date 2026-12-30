// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"database/sql"
	"time"
)

func policySQL(q string) string { return q }

func policyTS(t time.Time) any { return t.UTC().Format(time.RFC3339Nano) }

func policyBool(b bool) any { return boolToInt(b) }

func policySnapshotTxOptions() *sql.TxOptions { return nil }

// SQLite serializes writes through a single connection, so bundle
// transactions need no row locks.
const (
	policyForUpdate      = ""
	policyForNoKeyUpdate = ""
	policyForShare       = ""
)

// lockAgentsTable does nothing: writes are already serialized.
func lockAgentsTable(context.Context, *sql.Tx) error { return nil }

// lockReferredAgent does nothing, for the same reason.
func lockReferredAgent(context.Context, *sql.Tx, string) error { return nil }

// referringTo needs no lock either.
func (s *Store) referringTo(string) provisioningExecer { return s.db }

// allowHandoffDelete does nothing: only this version of Hive has the file open.
func allowHandoffDelete(context.Context, *sql.Tx, string) error { return nil }

// invalidationPoll is 0: one daemon has the file open and announces its own
// changes.
const invalidationPoll = 0
