// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// profileQ rewrites "?" placeholders to PostgreSQL "$n" placeholders.
func profileQ(q string) string {
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// profileTS converts a time to its storage representation.
func profileTS(t time.Time) any { return t.UTC() }

// profileTime scans a stored timestamp into *t.
type profileTime struct{ t *time.Time }

func (p profileTime) Scan(src any) error {
	switch v := src.(type) {
	case time.Time:
		*p.t = v.UTC()
	default:
		return fmt.Errorf("unsupported timestamp type %T", src)
	}
	return nil
}

// isForeignKeyViolation reports a PostgreSQL foreign key violation (23503).
func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// timestampParam is a timestamp placeholder in a SELECT list, where PostgreSQL
// would otherwise take it for text.
const timestampParam = "CAST(? AS TIMESTAMPTZ)"

const (
	profileForUpdate = " FOR UPDATE"
	// profileForNoKeyUpdate holds back changes of the row, but not foreign keys
	// to it.
	profileForNoKeyUpdate = " FOR NO KEY UPDATE"
)

// credentialInventoryLock blocks concurrent writers, not readers.
const credentialInventoryLock = "LOCK TABLE credential_inventory IN SHARE ROW EXCLUSIVE MODE"

// toolSetImagesLock keeps the reports in order and an image in one tool set.
const toolSetImagesLock = "LOCK TABLE tool_set_images IN SHARE ROW EXCLUSIVE MODE"

// afterPurge has nothing to do: PostgreSQL keeps the purged text in dead rows
// until vacuum removes them (see docs).
func (s *Store) afterPurge(context.Context) {}

// runtimeImagesLock keeps two Hives from importing --runtime-images at once.
const runtimeImagesLock = "LOCK TABLE runtime_images IN EXCLUSIVE MODE"

// settingImportsLock runs the writes and one-time imports of the runtime
// environment and the default keepers one at a time, not readers.
const settingImportsLock = "LOCK TABLE setting_imports IN SHARE ROW EXCLUSIVE MODE"
