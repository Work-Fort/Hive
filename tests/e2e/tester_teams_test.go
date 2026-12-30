// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

// TestTesterTeams checks the record shape for outside testers (decision 0064):
// one team per tester with one explicit user member whose principal is the
// tester's subject `tester:<sub>`. Sharkfin matches that subject exactly, so it
// must come back from both directories unchanged.
func TestTesterTeams(t *testing.T) {
	h := newHarness(t)
	c := h.Client

	team, err := c.CreateTeam(ctx(), "tester-ana")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	before, err := c.GetTeamDirectory(ctx(), "")
	if err != nil {
		t.Fatalf("GetTeamDirectory: %v", err)
	}

	ana := client.DirectoryMember{Kind: "user", Principal: "tester:abc-123", Username: "t-ana"}
	if m, err := c.UpsertTeamMember(ctx(), team.ID, ana); err != nil || m.DirectoryMember != ana || !m.Explicit {
		t.Fatalf("UpsertTeamMember = %+v, %v", m, err)
	}

	added, err := c.GetTeamDirectory(ctx(), before.ETag)
	if err != nil {
		t.Fatalf("GetTeamDirectory after add: %v", err)
	}
	if added.ETag == before.ETag {
		t.Fatalf("directory ETag unchanged after add: %q", added.ETag)
	}
	if len(added.Teams) != 1 || added.Teams[0].Slug != "tester-ana" ||
		len(added.Teams[0].Members) != 1 || added.Teams[0].Members[0].DirectoryMember != ana {
		t.Fatalf("directory after add = %+v", added)
	}

	users, err := c.GetPrincipalDirectory(ctx(), client.PrincipalDirectoryOptions{Kind: "user"})
	if err != nil {
		t.Fatalf("GetPrincipalDirectory: %v", err)
	}
	var found *client.DirectoryPrincipal
	for i := range users.Principals {
		if users.Principals[i].Principal == ana.Principal {
			found = &users.Principals[i]
		}
	}
	if found == nil || found.Kind != "user" || found.Username != "t-ana" ||
		len(found.Teams) != 1 || found.Teams[0] != "tester-ana" {
		t.Fatalf("principal directory = %+v, want user tester:abc-123 (t-ana) in tester-ana", users.Principals)
	}

	// Remove with the principal percent-encoded, as callers outside Go do.
	req, err := http.NewRequestWithContext(ctx(), http.MethodDelete,
		fmt.Sprintf("http://127.0.0.1:%d/v1/teams/%s/members/user/tester%%3Aabc-123", h.port, team.ID), nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.SignJWT("00000000-0000-0000-0000-000000000000", "e2e-admin", "E2E Admin", []string{"admin"}))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE member: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE member status = %d", resp.StatusCode)
	}

	removed, err := c.GetTeamDirectory(ctx(), added.ETag)
	if err != nil {
		t.Fatalf("GetTeamDirectory after remove: %v", err)
	}
	if removed.ETag == added.ETag || len(removed.Teams) != 1 || len(removed.Teams[0].Members) != 0 {
		t.Fatalf("directory after remove = %+v", removed)
	}
	if err := c.RemoveTeamMember(ctx(), team.ID, "user", ana.Principal); !errors.Is(err, client.ErrNotFound) {
		t.Fatalf("second remove err = %v, want ErrNotFound", err)
	}
}

// TestTesterTeams_WithoutOrgMemory sets up a tester team as its callers must:
// create it, read "none" back, and only then add the agent.
func TestTesterTeams_WithoutOrgMemory(t *testing.T) {
	h := newHarnessWithOpts(t, harnessOptions{EnableMTLS: true})
	c := h.Client
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dev, err := c.CreateTeam(ctx(), "dev")
	must(err)
	if dev.OrgMemory != client.OrgMemoryFull {
		t.Errorf("a new team has org_memory %q", dev.OrgMemory)
	}
	made, err := c.CreateTeamWithInput(ctx(), client.CreateTeamInput{Name: "testers", OrgMemory: client.OrgMemoryNone})
	must(err)
	testers, err := c.GetTeam(ctx(), made.ID)
	must(err)
	if !testers.WithoutOrgMemory() {
		t.Fatalf("testers = %+v", testers)
	}
	_, err = c.CreatePolicyRule(ctx(), client.PolicyRuleInput{Team: "self", Principals: []string{"tess", "dave"}, Capabilities: []string{"role:read", "memory:read"}})
	must(err)
	_, err = c.CreateAgent(ctx(), "tess", "tess", testers.ID, "", "")
	must(err)
	_, err = c.CreateAgent(ctx(), "dave", "dave", dev.ID, "", "")
	must(err)
	org, err := c.CreateOrgMemory(ctx(), "Fort rule", "Synthetic.")
	must(err)

	as := func(name string) *client.Client {
		cert, key := h.MintAgentCert(t, name)
		a, err := client.NewWithMTLS(h.MTLSURL, cert, key, h.CACertPath)
		must(err)
		return a
	}
	tess, dave := as("tess"), as("dave")
	if docs, err := dave.ListOrgMemory(ctx()); err != nil || len(docs) != 1 || docs[0].ID != org.ID {
		t.Errorf("dave reads %v, %v", docs, err)
	}
	if p, err := dave.GetMyProvisioning(ctx()); err != nil || len(p.OrgMemory) != 1 {
		t.Errorf("dave's provisioning = %+v, %v", p, err)
	}
	refused := func(when string) {
		t.Helper()
		if docs, err := tess.ListOrgMemory(ctx()); !errors.Is(err, client.ErrForbidden) {
			t.Errorf("%s: tess reads %v, %v", when, docs, err)
		}
		if p, err := tess.GetMyProvisioning(ctx()); err != nil || len(p.OrgMemory) != 0 {
			t.Errorf("%s: tess's provisioning = %+v, %v", when, p, err)
		}
	}
	refused("tester")

	// A change of something else keeps it, and only a move by who manages all
	// teams ends it for the agent.
	name := "qa"
	if got, err := c.UpdateTeamWithInput(ctx(), testers.ID, client.UpdateTeamInput{Name: &name}); err != nil || !got.WithoutOrgMemory() {
		t.Errorf("after a rename: %+v, %v", got, err)
	}
	refused("renamed team")
	_, err = c.UpdateAgent(ctx(), "tess", "tess", dev.ID, "", "")
	must(err)
	if docs, err := tess.ListOrgMemory(ctx()); err != nil || len(docs) != 1 {
		t.Errorf("tess in dev reads %v, %v", docs, err)
	}
}
