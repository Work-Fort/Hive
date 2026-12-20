// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestRoleOwnerAndLockDefaults(t *testing.T) {
	h := newHarness(t)
	c := h.Client

	team, err := c.CreateTeam(ctx(), "lock-team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if team.RolesLocked {
		t.Errorf("a new team must have unlocked roles")
	}

	// Default: no owner, follows the team, not locked.
	role, err := c.CreateRole(ctx(), "plain-role", "")
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if role.OwnerTeamID != "" || role.Lock != "inherit" || role.Locked {
		t.Errorf("default role: owner=%q lock=%q locked=%v", role.OwnerTeamID, role.Lock, role.Locked)
	}

	// An owned role follows its team's lock.
	owned, err := c.CreateRoleOwned(ctx(), "owned-role", "", team.ID, "")
	if err != nil {
		t.Fatalf("CreateRoleOwned: %v", err)
	}
	if owned.OwnerTeamID != team.ID || owned.Locked {
		t.Errorf("owned role: %+v", owned)
	}
	locked := true
	if _, err := c.UpdateTeamWithInput(ctx(), team.ID, client.UpdateTeamInput{RolesLocked: &locked}); err != nil {
		t.Fatalf("lock team roles: %v", err)
	}
	got, err := c.GetRole(ctx(), owned.ID)
	if err != nil {
		t.Fatalf("GetRole: %v", err)
	}
	if !got.Locked || got.LockedReason == "" {
		t.Errorf("role in a locked team: %+v", got)
	}

	// The test caller holds role:lock, so it still writes.
	if _, err := c.CreateRoleDocument(ctx(), owned.ID, "t", "c"); err != nil {
		t.Fatalf("write to locked role as holder of role:lock: %v", err)
	}

	// A role locked by itself, in an unlocked team, and the opposite.
	unlocked, err := c.SetRoleLock(ctx(), owned.ID, "unlocked")
	if err != nil || unlocked.Locked {
		t.Fatalf("unlock in locked team: %+v %v", unlocked, err)
	}
	locked2, err := c.SetRoleLock(ctx(), plain(t, c).ID, "locked")
	if err != nil || !locked2.Locked {
		t.Fatalf("lock unowned role: %+v %v", locked2, err)
	}

	// Parent rule and team deletion.
	if _, err := c.CreateRoleOwned(ctx(), "stray-child", owned.ID, "", ""); err == nil {
		t.Errorf("an unowned child of an owned role must be refused")
	}
	if err := c.DeleteTeam(ctx(), team.ID); !errors.Is(err, client.ErrConflict) {
		t.Errorf("DeleteTeam with roles: got %v, want ErrConflict", err)
	}
	if _, err := c.SetRoleOwner(ctx(), owned.ID, ""); err != nil {
		t.Fatalf("SetRoleOwner none: %v", err)
	}
	if err := c.DeleteTeam(ctx(), team.ID); err != nil {
		t.Errorf("DeleteTeam after moving the role: %v", err)
	}
}

func plain(t *testing.T, c *client.Client) *client.Role {
	t.Helper()
	r, err := c.CreateRole(ctx(), "plain-2", "")
	if err != nil {
		t.Fatal(err)
	}
	return r
}
