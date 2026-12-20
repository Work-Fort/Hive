// SPDX-License-Identifier: Apache-2.0
package transfer_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/transfer"
)

func TestRoleOwnerAndLock_ExportImport(t *testing.T) {
	ctx := context.Background()
	src := openMem(t)
	locked := true
	must(t, src.CreateTeam(ctx, &domain.Team{ID: "t_a", Name: "alpha"}))
	must(t, src.CreateTeam(ctx, &domain.Team{ID: "t_b", Name: "beta"}))
	must(t, src.UpdateTeam(ctx, "t_a", domain.TeamUpdate{RolesLocked: &locked}))
	must(t, src.CreateRole(ctx, &domain.Role{ID: "r_base", Name: "base", OwnerTeamID: "t_a"}))
	must(t, src.CreateRole(ctx, &domain.Role{ID: "r_kid", Name: "a-kid", ParentID: "r_base", OwnerTeamID: "t_a", LockMode: domain.RoleLockUnlocked}))
	must(t, src.CreateRole(ctx, &domain.Role{ID: "r_free", Name: "free", LockMode: domain.RoleLockLocked}))

	dir := t.TempDir()
	_, err := transfer.Export(ctx, transfer.NewDBDataSource(src), dir)
	must(t, err)

	check := func(dst domain.Store, when string) {
		t.Helper()
		alpha, err := dst.LookupTeamByName(ctx, "alpha")
		must(t, err)
		beta, err := dst.LookupTeamByName(ctx, "beta")
		must(t, err)
		if !alpha.RolesLocked || beta.RolesLocked {
			t.Errorf("%s: roles locked: alpha %v, beta %v", when, alpha.RolesLocked, beta.RolesLocked)
		}
		for name, want := range map[string][2]string{
			"base": {alpha.ID, domain.RoleLockInherit}, "a-kid": {alpha.ID, domain.RoleLockUnlocked}, "free": {"", domain.RoleLockLocked},
		} {
			r, err := dst.LookupRoleByName(ctx, name)
			must(t, err)
			if r.OwnerTeamID != want[0] || r.LockMode != want[1] {
				t.Errorf("%s: role %s: owner %q lock %q, want %v", when, name, r.OwnerTeamID, r.LockMode, want)
			}
		}
	}
	dst := openMem(t)
	_, err = transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{})
	must(t, err)
	check(dst, "import")
	_, err = transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{Upsert: true})
	must(t, err)
	check(dst, "upsert")

	// An older export says nothing about owners and locks, so it must not
	// remove them.
	old := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		writeFile(t, filepath.Join(old, "teams", name+".yaml"), "name: "+name+"\n")
	}
	writeFile(t, filepath.Join(old, "roles", "base.yaml"), "name: base\n")
	writeFile(t, filepath.Join(old, "roles", "a-kid.yaml"), "name: a-kid\nparent: base\n")
	writeFile(t, filepath.Join(old, "roles", "free.yaml"), "name: free\n")
	_, err = transfer.Import(ctx, transfer.NewDBDataSource(dst), old, transfer.ImportOptions{Upsert: true})
	must(t, err)
	check(dst, "older export")

	// Roles that exist without an owner get the one in the file, also when
	// their parent belongs to the same team.
	plain := openMem(t)
	must(t, plain.CreateRole(ctx, &domain.Role{ID: "p_base", Name: "base"}))
	must(t, plain.CreateRole(ctx, &domain.Role{ID: "p_kid", Name: "a-kid"}))
	_, err = transfer.Import(ctx, transfer.NewDBDataSource(plain), dir, transfer.ImportOptions{Upsert: true})
	must(t, err)
	check(plain, "upsert onto roles without an owner")
}
