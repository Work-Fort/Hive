// SPDX-License-Identifier: Apache-2.0
package domain

import "testing"

func TestIsUnscoped(t *testing.T) {
	cases := []struct {
		scope map[string]string
		want  bool
	}{
		{nil, true},
		{map[string]string{}, true},
		{map[string]string{"team": "*"}, true},
		{map[string]string{"team": "*", "repo": "*"}, true},
		{map[string]string{"team": "self"}, false},
		{map[string]string{"team": "team:*"}, false},
		{map[string]string{"team": "team:x"}, false},
		{map[string]string{"team": "*", "repo": "hive"}, false},
	}
	for _, c := range cases {
		if got := IsUnscoped(c.scope); got != c.want {
			t.Errorf("IsUnscoped(%v) = %v, want %v", c.scope, got, c.want)
		}
	}
}
