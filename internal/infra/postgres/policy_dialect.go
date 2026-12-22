// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"database/sql"
	"strconv"
	"strings"
	"time"
)

// policySQL rebinds '?' placeholders to PostgreSQL '$n' placeholders.
func policySQL(q string) string {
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

func policyTS(t time.Time) any { return t.UTC() }

func policyBool(b bool) any { return b }

func parseTimeString(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func policySnapshotTxOptions() *sql.TxOptions {
	return &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
}

// Row locks order concurrent bundle transactions under READ COMMITTED.
const (
	policyForUpdate = " FOR UPDATE"
	policyForShare  = " FOR SHARE"
)
