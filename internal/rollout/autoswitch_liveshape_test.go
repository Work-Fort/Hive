// SPDX-License-Identifier: Apache-2.0
package rollout_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/Work-Fort/Hive/internal/rollout"
)

// slowStore is a store where every read the auto switch list makes takes
// latency, as a database across the network does.
type slowStore struct {
	domain.Store
	latency time.Duration
}

func (s *slowStore) wait() { time.Sleep(s.latency) }

func (s *slowStore) ListAgents(ctx context.Context, teamID string) ([]*domain.Agent, error) {
	s.wait()
	return s.Store.ListAgents(ctx, teamID)
}

func (s *slowStore) GetAgentProfile(ctx context.Context, id string) (*domain.AgentProfile, error) {
	s.wait()
	return s.Store.GetAgentProfile(ctx, id)
}

func (s *slowStore) GetTeamProfile(ctx context.Context, id string) (*domain.TeamProfile, error) {
	s.wait()
	return s.Store.GetTeamProfile(ctx, id)
}

func (s *slowStore) GetProviderAccount(ctx context.Context, name string) (*domain.ProviderAccount, error) {
	s.wait()
	return s.Store.GetProviderAccount(ctx, name)
}

func (s *slowStore) ListDiscoveredModels(ctx context.Context, account string) ([]*domain.DiscoveredModel, error) {
	s.wait()
	return s.Store.ListDiscoveredModels(ctx, account)
}

func (s *slowStore) ListModelPresets(ctx context.Context) ([]*domain.ModelPreset, error) {
	s.wait()
	return s.Store.ListModelPresets(ctx)
}

func (s *slowStore) GetActiveAccountRollout(ctx context.Context) (*domain.AccountRollout, error) {
	s.wait()
	return s.Store.GetActiveAccountRollout(ctx)
}

// The live shape of #infrastructure#5484: 62 agents, 15 of them with auto
// switch on and three accounts each, the current one mounted and the two
// others to be attached (one share check each). Nexus API calls take 150 ms
// (round trips over the VPN), store reads 1 ms. Flow's auto switch wants the
// list in under 1 s.
//
// The drain status is an exec in the VM (adjutant drain --status), much slower
// than an API call: 1.1 s here. With that, the credential checks of v0.95.1
// (VM, then drain status, then share check, one after another) took 1.4 s,
// as on the live cluster (wi_48fd0f64: targets 1.28-1.49 s warm, with
// profiles about 70 ms).
func TestAutoSwitchAgentsLiveShape(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	e := newEnv(t)
	for _, acct := range []*domain.ProviderAccount{
		{Name: "c1", Kind: domain.AccountKindClaudeACP, CredentialRef: "one"},
		{Name: "c2", Kind: domain.AccountKindClaudeACP, CredentialRef: "two"},
	} {
		if err := e.store.CreateProviderAccount(e.ctx, acct); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.AddDiscoveredModels(e.ctx, acct.Name, []domain.DiscoveredModel{{ModelID: "opus"}}, 100); err != nil {
			t.Fatal(err)
		}
	}
	nx := &slowNexus{latency: 150 * time.Millisecond, execLatency: 1100 * time.Millisecond,
		shares: []string{"models", "auth/work"}, mounted: map[string][]string{}}
	const total, on = 62, 15
	for i := range total {
		id := fmt.Sprintf("g%02d", i)
		a := &domain.Agent{ID: id, Name: id, TeamID: "tm_a", NexusVMID: "vm-" + id}
		if err := e.store.CreateAgent(e.ctx, a); err != nil {
			t.Fatal(err)
		}
		nx.mounted[id] = []string{"work"}
		if i < on {
			e.autoSwitch(id, true, "claude-work", "c1", "c2")
		} else if _, err := e.profiles.SaveAgentProfile(e.ctx, a, domain.ProfileSpec{Account: "claude-work", Model: "opus"}, false); err != nil {
			t.Fatal(err)
		}
	}
	store := &slowStore{Store: e.store, latency: time.Millisecond}
	creds := replace.New(replace.Config{Store: store, VMs: nx, Timing: replace.DefaultTiming(), AuthShare: "auth"})
	svc := rollout.New(rollout.Config{Store: store, Profiles: daemon.NewProfileService(store), Replace: e.repl, Credentials: creds})

	start := time.Now()
	list, err := svc.AutoSwitchAgents(e.ctx)
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d agents, %d with auto switch x 3 accounts, 150ms Nexus, 1.1s exec, 1ms store: %s, %d Nexus calls, %d execs", total, on, took, nx.calls.Load(), nx.execs.Load())
	if len(list) != on {
		t.Fatalf("len = %d", len(list))
	}
	for _, a := range list {
		if len(a.Targets) != 3 {
			t.Fatalf("%s: %+v", a.Agent.ID, a.Targets)
		}
		for _, tg := range a.Targets {
			if !tg.Usable {
				t.Errorf("%s %s: %+v", a.Agent.ID, tg.Account, tg)
			}
		}
	}
	// All agents' VMs are read at once, and each agent's share checks run at
	// once: 15 agents x 2 share checks in flight in the last wave. The shares
	// can be attached, so no drain status is needed.
	if got := nx.maxInFlight.Load(); got < 2*on {
		t.Errorf("at most %d Nexus calls at once, want %d", got, 2*on)
	}
	if got := nx.execs.Load(); got != 0 {
		t.Errorf("%d drain status execs, want none", got)
	}
	if took >= time.Second && !raceOn {
		t.Errorf("took %s, want < 1s", took)
	}
}

// CheckPatchShares allows every change, after a round trip.
func (n *slowNexus) CheckPatchShares(ctx context.Context, _, _ string) error {
	return n.wait(ctx)
}
