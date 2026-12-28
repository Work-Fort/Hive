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
	policyForUpdate = ""
	policyForShare  = ""
)

// allowHandoffDelete does nothing: only this version of Hive has the file open.
func allowHandoffDelete(context.Context, *sql.Tx, string) error { return nil }
