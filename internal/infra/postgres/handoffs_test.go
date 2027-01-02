// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite/handoffs_test.go and internal/infra/postgres/handoffs_test.go.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// handoffFixture has agents a1 (role rl-a, project p1, member of tm_2 too, a
// policy principal) and a2, both of team tm_1, and one of everything that can be
// taken from them.
func handoffFixture(t *testing.T) *Store {
	t.Helper()
	s := openPolicyTestStore(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"tm_1", "tm_2"} {
		must(s.CreateTeam(ctx, &domain.Team{ID: id, Name: id}))
	}
	must(s.CreateProject(ctx, &domain.Project{ID: "prj_1", Name: "p1", TeamID: "tm_1"}))
	must(s.CreateProject(ctx, &domain.Project{ID: "prj_2", Name: "p2", TeamID: "tm_1"}))
	for _, r := range []domain.Role{{ID: "rl-base", Name: "base"}, {ID: "rl-a", Name: "a", ParentID: "rl-base"}, {ID: "rl-b", Name: "b"}} {
		must(s.CreateRole(ctx, &r))
	}
	must(s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "tm_1", Project: "p1"}))
	must(s.CreateAgent(ctx, &domain.Agent{ID: "a2", Name: "a2", TeamID: "tm_1"}))
	must(s.SetAgentRoles(ctx, "a1", []domain.AgentRole{{RoleID: "rl-a", Priority: 0}, {RoleID: "rl-b", Priority: 1}}))
	must(s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm_2", Kind: domain.MemberKindAgent, Principal: "a1"}))
	must(s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm_2", Kind: domain.MemberKindUser, Principal: "sub-1", Username: "ann"}))
	must(s.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: "ops", Members: []string{"a1"}}))
	must(s.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "rule", Team: "*", Principals: []string{"group:ops"}, Capabilities: []string{"task:read", "task:write"}}))
	_, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "kit", Grants: ordinaryGrants()}, domain.BundleGuard{})
	must(err)
	_, err = s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba", Bundle: "kit", Target: "a1"}, domain.BundleGuard{})
	must(err)
	for _, d := range []domain.Document{
		{ID: "doc-own", Kind: domain.DocumentKindMemory, AgentID: "a1"},
		{ID: "doc-team", Kind: domain.DocumentKindTeamMemory, TeamID: "tm_1"},
		{ID: "doc-project", Kind: domain.DocumentKindProjectMemory, ProjectID: "prj_1"},
		{ID: "doc-org", Kind: domain.DocumentKindOrgMemory},
		{ID: "doc-role", Kind: domain.DocumentKindRole, RoleID: "rl-a"},
	} {
		d.Title, d.Content = d.ID, "text"
		must(s.CreateDocument(ctx, &d, domain.ActorNamed("test")))
	}
	for _, id := range []string{"a1", "a2"} {
		must(s.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-" + id, Name: id, Principal: id, KeyPrefix: "p", KeyHash: "h-" + id}))
	}
	return s
}

func mintHandoffRef(t *testing.T, s *Store, agentID string) string {
	t.Helper()
	ref, err := s.MintHandoffContextRef(context.Background(), agentID)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func putHandoff(s *Store, agentID, content, ref string) (*domain.AgentHandoff, error) {
	return s.PutAgentHandoff(context.Background(), domain.HandoffWrite{AgentID: agentID, Content: content, ContextRef: ref})
}

func mustPutHandoff(t *testing.T, s *Store, agentID, content, ref string) *domain.AgentHandoff {
	t.Helper()
	h, err := putHandoff(s, agentID, content, ref)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// wantHandoff checks the content that a reader gets, "" for none.
func wantHandoff(t *testing.T, s *Store, agentID, want string) {
	t.Helper()
	h, err := s.GetAgentHandoff(context.Background(), agentID)
	switch {
	case want == "" && !errors.Is(err, domain.ErrNotFound):
		t.Errorf("handoff of %s = %+v, %v; want none", agentID, h, err)
	case want != "" && (err != nil || h.Content != want):
		t.Errorf("handoff of %s = %+v, %v; want %q", agentID, h, err, want)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s: err = %v, want %v", what, err, want)
	}
}

func authzGeneration(t *testing.T, s *Store, agentID string) int64 {
	t.Helper()
	var gen int64
	if err := s.db.QueryRow(policySQL("SELECT authz_generation FROM agent_authz WHERE agent_id = ?"), agentID).Scan(&gen); err != nil {
		t.Fatal(err)
	}
	return gen
}

func countRows(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAgentHandoffStore(t *testing.T) {
	s := handoffFixture(t)
	ctx := context.Background()

	wantHandoff(t, s, "a1", "")
	if err := s.DeleteAgentHandoff(ctx, "a1", ""); err != nil {
		t.Fatalf("delete absent: %v", err)
	}
	_, err := s.MintHandoffContextRef(ctx, "missing")
	wantErr(t, "mint for a missing agent", err, domain.ErrNotFound)
	_, err = putHandoff(s, "missing", "x", "")
	wantErr(t, "put for a missing agent", err, domain.ErrNotFound)

	sessionA := mintHandoffRef(t, s, "a1")
	if again := mintHandoffRef(t, s, "a1"); again == sessionA {
		t.Error("two sessions got the same proof")
	}
	var stored int
	if err := s.db.QueryRow(policySQL("SELECT COUNT(*) FROM handoff_context_refs WHERE ref_hash = ?"), sessionA).Scan(&stored); err != nil || stored != 0 {
		t.Errorf("the proof itself is stored (%d, %v)", stored, err)
	}

	before := time.Now().Add(-time.Second)
	first := mustPutHandoff(t, s, "a1", "note", sessionA)
	if first.AgentID != "a1" || first.Content != "note" || first.NoteVersion == "" || first.UpdatedAt.Location() != time.UTC ||
		first.UpdatedAt.Before(before) || first.UpdatedAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("put = %+v", first)
	}
	if got, err := s.GetAgentHandoff(ctx, "a1"); err != nil || *got != *first {
		t.Fatalf("get = %+v, %v; want %+v", got, err, first)
	}
	// The same session and content still make a new version.
	second := mustPutHandoff(t, s, "a1", "note", sessionA)
	if second.NoteVersion == first.NoteVersion {
		t.Error("two writes have the same version")
	}
	// A proof is only good for its own agent.
	_, err = putHandoff(s, "a2", "x", sessionA)
	wantErr(t, "proof of another agent", err, domain.ErrHandoffProofStale)
	mustPutHandoff(t, s, "a2", "other", mintHandoffRef(t, s, "a2"))

	// Only the exact version is deleted.
	for _, v := range []string{"", first.NoteVersion, sessionA, "*"} {
		wantErr(t, "delete version "+v, s.DeleteAgentHandoff(ctx, "a1", v), domain.ErrHandoffVersionMismatch)
	}
	wantHandoff(t, s, "a1", "note")
	for range 2 {
		if err := s.DeleteAgentHandoff(ctx, "a1", second.NoteVersion); err != nil {
			t.Fatal(err)
		}
	}
	wantHandoff(t, s, "a1", "")
	wantHandoff(t, s, "a2", "other")

	// Deleting the agent removes all of it.
	if err := s.DeleteAgent(ctx, "a2", domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	wantHandoff(t, s, "a2", "")
}

func TestAgentHandoffWithoutProof(t *testing.T) {
	s := handoffFixture(t)
	ctx := context.Background()

	// It is accepted, but kept apart, and nobody gets it.
	h := mustPutHandoff(t, s, "a1", "legacy", "")
	if h.NoteVersion != "" {
		t.Errorf("an unverified note has version %q", h.NoteVersion)
	}
	wantHandoff(t, s, "a1", "")
	if n := countRows(t, s, "agent_handoffs"); n != 0 {
		t.Errorf("agent_handoffs has %d unverified rows, which an older Hive would serve", n)
	}

	// It never replaces or removes a verified one.
	verified := mustPutHandoff(t, s, "a1", "verified", mintHandoffRef(t, s, "a1"))
	if n := countRows(t, s, "agent_handoffs_unverified"); n != 0 {
		t.Errorf("%d unverified notes left after a verified write", n)
	}
	_, err := putHandoff(s, "a1", "legacy", "")
	wantErr(t, "put without proof over a verified note", err, domain.ErrHandoffProofRequired)
	wantErr(t, "delete without version", s.DeleteAgentHandoff(ctx, "a1", ""), domain.ErrHandoffVersionMismatch)
	wantHandoff(t, s, "a1", "verified")
	if err := s.DeleteAgentHandoff(ctx, "a1", verified.NoteVersion); err != nil {
		t.Fatal(err)
	}

	for _, required := range []bool{true, false} {
		if err := s.SetHandoffProofRequired(ctx, required, domain.ActorNamed("test")); err != nil {
			t.Fatal(err)
		}
		if got, err := s.HandoffProofRequired(ctx); err != nil || got != required {
			t.Errorf("required = %v, %v; want %v", got, err, required)
		}
		if _, err := putHandoff(s, "a1", "legacy", ""); errors.Is(err, domain.ErrHandoffProofRequired) != required {
			t.Errorf("required %v: put without proof = %v", required, err)
		}
	}
}

// A Hive from before migration 066 writes agent_handoffs without the new
// columns. The database refuses that, with or without a verified note.
func TestAgentHandoffOldWriterRefused(t *testing.T) {
	s := handoffFixture(t)
	old := policySQL(`INSERT INTO agent_handoffs (agent_id, content, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT (agent_id) DO UPDATE SET content = excluded.content, updated_at = excluded.updated_at`)
	if _, err := s.db.Exec(old, "a1", "old", policyTS(time.Now())); err == nil {
		t.Error("an old write was accepted")
	}
	mustPutHandoff(t, s, "a1", "verified", mintHandoffRef(t, s, "a1"))
	if _, err := s.db.Exec(old, "a1", "old", policyTS(time.Now())); err == nil {
		t.Error("an old write replaced a verified note")
	}
	wantHandoff(t, s, "a1", "verified")
}

// Every change that narrows what an agent may see removes its note and makes
// its proofs stale, in the transaction of the change.
func TestAgentHandoffRevocation(t *testing.T) {
	ctx := context.Background()
	actor := domain.ActorNamed("test")
	text := "changed"
	const both, onlyA1, none = "a1 a2", "a1", ""
	for _, c := range []struct {
		name    string
		revoked string
		change  func(s *Store) error
	}{
		{"agent disabled", onlyA1, func(s *Store) error {
			return s.UpdateAgentSwitch(ctx, "a1", &domain.AgentSwitch{Enabled: false, Step: domain.SwitchOff})
		}},
		{"team move", onlyA1, func(s *Store) error {
			return s.UpdateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "tm_2", Project: "p1"})
		}},
		{"agent rename", onlyA1, func(s *Store) error {
			return s.UpdateAgent(ctx, &domain.Agent{ID: "a1", Name: "new", TeamID: "tm_1", Project: "p1"})
		}},
		{"project move", onlyA1, func(s *Store) error {
			return s.UpdateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "tm_1", Project: "p2"})
		}},
		{"membership removed", onlyA1, func(s *Store) error { return s.RemoveTeamMember(ctx, "tm_2", domain.MemberKindAgent, "a1") }},
		{"role lost", onlyA1, func(s *Store) error {
			return s.SetAgentRoles(ctx, "a1", []domain.AgentRole{{RoleID: "rl-b", Priority: 0}})
		}},
		{"role parent lost", both, func(s *Store) error { return s.UpdateRole(ctx, "rl-a", "a", "") }},
		{"rule deleted", both, func(s *Store) error { return s.DeletePolicyRule(ctx, "rule") }},
		{"rule narrowed", both, func(s *Store) error {
			return s.UpdatePolicyRule(ctx, &domain.PolicyRule{ID: "rule", Team: "*", Principals: []string{"group:ops"}, Capabilities: []string{"task:read"}})
		}},
		{"policy replaced", both, func(s *Store) error { _, err := s.ReplacePolicy(ctx, &domain.PolicySnapshot{}); return err }},
		{"group member removed", both, func(s *Store) error { return s.RemovePolicyGroupMember(ctx, "ops", "a1") }},
		{"group deleted", both, func(s *Store) error { return s.DeletePolicyGroup(ctx, "ops") }},
		{"bundle narrowed", both, func(s *Store) error {
			_, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "kit", Grants: privilegedGrants()}, domain.BundleGuard{})
			return err
		}},
		{"assignment changed", both, func(s *Store) error {
			_, err := s.UpdateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba", Bundle: "kit", Target: "a2"}, domain.BundleGuard{})
			return err
		}},
		{"assignment deleted", both, func(s *Store) error { _, err := s.DeleteBundleAssignment(ctx, "ba", domain.BundleGuard{}); return err }},
		{"team memory disabled", both, func(s *Store) error {
			mode := domain.MemoryDisabled
			return s.UpdateTeam(ctx, "tm_1", domain.TeamUpdate{Memory: &mode})
		}},
		{"team without org memory", both, func(s *Store) error {
			mode := domain.OrgMemoryNone
			return s.UpdateTeam(ctx, "tm_1", domain.TeamUpdate{OrgMemory: &mode})
		}},
		{"project memory disabled", onlyA1, func(s *Store) error { _, err := s.SetProjectMemory(ctx, "prj_1", domain.MemoryDisabled); return err }},
		{"project moved to a team", both, func(s *Store) error { _, err := s.UpdateProject(ctx, "prj_1", "", "tm_2"); return err }},
		{"org memory changed", both, func(s *Store) error {
			return errOf(s.UpdateDocument(ctx, "doc-org", domain.DocumentUpdate{Title: "t", Content: text}, actor))
		}},
		{"org memory deleted", both, func(s *Store) error { return s.DeleteDocument(ctx, "doc-org", nil, actor) }},
		{"team memory deleted", both, func(s *Store) error { return s.DeleteDocument(ctx, "doc-team", nil, actor) }},
		{"project memory deleted", both, func(s *Store) error { return s.DeleteDocument(ctx, "doc-project", nil, actor) }},
		{"role document deleted", both, func(s *Store) error { return s.DeleteDocument(ctx, "doc-role", nil, actor) }},
		{"own memory deleted", onlyA1, func(s *Store) error { return s.DeleteDocument(ctx, "doc-own", nil, actor) }},
		{"api key revoked", onlyA1, func(s *Store) error { return s.RevokeAPIKey(ctx, "ak-a1", time.Now()) }},
		{"api key scopes changed", onlyA1, func(s *Store) error {
			_, err := s.db.Exec(`UPDATE api_keys SET scopes = '["task:read"]' WHERE id = 'ak-a1'`)
			return err
		}},
		{"api key deleted", onlyA1, func(s *Store) error { _, err := s.db.Exec("DELETE FROM api_keys WHERE id = 'ak-a1'"); return err }},
		{"document moved", both, func(s *Store) error {
			_, err := s.db.Exec("UPDATE documents SET team_id = 'tm_2' WHERE id = 'doc-team'")
			return err
		}},

		// These take nothing away.
		{"switched on again", none, func(s *Store) error {
			return s.UpdateAgentSwitch(ctx, "a1", &domain.AgentSwitch{Enabled: true, Step: domain.SwitchOn})
		}},
		{"same roles reordered and one more", none, func(s *Store) error {
			return s.SetAgentRoles(ctx, "a1", []domain.AgentRole{{RoleID: "rl-b", Priority: 0}, {RoleID: "rl-base", Priority: 1}, {RoleID: "rl-a", Priority: 2}})
		}},
		{"person leaves a team", none, func(s *Store) error { return s.RemoveTeamMember(ctx, "tm_2", domain.MemberKindUser, "sub-1") }},
		{"rule added", none, func(s *Store) error {
			return s.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "more", Team: "*", Principals: []string{"a1"}, Capabilities: []string{"task:read"}})
		}},
		{"team keeps org memory", none, func(s *Store) error {
			mode := domain.OrgMemoryFull
			return s.UpdateTeam(ctx, "tm_1", domain.TeamUpdate{OrgMemory: &mode})
		}},
		{"rule described", none, func(s *Store) error {
			return s.UpdatePolicyRule(ctx, &domain.PolicyRule{ID: "rule", Team: "*", Principals: []string{"group:ops"}, Capabilities: []string{"task:read", "task:write"}, Description: "x"})
		}},
		{"api key used", none, func(s *Store) error { return s.TouchAPIKeyLastUsed(ctx, "ak-a1", time.Now()) }},
		{"own memory changed", none, func(s *Store) error {
			return errOf(s.UpdateDocument(ctx, "doc-own", domain.DocumentUpdate{Title: "t", Content: text}, actor))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := handoffFixture(t)
			refs, gens := map[string]string{}, map[string]int64{}
			for _, id := range []string{"a1", "a2"} {
				refs[id], gens[id] = mintHandoffRef(t, s, id), authzGeneration(t, s, id)
				mustPutHandoff(t, s, id, "before", refs[id])
			}
			if err := c.change(s); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"a1", "a2"} {
				_, err := putHandoff(s, id, "late", refs[id])
				if !strings.Contains(c.revoked, id) {
					if gen := authzGeneration(t, s, id); err != nil || gen != gens[id] {
						t.Errorf("%s: generation %d -> %d, put = %v; want no change", id, gens[id], gen, err)
					}
					continue
				}
				wantErr(t, "late put of "+id, err, domain.ErrHandoffProofStale)
				wantHandoff(t, s, id, "")
				if gen := authzGeneration(t, s, id); gen <= gens[id] {
					t.Errorf("%s: generation %d -> %d, want it to advance", id, gens[id], gen)
				}
			}
		})
	}
}

// The generation outlives the notes: neither a regrant nor an empty slot makes
// an old proof valid again.
func TestAgentHandoffRevokeRegrant(t *testing.T) {
	s := handoffFixture(t)
	ctx := context.Background()
	stale := mintHandoffRef(t, s, "a1") // no note yet
	roles := []domain.AgentRole{{RoleID: "rl-a", Priority: 0}, {RoleID: "rl-b", Priority: 1}}
	for _, r := range [][]domain.AgentRole{nil, roles} {
		if err := s.SetAgentRoles(ctx, "a1", r); err != nil {
			t.Fatal(err)
		}
	}
	_, err := putHandoff(s, "a1", "stale", stale)
	wantErr(t, "stale put after the regrant", err, domain.ErrHandoffProofStale)
	wantHandoff(t, s, "a1", "")

	// Nor does a late write touch the note of a newer session.
	mustPutHandoff(t, s, "a1", "clean", mintHandoffRef(t, s, "a1"))
	_, err = putHandoff(s, "a1", "stale", stale)
	wantErr(t, "stale put over a new note", err, domain.ErrHandoffProofStale)
	wantHandoff(t, s, "a1", "clean")

	if _, err := s.db.Exec("UPDATE agent_authz SET authz_generation = 1"); err == nil {
		t.Error("the generation went back")
	}
}

// A revocation that is rolled back changes nothing.
func TestAgentHandoffRevocationRolledBack(t *testing.T) {
	s := handoffFixture(t)
	ctx := context.Background()
	ref := mintHandoffRef(t, s, "a1")
	mustPutHandoff(t, s, "a1", "note", ref)
	err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		if err := tx.DeletePolicyRule(ctx, "rule"); err != nil {
			return err
		}
		if _, err := tx.PutAgentHandoff(ctx, domain.HandoffWrite{AgentID: "a1", Content: "x", ContextRef: ref}); !errors.Is(err, domain.ErrHandoffProofStale) {
			t.Errorf("put in the revocation's transaction = %v", err)
		}
		return errGuardRefused
	})
	wantErr(t, "refused write", err, errGuardRefused)
	wantHandoff(t, s, "a1", "note")
	mustPutHandoff(t, s, "a1", "again", ref)
}

// Put and revoke race in both commit orders. Whichever commits first, no note
// of the old generation is left.
func TestAgentHandoffPutRevokeRace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	revoke := func(s *Store) error { return s.DeleteDocument(ctx, "doc-org", nil, domain.ActorNamed("test")) }

	t.Run("put commits first", func(t *testing.T) {
		s := handoffFixture(t)
		ref := mintHandoffRef(t, s, "a1")
		done := make(chan error, 1)
		if err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
			if _, err := tx.PutAgentHandoff(ctx, domain.HandoffWrite{AgentID: "a1", Content: "x", ContextRef: ref}); err != nil {
				return err
			}
			go func() { done <- revoke(s) }()
			select {
			case err := <-done:
				t.Errorf("the revocation finished (%v) before the put", err)
				done <- err
			case <-time.After(100 * time.Millisecond):
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		wantHandoff(t, s, "a1", "")
	})

	t.Run("revoke commits first", func(t *testing.T) {
		s := handoffFixture(t)
		ref := mintHandoffRef(t, s, "a1")
		tx, err := s.pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback() //nolint:errcheck
		if _, err := tx.Exec("DELETE FROM documents WHERE id = 'doc-org'"); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				_, err := tx.PutAgentHandoff(ctx, domain.HandoffWrite{AgentID: "a1", Content: "x", ContextRef: ref})
				return err
			})
		}()
		select {
		case err := <-done:
			t.Fatalf("the put finished (%v) before the revocation", err)
		case <-time.After(100 * time.Millisecond):
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		wantErr(t, "put after the revocation", <-done, domain.ErrHandoffProofStale)
		wantHandoff(t, s, "a1", "")
	})
}

// A cleanup with the version it read races a second write of the same session.
// The second note stays, or is written after the delete.
func TestAgentHandoffStaleDeleteRace(t *testing.T) {
	s := handoffFixture(t)
	ref := mintHandoffRef(t, s, "a1")
	for range 20 {
		first := mustPutHandoff(t, s, "a1", "first", ref)
		deleted := make(chan error, 1)
		go func() { deleted <- s.DeleteAgentHandoff(context.Background(), "a1", first.NoteVersion) }()
		mustPutHandoff(t, s, "a1", "second", ref)
		if err := <-deleted; err != nil && !errors.Is(err, domain.ErrHandoffVersionMismatch) {
			t.Fatal(err)
		}
		wantHandoff(t, s, "a1", "second")
	}
}

func TestAgentHandoffsMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	seed, err := s.GetBasePrompt(ctx, domain.ShutdownHandoffPromptID)
	if err != nil {
		t.Fatal(err)
	}
	if seed.Name != "shutdown-handoff" || !seed.Enabled || !strings.Contains(seed.Content, "hive handoff set --content-file -") {
		t.Fatalf("seed = %+v", seed)
	}

	if err := migrateDownTo(s, 13); err != nil {
		t.Fatalf("down: %v", err)
	}
	// Raw SQL: the store expects the columns of the latest schema.
	var seeds int
	if err := s.db.QueryRow(policySQL("SELECT COUNT(*) FROM base_prompts WHERE id = ?"), seed.ID).Scan(&seeds); err != nil || seeds != 0 {
		t.Fatalf("seeds after down = %d, %v", seeds, err)
	}
	if _, err := s.db.Exec("SELECT 1 FROM agent_handoffs"); err == nil {
		t.Fatal("agent_handoffs still exists after down")
	}

	// An operator's existing row wins over the seed.
	if _, err := s.db.Exec(policySQL("INSERT INTO base_prompts (id, name, content, created_at, updated_at) VALUES (?, ?, ?, ?, ?)"),
		seed.ID, seed.Name, "custom", policyTS(seed.CreatedAt), policyTS(seed.UpdatedAt)); err != nil {
		t.Fatal(err)
	}
	if err := migrateUp(s); err != nil {
		t.Fatalf("up: %v", err)
	}
	if got, err := s.GetBasePrompt(ctx, seed.ID); err != nil || got.Content != "custom" {
		t.Fatalf("after re-up = %+v, %v", got, err)
	}
}

// Notes from before migration 066 are kept apart and never marked as verified.
func TestHandoffAuthorizationMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if err := s.CreateTeam(ctx, &domain.Team{ID: "tm_1", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "a2"} {
		if err := s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm_1"}); err != nil {
			t.Fatal(err)
		}
	}
	mustPutHandoff(t, s, "a2", "verified", mintHandoffRef(t, s, "a2"))
	if err := migrateDownTo(s, 65); err != nil {
		t.Fatalf("down: %v", err)
	}
	if _, err := s.db.Exec(policySQL("INSERT INTO agent_handoffs (agent_id, content, updated_at) VALUES (?, ?, ?)"),
		"a1", "legacy", policyTS(time.Now())); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "agent_handoffs"); n != 2 {
		t.Fatalf("%d notes after down, want 2", n)
	}
	if err := migrateUp(s); err != nil {
		t.Fatalf("up: %v", err)
	}
	for _, id := range []string{"a1", "a2"} {
		wantHandoff(t, s, id, "")
		if gen := authzGeneration(t, s, id); gen != 1 {
			t.Errorf("generation of %s = %d, want 1", id, gen)
		}
	}
	if verified, apart := countRows(t, s, "agent_handoffs"), countRows(t, s, "agent_handoffs_unverified"); verified != 0 || apart != 2 {
		t.Errorf("%d verified and %d unverified notes after up, want 0 and 2", verified, apart)
	}
	mustPutHandoff(t, s, "a1", "new", mintHandoffRef(t, s, "a1"))
	wantHandoff(t, s, "a1", "new")

	// Down keeps the notes that an older Hive can use.
	if err := migrateDownTo(s, 65); err != nil {
		t.Fatalf("down: %v", err)
	}
	if n := countRows(t, s, "agent_handoffs"); n != 2 {
		t.Errorf("%d notes after down, want 2", n)
	}
}
