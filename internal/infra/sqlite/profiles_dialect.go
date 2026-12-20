// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// profileQ adapts a "?"-placeholder query to this dialect (no-op for SQLite).
func profileQ(q string) string { return q }

// profileTS converts a time to its storage representation.
func profileTS(t time.Time) any { return t.UTC().Format(time.RFC3339Nano) }

// profileTime scans a stored timestamp into *t.
type profileTime struct{ t *time.Time }

func (p profileTime) Scan(src any) error {
	switch v := src.(type) {
	case string:
		t, err := parseTimeString(v)
		if err != nil {
			return err
		}
		*p.t = t
	case []byte:
		t, err := parseTimeString(string(v))
		if err != nil {
			return err
		}
		*p.t = t
	case time.Time:
		*p.t = v.UTC()
	default:
		return fmt.Errorf("unsupported timestamp type %T", src)
	}
	return nil
}

// isForeignKeyViolation reports a SQLite foreign key constraint failure.
func isForeignKeyViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}

// timestampParam is a timestamp placeholder in a SELECT list, where PostgreSQL
// would otherwise take it for text.
const timestampParam = "?"

const profileForUpdate = ""

// credentialInventoryLock is empty: SQLite serializes writers itself.
const credentialInventoryLock = ""

// toolSetImagesLock is empty for the same reason.
const toolSetImagesLock = ""

// afterPurge empties the write-ahead log, so that it no longer holds the
// purged text. The database itself overwrites freed content (secure_delete).
func (s *Store) afterPurge(ctx context.Context) {
	// Best effort: the purge is committed; a busy reader only delays the
	// truncation to a later checkpoint.
	_, _ = s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
}
