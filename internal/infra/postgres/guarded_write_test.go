// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim between the sqlite and postgres stores.

var errGuardRefused = errors.New("refused by the guard")

func guardedCall(op, id string) domain.ProvisioningCall {
	return domain.ProvisioningCall{
		ProvisioningKey: domain.ProvisioningKey{Caller: "flow", ActorIssuer: "iss", ActorSubject: "sub", TeamID: "tm-main", Operation: op, IdempotencyKey: id},
		OperationID:     "op-" + id, RequestHash: "hash-" + id,
	}
}

func noResponse() ([]byte, error) { return []byte("{}"), nil }

func manualEnrollment(id, agentID string) *domain.AgentEnrollment {
	return &domain.AgentEnrollment{ID: id, AgentID: agentID, TeamID: "tm-main", Mode: domain.EnrollmentManual, Status: domain.EnrollmentWaiting}
}

// openGuardedStore has something to change for each write of
// domain.GuardedWriter.
func openGuardedStore(t *testing.T) *Store {
	t.Helper()
	s := openPolicyTestStore(t)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"main", "empty"} {
		must(s.CreateTeam(ctx, &domain.Team{ID: "tm-" + id, Name: id}))
	}
	for _, id := range []string{"plain", "update", "delete"} {
		must(s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id + "-name", TeamID: "tm-main"}))
	}
	for _, id := range []string{"held", "free", "delete"} {
		must(s.CreateRole(ctx, &domain.Role{ID: "rl-" + id, Name: id}))
	}
	must(s.SetAgentRoles(ctx, "plain", []domain.AgentRole{{AgentID: "plain", RoleID: "rl-held"}}))
	must(s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm-main", Kind: domain.MemberKindUser, Principal: "sub-1", Username: "ann"}))
	for _, name := range []string{"ops", "delete"} {
		must(s.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: name, Members: []string{"plain"}}))
		must(s.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "rule-" + name, Team: "*", Principals: []string{"group:" + name}, Capabilities: []string{"task:read"}}))
	}
	must(s.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-old", Name: "old", Principal: "plain", KeyPrefix: "p", KeyHash: "h-old"}))
	for _, name := range []string{"kit", "spare"} {
		_, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: name, Grants: ordinaryGrants()}, domain.BundleGuard{})
		must(err)
		_, err = s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba-" + name, Bundle: name, Target: "plain-name"}, domain.BundleGuard{})
		must(err)
	}
	_, _, err := s.BeginAgentEnrollment(ctx, guardedCall(domain.OpEnrollAgent, "enrolled"), manualEnrollment("enr-old", "plain"))
	must(err)
	_, _, err = s.ProvisionAgent(ctx, guardedCall(domain.OpProvisionAgent, "made"),
		&domain.Agent{ID: "made", Name: "made", TeamID: "tm-main"}, domain.ProjectPlacement{}, nil, noResponse)
	must(err)
	must(s.SetWorkerPoolEligible(ctx, "plain", true))
	for _, id := range []string{"sign", "finish"} {
		beginWorker(t, s, id, "plain", 1)
		must(s.SetWorkerEnrollmentToken(ctx, "wen-"+id, "token", time.Now().Add(time.Hour)))
	}
	_, _, _, err = s.BeginWorkerSigning(ctx, workerClaim("finish", "plain"))
	must(err)
	return s
}

// guardedWrites has a write that succeeds on openGuardedStore, in this order,
// for each method of domain.GuardedWriter.
var guardedWrites = []struct {
	method string
	write  func(ctx context.Context, w domain.GuardedWriter) error
}{
	{"UpdateTeam", func(ctx context.Context, w domain.GuardedWriter) error {
		name, mode := "renamed", domain.OrgMemoryNone
		return w.UpdateTeam(ctx, "tm-empty", domain.TeamUpdate{Name: &name, OrgMemory: &mode})
	}},
	{"CreatePolicyGroup", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: "new", Members: []string{"plain"}})
	}},
	{"UpdatePolicyGroup", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.UpdatePolicyGroup(ctx, &domain.PolicyGroup{Name: "ops", Description: "changed"})
	}},
	{"DeletePolicyGroup", func(ctx context.Context, w domain.GuardedWriter) error { return w.DeletePolicyGroup(ctx, "delete") }},
	{"AddPolicyGroupMember", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.AddPolicyGroupMember(ctx, "ops", "update")
	}},
	{"RemovePolicyGroupMember", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.RemovePolicyGroupMember(ctx, "ops", "plain")
	}},
	{"CreatePolicyRule", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "rule-new", Team: "*", Principals: []string{"plain"}, Capabilities: []string{"task:read"}})
	}},
	{"UpdatePolicyRule", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.UpdatePolicyRule(ctx, &domain.PolicyRule{ID: "rule-ops", Team: "*", Principals: []string{"plain"}, Capabilities: []string{"task:write"}})
	}},
	{"DeletePolicyRule", func(ctx context.Context, w domain.GuardedWriter) error { return w.DeletePolicyRule(ctx, "rule-delete") }},
	{"DeleteTeam", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.DeleteTeam(ctx, "tm-empty", domain.Actor{})
	}},
	{"UpsertTeamMember", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm-main", Kind: domain.MemberKindUser, Principal: "sub-2", Username: "bob"})
	}},
	{"RemoveTeamMember", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.RemoveTeamMember(ctx, "tm-main", domain.MemberKindUser, "sub-1")
	}},
	{"CreateAgent", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.CreateAgent(ctx, &domain.Agent{ID: "new", Name: "new", TeamID: "tm-main"})
	}},
	{"UpdateAgent", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.UpdateAgent(ctx, &domain.Agent{ID: "update", Name: "renamed", TeamID: "tm-main"})
	}},
	{"DeleteAgent", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.DeleteAgent(ctx, "delete", domain.Actor{})
	}},
	{"SetAgentRoles", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.SetAgentRoles(ctx, "plain", []domain.AgentRole{{AgentID: "plain", RoleID: "rl-free"}})
	}},
	{"SetAgentAccess", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.SetAgentAccess(ctx, "update", domain.AgentAccess{State: domain.AgentAccessDisabled, ChangedBy: "test"})
	}},
	{"UpdateRole", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.UpdateRole(ctx, "rl-free", "renamed", "")
	}},
	{"DeleteRole", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.DeleteRole(ctx, "rl-delete", domain.Actor{})
	}},
	{"ProvisionTeam", func(ctx context.Context, w domain.GuardedWriter) error {
		_, _, err := w.ProvisionTeam(ctx, guardedCall(domain.OpProvisionTeam, "team"), &domain.Team{ID: "tm-prov", Name: "prov"},
			&domain.TeamMember{Kind: domain.MemberKindUser, Principal: "sub-1", Username: "ann"}, noResponse)
		return err
	}},
	{"ProvisionAgent", func(ctx context.Context, w domain.GuardedWriter) error {
		_, _, err := w.ProvisionAgent(ctx, guardedCall(domain.OpProvisionAgent, "prov"), &domain.Agent{ID: "prov", Name: "prov", TeamID: "tm-main"},
			domain.ProjectPlacement{}, []domain.AgentRole{{AgentID: "prov", RoleID: "rl-held"}}, noResponse)
		return err
	}},
	{"FenceAgentCleanup", func(ctx context.Context, w domain.GuardedWriter) error {
		_, _, gone, err := w.FenceAgentCleanup(ctx, guardedCall(domain.OpCleanupAgent, "clean"),
			domain.CleanupTarget{ResourceID: "made", ExpectedKey: "made", ExpectedRevision: 1}, time.Minute)
		if err == nil && gone {
			return errors.New("the agent is gone")
		}
		return err
	}},
	{"CreateAPIKey", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-new", Name: "new", Principal: "plain", KeyPrefix: "p", KeyHash: "h-new"})
	}},
	{"CreateAPIKeyWithAgent", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.CreateAPIKeyWithAgent(ctx, &domain.APIKey{ID: "ak-worker", Name: "worker", Principal: "worker", KeyPrefix: "p", KeyHash: "h-worker"},
			&domain.Agent{ID: "worker", Name: "worker", TeamID: "tm-main"})
	}},
	{"RevokeAPIKey", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.RevokeAPIKey(ctx, "ak-old", time.Now())
	}},
	{"UpdatePolicyBundle", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "kit", Label: "changed", Grants: ordinaryGrants()}, domain.BundleGuard{})
		return err
	}},
	{"CreateBundleAssignment", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba-new", Bundle: "kit", Target: "team:main"}, domain.BundleGuard{})
		return err
	}},
	{"UpdateBundleAssignment", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.UpdateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba-kit", Bundle: "spare", Target: "team:main"}, domain.BundleGuard{})
		return err
	}},
	{"DeleteBundleAssignment", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.DeleteBundleAssignment(ctx, "ba-spare", domain.BundleGuard{})
		return err
	}},
	{"BeginAgentEnrollment", func(ctx context.Context, w domain.GuardedWriter) error {
		_, _, err := w.BeginAgentEnrollment(ctx, guardedCall(domain.OpEnrollAgent, "enroll"), manualEnrollment("enr-new", "update"))
		return err
	}},
	{"SetWorkerPoolEligible", func(ctx context.Context, w domain.GuardedWriter) error {
		return w.SetWorkerPoolEligible(ctx, "update", true)
	}},
	{"BeginWorkerEnrollment", func(ctx context.Context, w domain.GuardedWriter) error {
		_, _, err := w.BeginWorkerEnrollment(ctx, guardedCall(domain.OpEnrollWorker, "new"), workerEnrollment("new", "plain", 1))
		return err
	}},
	{"BeginWorkerSigning", func(ctx context.Context, w domain.GuardedWriter) error {
		_, _, _, err := w.BeginWorkerSigning(ctx, workerClaim("sign", "plain"))
		return err
	}},
	{"FinishWorkerSigning", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.FinishWorkerSigning(ctx, "op-finish", issuedWorker("finish"))
		return err
	}},
	{"MintHandoffContextRef", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.MintHandoffContextRef(ctx, "plain")
		return err
	}},
	{"PutAgentHandoff", func(ctx context.Context, w domain.GuardedWriter) error {
		ref, err := w.MintHandoffContextRef(ctx, "plain")
		if err != nil {
			return err
		}
		_, err = w.PutAgentHandoff(ctx, domain.HandoffWrite{AgentID: "plain", Content: "note", ContextRef: ref})
		return err
	}},
	{"DeleteAgentHandoff", func(ctx context.Context, w domain.GuardedWriter) error {
		h, err := w.(*Store).GetAgentHandoff(ctx, "plain")
		if err != nil {
			return err
		}
		return w.DeleteAgentHandoff(ctx, "plain", h.NoteVersion)
	}},
	{"ChangeFleetPause", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.ChangeFleetPause(ctx, domain.FleetPauseChange{All: true, Mode: domain.PauseImmediate})
		return err
	}},
	{"RevokeEnrollment", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.RevokeEnrollment(ctx, guardedCall(domain.OpRevokeEnrollment, "revoke"), "enr-old")
		return err
	}},
	// Last: nothing else may use the agent afterwards.
	{"BeginAgentDelete", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.BeginAgentDelete(ctx, "update", "test")
		return err
	}},
	{"ReplacePolicy", func(ctx context.Context, w domain.GuardedWriter) error {
		_, err := w.ReplacePolicy(ctx, &domain.PolicySnapshot{Groups: []domain.PolicyGroup{{Name: "replaced", Members: []string{"plain"}}}})
		return err
	}},
}

// guardedState is all that the writes in guardedWrites change.
func guardedState(t *testing.T, s *Store) string {
	t.Helper()
	ctx := context.Background()
	out := ""
	add := func(v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out += fmt.Sprintf("%+v\n", v)
	}
	snap, err := s.GetPolicySnapshot(ctx)
	add(*snap, err)
	dir, err := s.GetTeamDirectory(ctx)
	add(*dir, err)
	add(s.ListRoleHolders(ctx))
	roles, err := s.ListRoles(ctx, "")
	for _, r := range roles {
		add(*r, err)
	}
	agents, err := s.ListAgents(ctx, "")
	for _, a := range agents {
		add(*a, err)
	}
	keys, err := s.ListAPIKeys(ctx, "")
	for _, k := range keys {
		add([]any{k.ID, k.RevokedAt != nil}, err)
	}
	add(s.GetBundlesRevision(ctx))
	add(s.ListPolicyBundles(ctx))
	add(s.ListBundleAssignments(ctx))
	enrollments, err := s.ListAgentEnrollments(ctx, "", "")
	for _, e := range enrollments {
		add(*e, err)
	}
	workers, err := s.ListOpenWorkerEnrollments(ctx)
	for _, e := range workers {
		add(*e, err)
	}
	var pool int
	add(nil, s.db.QueryRow(policySQL("SELECT COUNT(*) FROM agents WHERE worker_pool_eligible = ?"), policyBool(true)).Scan(&pool))
	out += fmt.Sprint("pool ", pool, "\n")
	var fenced, ops, revisions int
	add(nil, s.db.QueryRow("SELECT COUNT(*) FROM policy_bundle_revisions").Scan(&revisions))
	add(nil, s.db.QueryRow("SELECT COUNT(*) FROM agents WHERE cleanup_fence <> ''").Scan(&fenced))
	add(nil, s.db.QueryRow("SELECT COUNT(*) FROM provisioning_operations").Scan(&ops))
	var refs, notes, unverified int
	add(nil, s.db.QueryRow("SELECT COUNT(*) FROM handoff_context_refs").Scan(&refs))
	add(nil, s.db.QueryRow("SELECT COUNT(*) FROM agent_handoffs").Scan(&notes))
	add(nil, s.db.QueryRow("SELECT COUNT(*) FROM agent_handoffs_unverified").Scan(&unverified))
	var pauses int
	add(nil, s.db.QueryRow("SELECT revision FROM fleet_pause").Scan(&pauses))
	return out + fmt.Sprint(fenced, ops, revisions, refs, notes, unverified, pauses)
}

// Every guarded write is undone when the guard refuses, whether it ran before
// the refusal or not, and saved otherwise.
func TestGuardedWrite_EveryMethod(t *testing.T) {
	covered := map[string]bool{}
	for _, c := range guardedWrites {
		covered[c.method] = true
	}
	methods := reflect.TypeFor[domain.GuardedWriter]()
	for i := range methods.NumMethod() {
		if name := methods.Method(i).Name; !covered[name] {
			t.Errorf("guardedWrites has no %s", name)
		}
	}
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, c := range guardedWrites {
		before := guardedState(t, s)
		err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
			if err := c.write(ctx, tx); err != nil {
				t.Errorf("%s: %v", c.method, err)
			}
			return errGuardRefused
		})
		if err != errGuardRefused { //nolint:errorlint // must be the same error
			t.Errorf("%s: refused write = %v, want the guard's error", c.method, err)
		}
		if after := guardedState(t, s); after != before {
			t.Errorf("%s: refused write changed\n%s\nto\n%s", c.method, before, after)
		}
		if err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error { return c.write(ctx, tx) }); err != nil {
			t.Errorf("%s: %v", c.method, err)
		}
		if after := guardedState(t, s); after == before {
			t.Errorf("%s: accepted write changed nothing", c.method)
		}
	}
}

// A method that fails half-way must not leave its first half behind when the
// caller goes on.
func TestGuardedWrite_DroppedErrorCommitsNothing(t *testing.T) {
	s := openGuardedStore(t)
	ctx := context.Background()
	before := guardedState(t, s)
	err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		if err := tx.SetAgentRoles(ctx, "plain", []domain.AgentRole{{AgentID: "plain", RoleID: "rl-missing"}}); err == nil {
			t.Error("a missing role was accepted")
		}
		return nil
	})
	if err == nil {
		t.Error("a guarded write with a failed write was committed")
	}
	if after := guardedState(t, s); after != before {
		t.Errorf("changed\n%s\nto\n%s", before, after)
	}
}

// promotions change what a guard decides, each through another table.
var promotions = map[string]func(ctx context.Context, s *Store) error{
	"group member": func(ctx context.Context, s *Store) error { return s.AddPolicyGroupMember(ctx, "ops", "update") },
	"rule": func(ctx context.Context, s *Store) error {
		return s.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "rule-admin", Team: "*", Principals: []string{"plain"}, Capabilities: []string{"policy:admin"}})
	},
	"bundle": func(ctx context.Context, s *Store) error {
		_, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "admin", Grants: privilegedGrants()}, domain.BundleGuard{})
		if err != nil {
			return err
		}
		_, err = s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "ba-1", Bundle: "admin", Target: "plain"}, domain.BundleGuard{})
		return err
	},
	"team member": func(ctx context.Context, s *Store) error {
		return s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm-main", Kind: domain.MemberKindUser, Principal: "sub-9", Username: "zoe"})
	},
	"agent move": func(ctx context.Context, s *Store) error {
		return s.UpdateAgent(ctx, &domain.Agent{ID: "plain", Name: "plain-name", TeamID: "tm-empty"})
	},
	"agent role": func(ctx context.Context, s *Store) error {
		return s.SetAgentRoles(ctx, "update", []domain.AgentRole{{AgentID: "update", RoleID: "rl-held"}})
	},
	"role of a person": func(ctx context.Context, s *Store) error {
		return s.GrantUserRole(ctx, "sub-1", "rl-free", domain.ActorNamed("test"))
	},
	"role of a team": func(ctx context.Context, s *Store) error {
		return s.GrantTeamRole(ctx, "tm-main", "rl-held", domain.ActorNamed("test"))
	},
	"role name": func(ctx context.Context, s *Store) error { return s.UpdateRole(ctx, "rl-held", "boss", "") },
	"oidc principal": func(ctx context.Context, s *Store) error {
		return s.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-1", Username: "ann", Groups: []string{"admin"}, LastSeenAt: time.Now()})
	},
	"api key": func(ctx context.Context, s *Store) error {
		return s.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-race", Name: "race", Principal: "plain", KeyPrefix: "p", KeyHash: "h-race"})
	},
}

// guardView is all that a guard may decide on.
func guardView(ctx context.Context, r domain.GuardReader) (string, error) {
	snap, err := r.GetPolicySnapshot(ctx)
	if err != nil {
		return "", err
	}
	bundles, err := r.ListBundleAssignments(ctx)
	if err != nil {
		return "", err
	}
	people, err := r.ListOIDCPrincipals(ctx)
	if err != nil {
		return "", err
	}
	dir, err := r.GetTeamDirectory(ctx)
	if err != nil {
		return "", err
	}
	holders, err := r.ListRoleHolders(ctx)
	if err != nil {
		return "", err
	}
	keys, err := r.ListAPIKeys(ctx, "")
	return fmt.Sprintf("%+v %+v %+v %+v %v %d", *snap, bundles, people, *dir, holders, len(keys)), err
}

// While a guarded write runs, no other write changes what its guard saw.
func TestGuardedWrite_HoldsBackPromotions(t *testing.T) {
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for name, promote := range promotions {
		var first, last string
		promoted := make(chan error, 1)
		err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) (err error) {
			if first, err = guardView(ctx, tx); err != nil {
				return err
			}
			go func() { promoted <- promote(ctx, s) }()
			select {
			case err := <-promoted:
				t.Errorf("%s: finished (%v) during the guarded write", name, err)
				promoted <- err
			case <-time.After(100 * time.Millisecond):
			}
			last, err = guardView(ctx, tx)
			return err
		})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if first != last {
			t.Errorf("%s: the guard's view changed from\n%s\nto\n%s", name, first, last)
		}
		if err := <-promoted; err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if now, err := guardView(ctx, s); err != nil || now == first {
			t.Errorf("%s: the promotion changed nothing (%v)", name, err)
		}
	}
}

// A guarded write that starts while a promotion is being saved waits for it,
// also longer than one lock wait, and its guard sees it.
func TestGuardedWrite_SeesPendingPromotion(t *testing.T) {
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(ctx, policySQL("INSERT INTO policy_group_members (group_name, principal, created_at) VALUES (?, ?, ?)"),
		"ops", "update", policyTS(time.Now())); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
			g, err := tx.GetPolicyGroup(ctx, "ops")
			if err != nil {
				return err
			}
			if len(g.Members) == 2 {
				return errGuardRefused
			}
			return tx.DeleteAgent(ctx, "update", domain.Actor{})
		})
	}()
	select {
	case err := <-done:
		t.Fatalf("guarded write did not wait: %v", err)
	case <-time.After(400 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, errGuardRefused) {
		t.Errorf("guarded write = %v, want the refusal", err)
	}
	if _, err := s.GetAgent(ctx, "update"); err != nil {
		t.Errorf("the agent of the refused write: %v", err)
	}
}

// Of concurrent guarded writes that each want to be the first, one wins.
func TestGuardedWrite_FirstKeyOnce(t *testing.T) {
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			errs[i] = s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				keys, err := tx.ListAPIKeys(ctx, "update")
				if err != nil {
					return err
				}
				if len(keys) > 0 {
					return errGuardRefused
				}
				id := fmt.Sprint("ak-first-", i)
				return tx.CreateAPIKey(ctx, &domain.APIKey{ID: id, Name: id, Principal: "update", KeyPrefix: "p", KeyHash: id})
			})
		})
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, errGuardRefused):
			t.Error(err)
		}
	}
	if keys, err := s.ListAPIKeys(ctx, "update"); err != nil || won != 1 || len(keys) != 1 {
		t.Errorf("%d writes won, %d keys (%v), want 1 of each", won, len(keys), err)
	}
}

// Guarded writes and all other writers of the same tables wait for each other
// without deadlocks.
func TestGuardedWrite_NoDeadlocks(t *testing.T) {
	s := openGuardedStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "b", Grants: ordinaryGrants()}, domain.BundleGuard{}); err != nil {
		t.Fatal(err)
	}
	writers := map[string]func(i int) error{
		"guarded member": func(int) error {
			return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				if _, err := guardView(ctx, tx); err != nil {
					return err
				}
				return tx.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm-main", Kind: domain.MemberKindUser, Principal: "sub-1", Username: "ann"})
			})
		},
		"guarded group": func(int) error {
			return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error { return tx.AddPolicyGroupMember(ctx, "ops", "update") })
		},
		"guarded assignment": func(i int) error {
			return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				_, err := tx.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: fmt.Sprint("ba-guarded-", i), Bundle: "b", Target: "plain"}, domain.BundleGuard{})
				return err
			})
		},
		"guarded enrollment": func(i int) error {
			id := fmt.Sprint("enr-", i)
			return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				if _, _, err := tx.BeginAgentEnrollment(ctx, guardedCall(domain.OpEnrollAgent, id), manualEnrollment(id, "update")); err != nil {
					return err
				}
				_, err := tx.RevokeEnrollment(ctx, guardedCall(domain.OpRevokeEnrollment, "revoke-"+id), id)
				return err
			})
		},
		"guarded worker": func(i int) error {
			return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				id := fmt.Sprint("race-", i)
				_, _, err := tx.BeginWorkerEnrollment(ctx, guardedCall(domain.OpEnrollWorker, id), workerEnrollment(id, "plain", 1))
				return err
			})
		},
		// Adding a wake spec locks the agent's row and then changes it.
		"wake spec": func(int) error {
			if err := s.PutAgentWakeSpec(ctx, &domain.AgentWakeSpec{AgentID: "update", NodeURL: "http://node.test"}); err != nil {
				return err
			}
			return s.DeleteAgentWakeSpec(ctx, "update")
		},
		"bundle update": func(int) error {
			_, err := s.UpdatePolicyBundle(ctx, &domain.PolicyBundle{Name: "b", Grants: ordinaryGrants()}, domain.BundleGuard{})
			return err
		},
		"agent": func(int) error {
			return s.UpdateAgent(ctx, &domain.Agent{ID: "update", Name: "update-name", TeamID: "tm-main"})
		},
		"roles": func(int) error {
			return s.SetAgentRoles(ctx, "plain", []domain.AgentRole{{AgentID: "plain", RoleID: "rl-held"}})
		},
		"rule": func(i int) error {
			return s.CreatePolicyRule(ctx, &domain.PolicyRule{ID: fmt.Sprint("rule-", i), Team: "*", Principals: []string{"x"}, Capabilities: []string{"task:read"}})
		},
		"bundle": func(i int) error {
			_, err := s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: fmt.Sprint("ba-", i), Bundle: "b", Target: "plain"}, domain.BundleGuard{})
			return err
		},
		"key use": func(int) error { return s.TouchAPIKeyLastUsed(ctx, "ak-old", time.Now()) },
	}
	var wg sync.WaitGroup
	for name, write := range writers {
		wg.Go(func() {
			for i := range 15 {
				if err := write(i); err != nil {
					t.Errorf("%s: %v", name, err)
					return
				}
			}
		})
	}
	wg.Wait()
}
