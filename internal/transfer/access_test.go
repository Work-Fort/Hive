// SPDX-License-Identifier: Apache-2.0
package transfer_test

import (
	"context"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/transfer"
)

// An export and import keep a quarantine, and an import never ends one.
func TestImport_KeepsQuarantine(t *testing.T) {
	ctx := context.Background()
	open := func() domain.Store {
		s, err := sqlite.Open(sqlitetest.Path(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	src, dst := open(), open()
	seedTestData(t, src)
	active := t.TempDir()
	_, err := transfer.Export(ctx, transfer.NewDBDataSource(src), active)
	check(err)
	check(src.SetAgentAccess(ctx, "a1", domain.AgentAccess{State: domain.AgentAccessDisabled}))
	quarantined := t.TempDir()
	_, err = transfer.Export(ctx, transfer.NewDBDataSource(src), quarantined)
	check(err)

	for _, dir := range []string{quarantined, active} {
		_, err = transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{Upsert: true})
		check(err)
		a, err := dst.LookupAgentByName(ctx, "claude")
		check(err)
		if a.Access.State != domain.AgentAccessDisabled {
			t.Errorf("access = %+v", a.Access)
		}
	}
}
