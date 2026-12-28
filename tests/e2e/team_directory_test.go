// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestTeamDirectory(t *testing.T) {
	h := newHarness(t)
	c := h.Client

	infra, err := c.CreateTeamWithInput(ctx(), client.CreateTeamInput{Name: "Infrastructure", SharkfinHandle: "infra"})
	if err != nil {
		t.Fatalf("CreateTeamWithInput: %v", err)
	}
	other, err := c.CreateTeam(ctx(), "other")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := c.CreateAgent(ctx(), "infrastructure-ops", "Infrastructure Ops (boxite)", infra.ID, "", ""); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	if _, err := c.UpsertTeamMember(ctx(), other.ID, client.DirectoryMember{Kind: "agent", Principal: "Infrastructure Ops (boxite)"}); !errors.Is(err, client.ErrNotFound) {
		t.Fatalf("UpsertTeamMember by agent name err = %v, want ErrNotFound", err)
	}
	if _, err := c.UpsertTeamMember(ctx(), other.ID, client.DirectoryMember{Kind: "agent", Principal: "infrastructure-ops", CanHoldHandle: true}); err != nil {
		t.Fatalf("UpsertTeamMember agent: %v", err)
	}
	alice := client.DirectoryMember{Kind: "user", Principal: "idp|a/1", Username: "alice"}
	if m, err := c.UpsertTeamMember(ctx(), other.ID, alice); err != nil || m.DirectoryMember != alice || !m.Explicit {
		t.Fatalf("UpsertTeamMember user = %+v, %v", m, err)
	}

	dir, err := c.GetTeamDirectory(ctx(), "")
	if err != nil {
		t.Fatalf("GetTeamDirectory: %v", err)
	}
	if len(dir.Teams) != 2 || dir.Teams[0].Slug != "infrastructure" || dir.Teams[0].SharkfinHandle == nil ||
		*dir.Teams[0].SharkfinHandle != "infra" || len(dir.Teams[0].Members) != 1 || len(dir.Teams[1].Members) != 2 ||
		dir.Teams[0].Members[0].DirectoryMember != (client.DirectoryMember{Kind: "agent", Principal: "infrastructure-ops", Username: "infrastructure-ops"}) ||
		dir.Teams[1].Members[0].DirectoryMember != (client.DirectoryMember{Kind: "agent", Principal: "infrastructure-ops", Username: "infrastructure-ops", CanHoldHandle: true}) || dir.Teams[1].Members[1].DirectoryMember != alice {
		t.Fatalf("directory = %+v", dir)
	}
	if _, err := c.GetTeamDirectory(ctx(), dir.ETag); !errors.Is(err, client.ErrNotModified) {
		t.Fatalf("unchanged directory err = %v, want ErrNotModified", err)
	}

	// Roles of people, with a principal that needs escaping.
	direct, err := c.CreateRole(ctx(), "direct", "")
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	viaTeam, err := c.CreateRole(ctx(), "via-team", direct.ID)
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if err := errors.Join(c.GrantUserRole(ctx(), alice.Principal, direct.ID), c.GrantTeamRole(ctx(), other.ID, viaTeam.ID)); err != nil {
		t.Fatalf("grant roles: %v", err)
	}
	if roles, err := c.ListUserRoles(ctx(), alice.Principal); err != nil || len(roles) != 1 || roles[0].ID != direct.ID || roles[0].Name != "direct" {
		t.Fatalf("ListUserRoles = %+v, %v", roles, err)
	}
	if roles, err := c.ListTeamRoles(ctx(), other.ID); err != nil || len(roles) != 1 || roles[0].ID != viaTeam.ID || roles[0].ParentID != direct.ID {
		t.Fatalf("ListTeamRoles = %+v, %v", roles, err)
	}
	granted, err := c.GetTeamDirectory(ctx(), dir.ETag)
	if err != nil {
		t.Fatalf("directory after grants: %v", err)
	}
	want := []string{direct.ID, viaTeam.ID}
	slices.Sort(want)
	if m := granted.Teams[1].Members; len(m[0].RoleIDs) != 0 || !slices.Equal(m[1].RoleIDs, want) {
		t.Fatalf("role IDs = %+v, want none for the agent and %v for alice", m, want)
	}
	if err := errors.Join(c.RevokeUserRole(ctx(), alice.Principal, direct.ID), c.RevokeTeamRole(ctx(), other.ID, viaTeam.ID)); err != nil {
		t.Fatalf("revoke roles: %v", err)
	}
	if err := c.RevokeUserRole(ctx(), alice.Principal, direct.ID); !errors.Is(err, client.ErrNotFound) {
		t.Fatalf("second revoke = %v, want ErrNotFound", err)
	}

	if err := c.RemoveTeamMember(ctx(), other.ID, "user", alice.Principal); err != nil {
		t.Fatalf("RemoveTeamMember: %v", err)
	}
	next, err := c.GetTeamDirectory(ctx(), dir.ETag)
	if err != nil || next.ETag == dir.ETag {
		t.Fatalf("changed directory = %+v, %v", next, err)
	}
	if members, err := c.ListTeamMembers(ctx(), other.ID); err != nil || len(members) != 1 {
		t.Fatalf("ListTeamMembers = %+v, %v", members, err)
	}

	if err := c.DeleteTeam(ctx(), other.ID); err != nil {
		t.Fatalf("DeleteTeam: %v", err)
	}
	if _, err := c.CreateTeamWithInput(ctx(), client.CreateTeamInput{Name: "fresh", Slug: "other"}); !errors.Is(err, client.ErrConflict) {
		t.Fatalf("slug reuse err = %v, want ErrConflict", err)
	}
}
