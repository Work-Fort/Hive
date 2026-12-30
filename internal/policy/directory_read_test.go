// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestDirectoryRead_Rules(t *testing.T) {
	const c = "directory:read"
	if !IsKnownCapability(c) || !IsPrivilegedCapability(c) || !IsGlobalOnlyCapability(c) || IsExplicitOnlyCapability(c) {
		t.Errorf("known %v, privileged %v, global-only %v, explicit-only %v",
			IsKnownCapability(c), IsPrivilegedCapability(c), IsGlobalOnlyCapability(c), IsExplicitOnlyCapability(c))
	}
	pol, err := Parse([]byte(`{"hive": [
		{"team": "*", "principals": ["service"], "capabilities": ["directory:read"]},
		{"team": "*", "principals": ["alias"], "capabilities": ["hive:directory:read"]},
		{"team": "*", "principals": ["admin"], "capabilities": ["*"]},
		{"team": "*", "principals": ["reader"], "capabilities": ["agent:read", "team:read", "team:manage", "agent:manage", "policy:read"]},
		{"team": "alpha", "principals": ["scoped"], "capabilities": ["directory:read", "*"]},
		{"team": "self", "principals": ["scoped"], "capabilities": ["directory:read", "*"]}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	for who, want := range map[string]bool{"service": true, "alias": true, "admin": true, "reader": false, "scoped": false, "nobody": false} {
		if got := pol.Can(who, who, nil, c, "", "alpha"); got != want {
			t.Errorf("%s = %v, want %v", who, got, want)
		}
	}
	for _, other := range []string{"agent:read", "team:read", "policy:read"} {
		if pol.Can("service", "service", nil, other, "", "") {
			t.Errorf("directory:read gives %s", other)
		}
	}
}

func TestDirectoryRead_Bundles(t *testing.T) {
	for _, c := range []struct {
		name              string
		grant             domain.BundleGrant
		assignment        map[string]string
		wantRead, wantAdm bool
	}{
		{"named", grant("hive:directory:read", nil), nil, true, false},
		{"any service", grant("*:directory:read", nil), nil, true, false},
		{"unscoped star", grant("hive:directory:read", team("*")), team("*"), true, false},
		{"wildcard", grant("*:*:read", nil), nil, false, false},
		{"hive wildcard", grant("hive:*:read", nil), nil, false, false},
		{"team:read", grant("hive:team:read", nil), nil, false, false},
		{"grant on self", grant("hive:directory:read", team("self")), nil, false, false},
		{"grant on a team", grant("hive:directory:read", team("team:alpha")), nil, false, false},
		{"assigned on self", grant("hive:directory:read", nil), team("self"), false, false},
		{"assigned on a team", grant("hive:directory:read", nil), team("team:alpha"), false, false},
		{"policy admin", grant("hive:policy:manage", nil), nil, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			snap := NewBundleSnapshot(1, []domain.PolicyBundle{{Name: "b", Grants: []domain.BundleGrant{c.grant}}},
				[]domain.BundleAssignment{{ID: "a1", Bundle: "b", Target: "svc-one", Scope: c.assignment}})
			alpha := &TeamRef{ID: "tm_alpha", Slug: "alpha"}
			caller := BundleCaller{Names: []string{"svc-one"}, Team: alpha}
			for _, target := range []*TeamRef{nil, alpha} {
				if got := MatchBundles(snap, caller, "directory:read", target) != nil; got != c.wantRead {
					t.Errorf("on %v = %v, want %v", target, got, c.wantRead)
				}
			}
			// Reading the directory makes nobody an admin.
			g := NewGuard(&domain.PolicySnapshot{}, nil).WithBundles(snap, defaultRules(t), nil)
			if got := g.IsPrivilegedPrincipal("svc-one"); got != c.wantAdm {
				t.Errorf("admin = %v, want %v", got, c.wantAdm)
			}
			if got, why := g.RuleRequiresAdmin("*", []string{"svc-*"}, []string{"task:read"}); got != c.wantAdm {
				t.Errorf("a prefix rule needs policy:admin = %v (%s), want %v", got, why, c.wantAdm)
			}
		})
	}
	g := NewGuard(&domain.PolicySnapshot{}, nil)
	for _, on := range []string{"*", "self", "alpha"} {
		if got, _ := g.RuleRequiresAdmin(on, []string{"svc-one"}, []string{"directory:read"}); !got {
			t.Errorf("policy:manage may grant directory:read on %s", on)
		}
	}
}
