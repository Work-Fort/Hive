// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"maps"
	"strings"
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

// An explicit --base-revision of 0 or less would send no If-Match and save
// unconditionally, so the CLI refuses it before contacting Hive.
func TestBaseRevisionRejectsNonPositive(t *testing.T) {
	for _, args := range [][]string{
		{"bundles", "create", "b1", "--grant", "a:b:c", "--base-revision", "0"},
		{"bundles", "update", "b1", "--grant", "a:b:c", "--base-revision", "-1"},
		{"bundles", "delete", "b1", "--base-revision", "0"},
		{"assignments", "delete", "a1", "--base-revision", "0"},
		{"bundles", "rollback", "3", "--base-revision", "0"},
	} {
		cmd := NewCmd()
		cmd.SetArgs(args)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "--base-revision must be a positive revision") {
			t.Errorf("%v: err = %v, want positive-revision error", args, err)
		}
	}
}
