// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestExplicitOnlyCapabilities(t *testing.T) {
	for c := range ExplicitOnlyCapabilities {
		if _, ok := KnownCapabilities[c]; !ok || !IsPrivilegedCapability(c) {
			t.Errorf("%s must be known and privileged", c)
		}
	}
	const c = "provisioning:delegate"
	p, err := Parse([]byte(`{
		"groups": {"delegators": ["agent:grouped"]},
		"hive": [
			{"team": "*", "principals": ["star"], "capabilities": ["*"]},
			{"team": "core", "principals": ["*", "svc-*"], "capabilities": ["provisioning:delegate"]},
			{"team": "core", "principals": ["agent:flow", "group:delegators"], "capabilities": ["hive:provisioning:delegate"]}
		]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, method, team string
		want               bool
	}{
		{"flow", "mtls", "core", true}, {"grouped", "api_key", "core", true},
		{"flow", "mtls", "other", false}, {"flow", "oidc", "core", false}, {"flow", "mtls", "", false},
		{"star", "mtls", "core", false}, {"svc-x", "mtls", "core", false},
	} {
		if got := p.CanWithAuthMethod(tc.name, tc.name, nil, tc.method, c, tc.team, ""); got != tc.want {
			t.Errorf("%s (%s) on %q = %v, want %v", tc.name, tc.method, tc.team, got, tc.want)
		}
	}
	// The rules themselves are unchanged for other capabilities.
	if !p.Can("star", "star", nil, "agent:read", "core", "") {
		t.Error("the wildcard rule lost its other capabilities")
	}
	if _, err := CanonicalBundlePermission("hive:" + c); err == nil {
		t.Error("a bundle may name it")
	}
	snap := NewBundleSnapshot(1, []domain.PolicyBundle{{Name: "b", Grants: []domain.BundleGrant{{Permission: "hive:" + c}, {Permission: "*:" + c}}}},
		[]domain.BundleAssignment{{ID: "1", Bundle: "b", Target: "flow"}})
	if MatchBundles(snap, BundleCaller{Names: []string{"flow"}}, c, &TeamRef{ID: "t", Slug: "core"}) != nil {
		t.Error("a bundle gives it")
	}
}
