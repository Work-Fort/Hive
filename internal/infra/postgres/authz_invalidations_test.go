// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/authz_invalidations_test.go.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func readInvalidations(t *testing.T, s *Store, after uint64) *domain.AuthzInvalidationPage {
	t.Helper()
	p, err := s.ReadAuthzInvalidations(context.Background(), after, 100_000)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Every write that can change the answer of a check says so, with the IDs of
// what changed only, and wakes the watchers.
func TestAuthzInvalidations_EveryWrite(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	ok(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_2", Name: "two"}))
	ok(t, s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}))
	dev := domain.DeviceRef{Owner: "sub-kim", Kind: "android", Serial: "S1"}
	device := domain.AuthzInvalidation{Kind: domain.InvalidateDeviceGrant, Device: dev}
	pol := domain.AuthzInvalidation{Kind: domain.InvalidatePolicy}
	access := func(id string) domain.AuthzInvalidation {
		return domain.AuthzInvalidation{Kind: domain.InvalidateAgentAccess, AgentID: id}
	}
	member := func(team, agent string) domain.AuthzInvalidation {
		return domain.AuthzInvalidation{Kind: domain.InvalidateTeamMembership, TeamID: team, AgentID: agent}
	}
	agent := func(change func(a *domain.Agent)) error {
		a, err := s.GetAgent(ctx, "a1")
		ok(t, err)
		change(a)
		return s.UpdateAgent(ctx, a)
	}
	rev := func(_ int64, err error) error { return err }
	free := domain.BundleGuard{AllowPrivileged: true}
	bundle := func() *domain.PolicyBundle {
		return &domain.PolicyBundle{Name: "b", Grants: []domain.BundleGrant{{Permission: "hive:task:read"}}}
	}
	person := func(groups ...string) error {
		return s.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-kim", Username: "kim", Groups: groups})
	}
	var bundlesRev int64

	for _, c := range []struct {
		name  string
		write func() error
		want  []domain.AuthzInvalidation
	}{
		{"put device grants", func() error { return s.ReplaceDeviceGrants(ctx, dev, []domain.DeviceGrant{{AgentID: "a1"}}) }, []domain.AuthzInvalidation{device}},
		{"delete device grants", func() error { return s.DeleteDeviceGrants(ctx, dev) }, []domain.AuthzInvalidation{device}},
		{"disable agent", func() error {
			return s.SetAgentAccess(ctx, "a1", domain.AgentAccess{State: domain.AgentAccessDisabled})
		}, []domain.AuthzInvalidation{access("a1")}},
		{"enable agent", func() error { return s.SetAgentAccess(ctx, "a1", domain.AgentAccess{State: domain.AgentAccessActive}) }, []domain.AuthzInvalidation{access("a1")}},
		{"create agent", func() error { return s.CreateAgent(ctx, &domain.Agent{ID: "a3", Name: "a3", TeamID: "tm_1"}) }, []domain.AuthzInvalidation{member("tm_1", "a3")}},
		{"delete agent", func() error { return s.DeleteAgent(ctx, "a3", domain.Actor{}) }, []domain.AuthzInvalidation{access("a3")}},
		{"add agent member", func() error {
			return s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm_2", Kind: domain.MemberKindAgent, Principal: "a1"})
		}, []domain.AuthzInvalidation{member("tm_2", "a1")}},
		{"remove agent member", func() error { return s.RemoveTeamMember(ctx, "tm_2", domain.MemberKindAgent, "a1") }, []domain.AuthzInvalidation{member("tm_2", "a1")}},
		{"add person", func() error {
			return s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm_2", Kind: domain.MemberKindUser, Principal: "sub-kim"})
		}, []domain.AuthzInvalidation{member("tm_2", "")}},
		{"remove person", func() error { return s.RemoveTeamMember(ctx, "tm_2", domain.MemberKindUser, "sub-kim") }, []domain.AuthzInvalidation{member("tm_2", "")}},
		{"update agent model", func() error { return agent(func(a *domain.Agent) { a.Model = "m" }) }, nil},
		{"rename agent", func() error { return agent(func(a *domain.Agent) { a.Name = "renamed" }) }, []domain.AuthzInvalidation{pol}},
		{"move agent", func() error { return agent(func(a *domain.Agent) { a.TeamID = "tm_2" }) }, []domain.AuthzInvalidation{member("tm_1", "a1"), member("tm_2", "a1")}},
		{"move agent back", func() error { return agent(func(a *domain.Agent) { a.TeamID = "tm_1" }) }, []domain.AuthzInvalidation{member("tm_2", "a1"), member("tm_1", "a1")}},
		{"rename team", func() error { return s.UpdateTeam(ctx, "tm_2", domain.TeamUpdate{Name: new("zwei")}) }, []domain.AuthzInvalidation{pol}},
		{"redisplay team", func() error { return s.UpdateTeam(ctx, "tm_2", domain.TeamUpdate{DisplayName: new("Zwei")}) }, nil},
		{"delete team", func() error { return s.DeleteTeam(ctx, "tm_2", domain.Actor{}) }, []domain.AuthzInvalidation{member("tm_2", "")}},
		{"give role", func() error { return s.SetAgentRoles(ctx, "a1", []domain.AgentRole{{RoleID: "r1"}}) }, []domain.AuthzInvalidation{pol}},
		{"keep role", func() error { return s.SetAgentRoles(ctx, "a1", []domain.AgentRole{{RoleID: "r1", Priority: 2}}) }, nil},
		{"rename role", func() error { return s.UpdateRole(ctx, "r1", "developer", "") }, []domain.AuthzInvalidation{pol}},
		{"take role", func() error { return s.SetAgentRoles(ctx, "a1", nil) }, []domain.AuthzInvalidation{pol}},
		{"delete role", func() error { return s.DeleteRole(ctx, "r1", domain.Actor{}) }, []domain.AuthzInvalidation{pol}},
		{"first sign-in", func() error { return person("g1") }, nil},
		{"same groups", func() error { return person("g1") }, nil},
		{"other groups", func() error { return person("g2") }, []domain.AuthzInvalidation{pol}},
		{"create rule", func() error { return s.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "p1", Team: "*"}) }, []domain.AuthzInvalidation{pol}},
		{"update rule", func() error { return s.UpdatePolicyRule(ctx, &domain.PolicyRule{ID: "p1", Team: "self"}) }, []domain.AuthzInvalidation{pol}},
		{"delete rule", func() error { return s.DeletePolicyRule(ctx, "p1") }, []domain.AuthzInvalidation{pol}},
		{"create group", func() error { return s.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: "g"}) }, []domain.AuthzInvalidation{pol}},
		{"add to group", func() error { return s.AddPolicyGroupMember(ctx, "g", "a1") }, []domain.AuthzInvalidation{pol}},
		{"remove from group", func() error { return s.RemovePolicyGroupMember(ctx, "g", "a1") }, []domain.AuthzInvalidation{pol}},
		{"delete group", func() error { return s.DeletePolicyGroup(ctx, "g") }, []domain.AuthzInvalidation{pol}},
		{"import policy", func() error { return rev(s.ReplacePolicy(ctx, &domain.PolicySnapshot{})) }, []domain.AuthzInvalidation{pol}},
		{"policy file", func() error { return s.RecordPolicyChange(ctx) }, []domain.AuthzInvalidation{pol}},
		{"principal grants", func() error {
			return s.ChangePrincipalGrants(ctx, "svc", func(*domain.PolicySnapshot, []*domain.APIKey) (*domain.GrantChange, error) {
				return &domain.GrantChange{CreateRule: &domain.PolicyRule{ID: "p2", Team: "*"}}, nil
			})
		}, []domain.AuthzInvalidation{pol}},
		{"create bundle", func() (err error) {
			bundlesRev, err = s.CreatePolicyBundle(ctx, bundle(), free)
			return err
		}, []domain.AuthzInvalidation{pol}},
		{"update bundle", func() error { return rev(s.UpdatePolicyBundle(ctx, bundle(), free)) }, []domain.AuthzInvalidation{pol}},
		{"assign bundle", func() error {
			return rev(s.CreateBundleAssignment(ctx, &domain.BundleAssignment{ID: "as", Bundle: "b", Target: "a1"}, free))
		}, []domain.AuthzInvalidation{pol}},
		{"update assignment", func() error {
			return rev(s.UpdateBundleAssignment(ctx, &domain.BundleAssignment{ID: "as", Bundle: "b", Target: "a2"}, free))
		}, []domain.AuthzInvalidation{pol}},
		{"delete assignment", func() error { return rev(s.DeleteBundleAssignment(ctx, "as", free)) }, []domain.AuthzInvalidation{pol}},
		{"roll bundles back", func() error {
			_, err := s.RollbackBundles(ctx, bundlesRev, 0, "", func(*domain.BundlesSnapshot) error { return nil }, free)
			return err
		}, []domain.AuthzInvalidation{pol}},
		{"delete bundle", func() error { return rev(s.DeletePolicyBundle(ctx, "b", free)) }, []domain.AuthzInvalidation{pol}},
		{"guarded write", func() error {
			return s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				return errors.Join(tx.SetAgentAccess(ctx, "a2", domain.AgentAccess{State: domain.AgentAccessDisabled}),
					tx.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "p3", Team: "*"}))
			})
		}, []domain.AuthzInvalidation{access("a2"), pol}},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := readInvalidations(t, s, 0)
			wake, cancel := s.invalidated.Watch(0)
			defer cancel()
			ok(t, c.write())
			after := readInvalidations(t, s, before.LastSeq)
			if after.Epoch != before.Epoch || after.LastSeq != before.LastSeq+uint64(len(c.want)) {
				t.Errorf("seq %d after %d", after.LastSeq, before.LastSeq)
			}
			var got []domain.AuthzInvalidation
			for i, e := range after.Events {
				if e.Seq != before.LastSeq+uint64(i)+1 || e.OccurredAt.IsZero() {
					t.Errorf("event %d = %+v", i, e)
				}
				got = append(got, domain.AuthzInvalidation{Kind: e.Kind, Device: e.Device, AgentID: e.AgentID, TeamID: e.TeamID})
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
			select {
			case <-wake:
				if len(c.want) == 0 {
					t.Error("woken for nothing")
				}
			default:
				if len(c.want) > 0 {
					t.Error("not woken")
				}
			}
		})
	}

	// What is not committed is not announced.
	before := readInvalidations(t, s, 0).LastSeq
	if err := s.DeleteDeviceGrants(ctx, dev); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("delete no grants: %v", err)
	}
	refused := errors.New("refused")
	if err := s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		return errors.Join(tx.DeletePolicyRule(ctx, "p3"), refused)
	}); !errors.Is(err, refused) {
		t.Errorf("refused guarded write: %v", err)
	}
	if got := readInvalidations(t, s, 0).LastSeq; got != before {
		t.Errorf("failed writes moved the log from %d to %d", before, got)
	}
}

func TestAuthzInvalidations_KeepsTheLatest(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	if p := readInvalidations(t, s, 0); len(p.Epoch) != 32 || p.DroppedThrough != 0 {
		t.Fatalf("new log = %+v", p)
	}
	_, err := s.pool.Exec("DELETE FROM authz_invalidations")
	ok(t, err)
	_, err = s.pool.Exec(fmt.Sprintf("UPDATE authz_invalidation_state SET last_seq = %d", domain.MaxAuthzInvalidations-1))
	ok(t, err)
	for range 3 {
		ok(t, s.RecordPolicyChange(ctx))
	}
	p, err := s.ReadAuthzInvalidations(ctx, 2, 1)
	ok(t, err)
	if p.LastSeq != domain.MaxAuthzInvalidations+2 || p.DroppedThrough != 2 || len(p.Events) != 1 || p.Events[0].Seq != domain.MaxAuthzInvalidations {
		t.Errorf("page = %+v", p)
	}
	// Beyond the end, also of what the column can hold.
	if p := readInvalidations(t, s, ^uint64(0)); len(p.Events) != 0 {
		t.Errorf("events after the end: %v", p.Events)
	}
}

// Writers that take the locks of agents, agent_authz, teams and the policy in
// their usual orders neither deadlock on the log nor leave holes in it, and a
// reader that follows it misses nothing.
func TestAuthzInvalidations_ConcurrentWriters(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	ok(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_2", Name: "two"}))
	start := readInvalidations(t, s, 0).LastSeq
	const rounds = 25
	dev := domain.DeviceRef{Owner: "sub-kim", Kind: "usb", Serial: "S"}
	writers := []func(i int) (events int, err error){
		func(i int) (int, error) {
			state := []domain.AgentAccessState{domain.AgentAccessDisabled, domain.AgentAccessActive}[i%2]
			return 1, s.SetAgentAccess(ctx, "a1", domain.AgentAccess{State: state})
		},
		func(i int) (int, error) {
			return 2, s.UpdateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: []string{"tm_2", "tm_1"}[i%2]})
		},
		func(i int) (int, error) {
			id := fmt.Sprint("tmp-", i)
			if err := s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm_1", LeadID: "a1"}); err != nil {
				return 0, err
			}
			return 2, s.DeleteAgent(ctx, id, domain.Actor{})
		},
		func(i int) (int, error) {
			return 1, s.CreatePolicyRule(ctx, &domain.PolicyRule{ID: fmt.Sprint("p-", i), Team: "*"})
		},
		func(i int) (int, error) {
			_, err := s.CreatePolicyBundle(ctx, &domain.PolicyBundle{Name: fmt.Sprint("b-", i)}, domain.BundleGuard{})
			return 1, err
		},
		func(int) (int, error) {
			return 1, s.ReplaceDeviceGrants(ctx, dev, []domain.DeviceGrant{{AgentID: "a1"}})
		},
		func(int) (int, error) {
			return 1, s.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "tm_2", Kind: domain.MemberKindAgent, Principal: "a2"})
		},
		func(i int) (int, error) {
			if i%5 != 0 {
				return 0, nil
			}
			return 2, s.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
				return errors.Join(tx.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: fmt.Sprint("g-", i)}),
					tx.SetAgentAccess(ctx, "a2", domain.AgentAccess{State: domain.AgentAccessActive}))
			})
		},
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	want := start
	for _, w := range writers {
		wg.Go(func() {
			for i := range rounds {
				n, err := w(i)
				if err != nil {
					t.Errorf("write %d: %v", i, err)
				}
				mu.Lock()
				want += uint64(n)
				mu.Unlock()
			}
		})
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	wake, cancel := s.WatchAuthzInvalidations()
	defer cancel()
	cursor := start
	follow := func() {
		p, err := s.ReadAuthzInvalidations(ctx, cursor, 100_000)
		if err != nil {
			t.Error(err)
			return
		}
		for _, e := range p.Events {
			if e.Seq != cursor+1 {
				t.Errorf("seq %d after %d", e.Seq, cursor)
			}
			cursor = e.Seq
		}
	}
	for running := true; running; {
		select {
		case <-wake:
		case <-done:
			running = false
		}
		follow()
	}
	if cursor != want {
		t.Errorf("read through %d, want %d", cursor, want)
	}
}
