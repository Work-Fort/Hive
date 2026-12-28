// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// lateChangeStore runs change once, right before the next guarded write starts:
// after everything that the handler read earlier.
type lateChangeStore struct {
	domain.Store
	change func()
}

func (s *lateChangeStore) GuardedWrite(ctx context.Context, fn func(tx domain.GuardedTx) error) error {
	if change := s.change; change != nil {
		s.change = nil
		change()
	}
	return s.Store.GuardedWrite(ctx, fn)
}

// late runs call with change made after the handler's own reads, and fails
// when the handler makes no guarded write.
func (s *lateChangeStore) late(t *testing.T, change func(), call func()) {
	t.Helper()
	s.change = change
	call()
	if s.change != nil {
		s.change = nil
		t.Error("the handler made no guarded write")
	}
}

// guardedRecords is what the delegated writes in this file change.
func guardedRecords(t *testing.T, store domain.Store) string {
	t.Helper()
	ctx := context.Background()
	var out strings.Builder
	add := func(v any, err error) {
		t.Helper()
		must(t, err)
		fmt.Fprintf(&out, "%+v\n", v)
	}
	snap, err := store.GetPolicySnapshot(ctx)
	add(*snap, err)
	dir, err := store.GetTeamDirectory(ctx)
	add(*dir, err)
	add(store.ListRoleHolders(ctx))
	agents, err := store.ListAgents(ctx, "")
	for _, a := range agents {
		add([]any{a.ID, a.Name, a.TeamID}, err)
	}
	keys, err := store.ListAPIKeys(ctx, "")
	for _, k := range keys {
		add([]any{k.ID, k.RevokedAt != nil}, err)
	}
	add(store.GetBundlesRevision(ctx))
	add(store.ListPolicyBundles(ctx))
	add(store.ListBundleAssignments(ctx))
	enrollments, err := store.ListAgentEnrollments(ctx, "", "")
	for _, e := range enrollments {
		add(*e, err)
	}
	return out.String()
}

// Each delegated write is refused when what it touches becomes privileged
// after the handler started, and allowed otherwise.
func TestDelegated_GuardSeesLateChanges(t *testing.T) {
	const ops = "ops-tok"
	type env struct {
		*dbPolicyEnv
		teams map[string]*domain.Team
	}
	ctx := context.Background()
	admin := func(principal string) func(e env) error {
		return func(e env) error {
			return e.store.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "late", Team: "*", Principals: []string{principal}, Capabilities: []string{"policy:admin"}})
		}
	}
	carries := func(target string) func(e env) error {
		return func(e env) error {
			_, err := e.store.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "late", Bundle: "locks", Target: target}, domain.BundleGuard{AllowPrivileged: true})
			return err
		}
	}
	member := map[string]any{"kind": "user", "principal": "sub-new", "username": "new"}
	kit := map[string]any{"label": "x", "grants": []map[string]any{{"permission": "*:*:read"}}}
	assign := func(target string) map[string]any {
		return map[string]any{"bundle": "kit", "principals": []string{target}}
	}
	static := func(path string) func(env) string { return func(env) string { return path } }
	body := func(b any) func(env) any { return func(env) any { return b } }
	readers := func(suffix string) func(env) string {
		return func(e env) string { return "/v1/teams/" + e.teams["readers"].ID + suffix }
	}
	for _, c := range []struct {
		name, method string
		path         func(e env) string
		body         func(e env) any
		change       func(e env) error
		want         int // without the change
	}{
		{"create rule", http.MethodPost, static("/v1/policy/rules"), body(ruleBody("*", "plain", "task:read")), admin("plain"), 201},
		{"update rule", http.MethodPut, static("/v1/policy/rules/r-fresh"), body(ruleBody("*", "other", "task:read")), admin("fresh"), 200},
		{"update rule to", http.MethodPut, static("/v1/policy/rules/r-fresh"), body(ruleBody("*", "plain", "task:read")), admin("plain"), 200},
		{"delete rule", http.MethodDelete, static("/v1/policy/rules/r-fresh"), nil, admin("fresh"), 204},
		{"create group", http.MethodPost, static("/v1/policy/groups"), body(map[string]any{"name": "new", "members": []string{"plain"}}), admin("plain"), 201},
		{"create referenced group", http.MethodPost, static("/v1/policy/groups"), body(map[string]any{"name": "new"}), admin("group:new"), 201},
		{"update group", http.MethodPut, static("/v1/policy/groups/crew"), body(map[string]any{"description": "x"}), admin("group:crew"), 200},
		{"delete group", http.MethodDelete, static("/v1/policy/groups/crew"), nil, admin("group:crew"), 204},
		{"add group member", http.MethodPost, static("/v1/policy/groups/crew/members"), body(map[string]any{"principal": "plain"}), admin("plain"), 200},
		{"add member of group", http.MethodPost, static("/v1/policy/groups/crew/members"), body(map[string]any{"principal": "plain"}), admin("group:crew"), 200},
		{"remove group member", http.MethodDelete, static("/v1/policy/groups/crew/members/fresh"), nil, admin("fresh"), 204},

		{"create agent", http.MethodPost, static("/v1/agents"), func(e env) any { return e.newAgentBody("new") }, carries("team:team-a"), 201},
		{"create agent with name", http.MethodPost, static("/v1/agents"), func(e env) any { return e.newAgentBody("new") }, carries("new"), 201},
		{"create agent with rights", http.MethodPost, static("/v1/agents"), func(e env) any { return e.newAgentBody("new") }, admin("new"), 201},
		{"create agent like a human", http.MethodPost, static("/v1/agents"), func(e env) any { return e.newAgentBody("new") }, func(e env) error {
			return e.store.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-n", Username: "new", LastSeenAt: time.Now()})
		}, 201},
		{"move agent", http.MethodPut, static("/v1/agents/fresh"), func(e env) any {
			return map[string]any{"name": "fresh-name", "team_id": e.teams["readers"].ID}
		}, carries("team:readers"), 200},
		{"move admin", http.MethodPut, static("/v1/agents/fresh"), func(e env) any {
			return map[string]any{"name": "fresh-name", "team_id": e.teams["readers"].ID}
		}, admin("fresh"), 200},
		{"undo a late move", http.MethodPut, static("/v1/agents/fresh"), func(e env) any {
			return map[string]any{"name": "fresh-name", "team_id": e.teamA.ID}
		}, func(e env) error {
			a, err := e.store.GetAgent(ctx, "fresh")
			if err != nil {
				return err
			}
			a.TeamID = e.teams["secure"].ID
			return e.store.UpdateAgent(ctx, a)
		}, 200},
		{"rename agent", http.MethodPut, static("/v1/agents/fresh"), func(e env) any {
			return map[string]any{"name": "other-name", "team_id": e.teamA.ID}
		}, carries("other-name"), 200},
		{"delete agent", http.MethodDelete, static("/v1/agents/fresh"), nil, admin("fresh"), 204},
		{"set roles", http.MethodPut, static("/v1/agents/fresh/roles"), body(map[string]any{"roles": []map[string]any{{"role_id": "rl-writer", "priority": 1}}}), carries("role:writer"), 200},
		{"set roles of admin", http.MethodPut, static("/v1/agents/fresh/roles"), body(map[string]any{"roles": []map[string]any{{"role_id": "rl-writer", "priority": 1}}}), admin("fresh"), 200},
		{"rename role", http.MethodPut, static("/v1/roles/rl-writer"), body(map[string]any{"name": "author", "parent_id": ""}), carries("role:author"), 200},
		{"rename role with rights", http.MethodPut, static("/v1/roles/rl-writer"), body(map[string]any{"name": "author", "parent_id": ""}), carries("role:writer"), 200},
		{"delete role", http.MethodDelete, static("/v1/roles/rl-writer"), nil, carries("role:writer"), 204},

		{"add team member", http.MethodPut, readers("/members"), body(member), carries("team:readers"), 200},
		{"add admin to team", http.MethodPut, readers("/members"), body(member), admin("user:sub-new"), 200},
		{"remove team member", http.MethodDelete, readers("/members/user/sub-old"), nil, carries("team:readers"), 204},
		{"remove admin from team", http.MethodDelete, readers("/members/user/sub-old"), nil, admin("user:sub-old"), 204},
		{"delete team", http.MethodDelete, readers(""), nil, carries("team:readers"), 204},
		{"delete team of admin", http.MethodDelete, readers(""), nil, admin("user:sub-old"), 204},

		{"issue key", http.MethodPost, static("/v1/api-keys"), body(keyFor("unused", "task:read")), admin("unused"), 201},
		{"issue key to agent with rights", http.MethodPost, static("/v1/api-keys"), body(keyFor("unused", "task:read")), func(e env) error {
			return e.store.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "late", Team: "*", Principals: []string{"unused"}, Capabilities: []string{"task:read"}})
		}, 201},
		{"issue second key", http.MethodPost, static("/v1/api-keys"), body(keyFor("unused", "task:read")), func(e env) error {
			return e.store.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-late", Name: "late", Principal: "unused", KeyPrefix: "p", KeyHash: "h-late"})
		}, 201},
		{"update bundle", http.MethodPut, static("/v1/policy/bundles/kit"), body(kit), admin("fresh"), 200},
		{"assign bundle", http.MethodPost, static("/v1/policy/assignments"), body(assign("unused-name")), admin("unused"), 201},
		{"assign bundle to team", http.MethodPost, static("/v1/policy/assignments"), body(assign("team:readers")), admin("user:sub-old"), 201},
		{"move assignment from", http.MethodPut, static("/v1/policy/assignments/a-kit"), body(assign("unused-name")), admin("fresh"), 200},
		{"move assignment to", http.MethodPut, static("/v1/policy/assignments/a-kit"), body(assign("unused-name")), admin("unused"), 200},
		{"delete assignment", http.MethodDelete, static("/v1/policy/assignments/a-kit"), nil, admin("fresh"), 204},

		{"revoke key", http.MethodDelete, static("/v1/api-keys/ak-fresh"), nil, admin("fresh"), 204},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "-"), func(t *testing.T) {
			setup := func(t *testing.T, base domain.Store) (env, *lateChangeStore) {
				store := &lateChangeStore{Store: base}
				d, teams := newDelegatedEnvOn(t, store)
				e := env{d, teams}
				for _, id := range []string{"fresh", "unused"} {
					must(t, store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id + "-name", TeamID: e.teamA.ID}))
				}
				must(t, store.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: "crew", Members: []string{"fresh"}}))
				must(t, store.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "r-fresh", Team: "*", Principals: []string{"fresh"}, Capabilities: []string{"task:read"}}))
				must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: teams["readers"].ID, Kind: domain.MemberKindUser, Principal: "sub-old", Username: "old"}))
				must(t, store.CreateAPIKey(ctx, &domain.APIKey{ID: "ak-fresh", Name: "fresh", Principal: "fresh", KeyPrefix: "p", KeyHash: "h-fresh", Scopes: []string{"task:read"}}))
				_, err := store.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "kit", Grants: []domain.BundleGrant{{Permission: "*:*:read"}}}, domain.BundleGuard{})
				must(t, err)
				_, err = store.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "a-kit", Bundle: "kit", Target: "fresh-name"}, domain.BundleGuard{})
				must(t, err)
				return e, store
			}
			run := func(t *testing.T, e env, want int) {
				var b any
				if c.body != nil {
					b = c.body(e)
				}
				e.expect(want, c.method, c.path(e), ops, b)
			}
			forEachTestStore(t, func(t *testing.T, base domain.Store) {
				e, store := setup(t, base)
				var before string
				store.late(t, func() {
					must(t, c.change(e))
					before = guardedRecords(t, base)
				}, func() { run(t, e, http.StatusForbidden) })
				if after := guardedRecords(t, base); after != before {
					t.Errorf("the refused write changed\n%s\nto\n%s", before, after)
				}
			})
			t.Run("unchanged", func(t *testing.T) {
				base, err := openTestStore(t)
				must(t, err)
				t.Cleanup(func() { base.Close() })
				e, _ := setup(t, base)
				run(t, e, c.want)
			})
		})
	}
}

// Of concurrent requests for the first key of an agent, one gets it.
func TestDelegated_FirstKeyIsIssuedOnce(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e, _ := newDelegatedEnvOn(t, store)
		must(t, store.CreateAgent(context.Background(), &domain.Agent{ID: "fresh", Name: "fresh", TeamID: e.teamA.ID}))
		codes := make([]int, 8)
		var wg sync.WaitGroup
		for i := range codes {
			wg.Go(func() { codes[i], _ = e.do(http.MethodPost, "/v1/api-keys", "ops-tok", keyFor("fresh", "task:read")) })
		}
		wg.Wait()
		count := map[int]int{}
		for _, c := range codes {
			count[c]++
		}
		if count[http.StatusCreated] != 1 || count[http.StatusForbidden] != len(codes)-1 {
			t.Errorf("answers = %v, want one 201 and only 403 else", count)
		}
	})
}

// Provisioning makes the same checks with its writes.
func TestProvisioning_GuardSeesLateChanges(t *testing.T) {
	ctx := context.Background()
	carries := func(store domain.Store, target string) {
		_, err := store.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "locks", Grants: []domain.BundleGrant{{Permission: "hive:role:lock"}}}, domain.BundleGuard{})
		if err == nil {
			_, err = store.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: fmt.Sprint("late-", target), Bundle: "locks", Target: target}, domain.BundleGuard{})
		}
		if err != nil {
			t.Error(err)
		}
	}
	forEachTestStore(t, func(t *testing.T, base domain.Store) {
		store := &lateChangeStore{Store: base}
		e := newProvEnv(t, store)
		e.agent("k-old", "old", nil)

		agent := obj{"idempotency_key": "k-new", "agent": obj{"id": "new", "name": "new", "team_id": "team-a"}}
		store.late(t, func() { carries(base, "team:team-a") }, func() {
			if status, out := e.flow("agents", agent); status != http.StatusForbidden {
				t.Errorf("provisioned into a privileged team: %d %v", status, out)
			}
		})
		if _, err := store.GetAgent(ctx, "new"); err == nil {
			t.Error("the refused agent exists")
		}

		_, err := base.DeleteBundleAssignment(ctx, "late-team:team-a", domain.BundleGuard{AllowPrivileged: true})
		must(t, err)
		store.late(t, func() {
			e.policy.p = parsePolicy(t, `,{"team": "*", "principals": ["old"], "capabilities": ["policy:admin"]}`)
		}, func() {
			if status, out := e.flow("agents/old/conditional-delete", e.cleanAgent("k-clean", "old", "k-old")); status != http.StatusForbidden {
				t.Errorf("cleaned up an admin: %d %v", status, out)
			}
		})
		if _, err := base.GetAgent(ctx, "old"); err != nil {
			t.Errorf("the admin's agent: %v", err)
		}
		if status, out := e.flow("agents", agent); status != http.StatusCreated {
			t.Errorf("provisioned into an ordinary team: %d %v", status, out)
		}
	})
}

// Nobody without policy:admin starts or ends the enrollment of an agent that
// gets protected rights meanwhile.
func TestEnrollment_GuardSeesLateChanges(t *testing.T) {
	ctx := context.Background()
	forEachTestStore(t, func(t *testing.T, base domain.Store) {
		store := &lateChangeStore{Store: base}
		e := newEnrollEnv(t, store, false)
		e.ready()
		_, err := base.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: "admin", Grants: []domain.BundleGrant{{Permission: "hive:policy:admin"}}}, domain.BundleGuard{})
		must(t, err)
		refusedLate := func(path string, body obj) {
			t.Helper()
			var before string
			store.late(t, func() {
				_, err := base.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "late", Bundle: "admin", Target: "agt-1"}, domain.BundleGuard{})
				must(t, err)
				before = guardedRecords(t, base)
			}, func() { e.refused(http.StatusForbidden, "DELEGATION_DENIED", path, body) })
			if after := guardedRecords(t, base); after != before {
				t.Errorf("%s: the refused write changed\n%s\nto\n%s", path, before, after)
			}
			_, err := base.DeleteBundleAssignment(ctx, "late", domain.BundleGuard{AllowPrivileged: true})
			must(t, err)
		}

		refusedLate("agents/agt-1/enrollment", e.enrollBody("k-enroll"))
		if token := e.node.token(); token != "" {
			t.Error("the node was asked to enroll")
		}
		// The refused call was not recorded either: its key still works.
		if got := e.enroll("k-enroll"); got["status"] != "AGENT_ENROLLMENT_STATUS_PENDING" {
			t.Errorf("enrollment = %v", got)
		}

		revoke, body := "enrollments/"+e.ids["enr-1"]+"/revoke", obj{"idempotency_key": "k-revoke", "enrollment_id": "enr-1"}
		refusedLate(revoke, body)
		e.wantState("PENDING", false)
		if got := e.ok(revoke, body)["enrollment"].(map[string]any); got["status"] != "AGENT_ENROLLMENT_STATUS_REVOKED" {
			t.Errorf("revoked = %v", got)
		}
	})
}
