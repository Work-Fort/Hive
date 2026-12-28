// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestCountAgents(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	check := func(want int) {
		t.Helper()
		var store domain.UsageStore = s
		if got, err := store.CountAgents(ctx); err != nil || got != want {
			t.Errorf("CountAgents = %d, %v, want %d", got, err, want)
		}
	}
	check(0)

	off := &domain.Agent{ID: "off", Name: "off", TeamID: "t1"}
	offTeamless := &domain.Agent{ID: "off-teamless", Name: "off-teamless"}
	// The schema wants a team for every agent; a row with an empty ID allows
	// agents whose TeamID is empty, which is how Hive reads "no team".
	mustDo(t, s.CreateTeam(ctx, &domain.Team{Name: "no-team"}),
		s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "on", Name: "on", TeamID: "t1"}))
	check(1)
	mustDo(t, s.CreateAgent(ctx, &domain.Agent{ID: "teamless", Name: "teamless"}))
	check(2)
	for _, a := range []*domain.Agent{off, offTeamless} {
		mustDo(t, s.CreateAgent(ctx, a))
		sw := a.Switch
		sw.Enabled = false
		mustDo(t, s.UpdateAgentSwitch(ctx, a.ID, &sw))
		if got, err := s.GetAgent(ctx, a.ID); err != nil || got.Switch.Enabled {
			t.Fatalf("%s is not disabled: %+v, %v", a.ID, got, err)
		}
	}
	check(4)

	mustDo(t, s.DeleteAgent(ctx, "off", domain.ActorNamed("test")))
	check(3)
}
