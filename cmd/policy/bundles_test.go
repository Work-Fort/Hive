// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"maps"
	"testing"
)

func TestParseGrant(t *testing.T) {
	for _, tc := range []struct {
		in, perm string
		scope    map[string]string
		wantErr  bool
	}{
		{in: "combine:repo:read", perm: "combine:repo:read"},
		{in: "combine:repo:push@repo=acme/*,branch=main", perm: "combine:repo:push", scope: map[string]string{"repo": "acme/*", "branch": "main"}},
		{in: "a:b:c@k=x=y", perm: "a:b:c", scope: map[string]string{"k": "x=y"}},
		{in: "", wantErr: true},
		{in: "@k=v", wantErr: true},
		{in: "a:b:c@", wantErr: true},
		{in: "a:b:c@k", wantErr: true},
		{in: "a:b:c@k=", wantErr: true},
		{in: "a:b:c@k=v,k=w", wantErr: true},
	} {
		g, err := parseGrant(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseGrant(%q): want error", tc.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseGrant(%q): %v", tc.in, err)
			continue
		}
		if g.Permission != tc.perm || !maps.Equal(g.Scope, tc.scope) {
			t.Errorf("parseGrant(%q) = %q %v, want %q %v", tc.in, g.Permission, g.Scope, tc.perm, tc.scope)
		}
	}
}
