// SPDX-License-Identifier: Apache-2.0
package rollout_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/Work-Fort/Hive/internal/rollout"
)

// slowNexus is a Nexus where every call takes latency. Each VM vm-<agent>
// runs the agent and has the refs of mounted (by agent ID) or one and two.
type slowNexus struct {
	replace.VMs // unused calls panic
	latency     time.Duration
	// execLatency is the latency of DrainStatus, an exec in the VM; latency
	// when zero.
	execLatency time.Duration
	// shares are the shares GetVM reports, nil for none reported.
	shares      []string
	calls       atomic.Int64
	execs       atomic.Int64
	mu          sync.Mutex
	mounted     map[string][]string
	broken      map[string]bool // GetVM fails
	inFlight    atomic.Int64
	maxInFlight atomic.Int64 // most calls at once
}

func (n *slowNexus) wait(ctx context.Context) error {
	return n.waitFor(ctx, n.latency)
}

func (n *slowNexus) waitFor(ctx context.Context, latency time.Duration) error {
	n.calls.Add(1)
	cur := n.inFlight.Add(1)
	defer n.inFlight.Add(-1)
	for m := n.maxInFlight.Load(); cur > m && !n.maxInFlight.CompareAndSwap(m, cur); m = n.maxInFlight.Load() {
	}
	select {
	case <-time.After(latency):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (n *slowNexus) GetVM(ctx context.Context, id string) (*nexus.VM, error) {
	if err := n.wait(ctx); err != nil {
		return nil, err
	}
	agent := strings.TrimPrefix(id, "vm-")
	if n.broken[agent] {
		return nil, errors.New("nexus: 502")
	}
	return &nexus.VM{ID: id, State: nexus.StateRunning, Env: map[string]string{replace.AgentNameEnv: agent}, Shares: n.shares}, nil
}

func (n *slowNexus) DrainStatus(ctx context.Context, id string) (*nexus.DrainStatus, error) {
	n.execs.Add(1)
	latency := n.execLatency
	if latency == 0 {
		latency = n.latency
	}
	if err := n.waitFor(ctx, latency); err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	refs, ok := n.mounted[strings.TrimPrefix(id, "vm-")]
	if !ok {
		refs = []string{"one", "two"}
	}
	return &nexus.DrainStatus{State: "running", AuthRefs: refs, SecretRefs: []string{}}, nil
}

// autoSwitchFleet adds n agents on claude-work, each with VM vm-<id> and the
// auto switch list c1, c2 (both need a credential check).
func autoSwitchFleet(e *env, n int, nx *slowNexus) []string {
	e.t.Helper()
	for _, acct := range []*domain.ProviderAccount{
		{Name: "c1", Kind: domain.AccountKindClaudeACP, CredentialRef: "one"},
		{Name: "c2", Kind: domain.AccountKindClaudeACP, CredentialRef: "two"},
	} {
		if err := e.store.CreateProviderAccount(e.ctx, acct); err != nil {
			e.t.Fatal(err)
		}
		if _, err := e.store.AddDiscoveredModels(e.ctx, acct.Name, []domain.DiscoveredModel{{ModelID: "opus"}}, 100); err != nil {
			e.t.Fatal(err)
		}
	}
	var ids []string
	for i := range n {
		id := fmt.Sprintf("f%02d", i)
		if err := e.store.CreateAgent(e.ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm_a", NexusVMID: "vm-" + id}); err != nil {
			e.t.Fatal(err)
		}
		e.autoSwitch(id, true, "c1", "c2")
		ids = append(ids, id)
	}
	svc := replace.New(replace.Config{Store: e.store, VMs: nx, Timing: replace.DefaultTiming()})
	e.svc = rollout.New(rollout.Config{Store: e.store, Profiles: e.profiles, Replace: e.repl, Credentials: svc})
	return ids
}

// Flow's auto switch gives up on the list after a few seconds: 15 agents with
// 2 accounts each must answer in under 2 s with 100 ms per Nexus call.
func TestAutoSwitchAgentsLatency(t *testing.T) {
	e := newEnv(t)
	nx := &slowNexus{latency: 100 * time.Millisecond}
	autoSwitchFleet(e, 15, nx)
	start := time.Now()
	list, err := e.svc.AutoSwitchAgents(e.ctx)
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("15 agents x 2 accounts, 100ms Nexus latency: %s, %d Nexus calls", took, nx.calls.Load())
	if len(list) != 15 {
		t.Fatalf("len = %d", len(list))
	}
	for _, a := range list {
		if len(a.Targets) != 2 || !a.Targets[0].Usable || !a.Targets[1].Usable {
			t.Errorf("%s: %+v", a.Agent.ID, a.Targets)
		}
	}
	if took >= 2*time.Second {
		t.Errorf("took %s, want < 2s", took)
	}
	// One VM read (GetVM + DrainStatus) per agent, not per account.
	if got := nx.calls.Load(); got != 30 {
		t.Errorf("Nexus calls = %d, want 30", got)
	}
}

// A failure on one agent stays that agent's reason, the order follows the
// agents and their lists, and an unreadable VM passes as before.
func TestAutoSwitchAgentsPerAgentResults(t *testing.T) {
	e := newEnv(t)
	nx := &slowNexus{
		latency: time.Millisecond,
		mounted: map[string][]string{"f03": {"one"}},
		broken:  map[string]bool{"f05": true},
	}
	ids := autoSwitchFleet(e, 12, nx)
	list, err := e.svc.AutoSwitchAgents(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(ids) {
		t.Fatalf("len = %d", len(list))
	}
	for i, a := range list {
		if a.Agent.ID != ids[i] {
			t.Fatalf("order: %d = %s, want %s", i, a.Agent.ID, ids[i])
		}
		if len(a.Targets) != 2 || a.Targets[0].Account != "c1" || a.Targets[1].Account != "c2" {
			t.Fatalf("%s targets = %+v", a.Agent.ID, a.Targets)
		}
		c1, c2 := a.Targets[0], a.Targets[1]
		if !c1.Usable || c1.Reason != "" {
			t.Errorf("%s c1 = %+v", a.Agent.ID, c1)
		}
		if a.Agent.ID == "f03" {
			if c2.Usable || !strings.Contains(c2.Reason, `credential_ref "two" is not mounted`) {
				t.Errorf("f03 c2 = %+v", c2)
			}
		} else if !c2.Usable || c2.Reason != "" {
			t.Errorf("%s c2 = %+v", a.Agent.ID, c2)
		}
	}
}

// The live shape of #infrastructure#5922 (v0.96.1): no auth share, so every
// agent's drain status (an exec, 1.5 s here) decides; GetVM takes 150 ms.
// The first list waits for the exec; the next ones use the cached mounted refs
// and take about one VM read (wi_7fa21231: warm < 0.4 s).
func TestAutoSwitchAgentsWarmCache(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	e := newEnv(t)
	nx := &slowNexus{latency: 150 * time.Millisecond, execLatency: 1500 * time.Millisecond}
	autoSwitchFleet(e, 30, nx)
	list := func() time.Duration {
		start := time.Now()
		got, err := e.svc.AutoSwitchAgents(e.ctx)
		took := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range got {
			if len(a.Targets) != 2 || !a.Targets[0].Usable || !a.Targets[1].Usable {
				t.Fatalf("%s: %+v", a.Agent.ID, a.Targets)
			}
		}
		return took
	}
	cold := list()
	coldExecs := nx.execs.Load()
	warm := list()
	t.Logf("30 agents, 150ms Nexus, 1.5s exec: cold %s, warm %s, execs %d then %d", cold, warm, coldExecs, nx.execs.Load()-coldExecs)
	if cold < 1500*time.Millisecond {
		t.Errorf("cold %s, want the exec", cold)
	}
	if got := nx.execs.Load(); got != coldExecs {
		t.Errorf("warm list ran %d execs, want none", got-coldExecs)
	}
	if warm >= 400*time.Millisecond && !raceOn {
		t.Errorf("warm %s, want < 0.4s", warm)
	}
}
