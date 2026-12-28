// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"reflect"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Restoring an own profile brings back what the VM runs on, keeps the current
// auto switch setting, and moves the revision at most once.
func TestRestoreAgentProfile_KeepsAutoSwitch(t *testing.T) {
	as := &domain.AutoSwitch{Enabled: true, Accounts: []domain.AutoSwitchAccount{{Account: "agy"}}}
	old := &domain.AutoSwitch{Accounts: []domain.AutoSwitchAccount{{Account: "claude"}}}
	spec := func(account, model string, a *domain.AutoSwitch) *domain.ProfileSpec {
		return &domain.ProfileSpec{Account: account, Model: model, Routing: domain.RoutingPolicy{AutoSwitch: a}}
	}
	for name, tc := range map[string]struct {
		verified, current, want *domain.ProfileSpec
		account, model          string // effective after the restore
		bumps                   int64
	}{
		"inherited, auto switch only":         {nil, spec("", "", as), spec("", "", as), "agy", "team-model", 0},
		"inherited, broken model":             {nil, spec("claude", "broken", as), spec("", "", as), "agy", "team-model", 1},
		"inherited, no auto switch":           {nil, spec("claude", "broken", nil), nil, "agy", "team-model", 1},
		"own profile, auto switch added":      {spec("claude", "good", nil), spec("claude", "broken", as), spec("claude", "good", as), "claude", "good", 1},
		"own profile, older setting":          {spec("claude", "good", old), spec("claude", "broken", as), spec("claude", "good", as), "claude", "good", 1},
		"own profile removed, setting is old": {spec("claude", "good", old), nil, spec("claude", "good", old), "claude", "good", 1},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := newPreflightEnv(t)
			ctx := context.Background()
			svc := NewProfileService(e.store)
			if _, err := svc.SaveTeamProfile(ctx, e.teamA.ID, *spec("agy", "team-model", nil), false); err != nil {
				t.Fatal(err)
			}
			if tc.current != nil {
				if _, err := svc.SaveAgentProfile(ctx, e.agentA, *tc.current, false); err != nil {
					t.Fatal(err)
				}
			}
			before, err := svc.Resolve(ctx, e.agentA)
			if err != nil {
				t.Fatal(err)
			}
			for n := 1; n <= 2; n++ {
				if err := svc.RestoreAgentProfile(ctx, e.agentA, tc.verified); err != nil {
					t.Fatal(err)
				}
				own, err := svc.ownProfile(ctx, e.agentA.ID)
				if err != nil {
					t.Fatal(err)
				}
				if (own == nil) != (tc.want == nil) || domain.OwnProfileHash(own) != domain.OwnProfileHash(tc.want) ||
					(own != nil && !reflect.DeepEqual(own.Routing.AutoSwitch, tc.want.Routing.AutoSwitch)) {
					t.Errorf("restore %d: own = %+v, want %+v", n, own, tc.want)
				}
				r, err := svc.Resolve(ctx, e.agentA)
				if err != nil || r == nil {
					t.Fatalf("restore %d: resolve = %+v, %v", n, r, err)
				}
				if r.Account != tc.account || r.Model != tc.model || r.ProfileRevision != before.ProfileRevision+tc.bumps {
					t.Errorf("restore %d: %s/%s revision %d, want %s/%s revision %d", n, r.Account, r.Model, r.ProfileRevision,
						tc.account, tc.model, before.ProfileRevision+tc.bumps)
				}
			}
			if tc.verified != nil && tc.verified.Routing.AutoSwitch == as {
				t.Error("the verified profile was changed in place")
			}
		})
	}
}
