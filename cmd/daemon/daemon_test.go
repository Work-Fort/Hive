// SPDX-License-Identifier: Apache-2.0
package daemon

import "testing"

func TestParseLocalMode(t *testing.T) {
	admins := []string{"alice"}
	for _, c := range []struct {
		raw, seed, policy string
		admins            []string
		want, ok          bool
	}{
		{"false", "", "p", admins, false, true},
		{"true", "", "", nil, true, true},
		{"true", "s", "", nil, true, true},
		{"1", "", "", nil, true, true},
		{"yes please", "", "", nil, false, false},
		{"false", "s", "", nil, false, false},
		{"true", "", "p", nil, false, false},
		{"true", "", "", admins, false, false},
	} {
		got, err := parseLocalMode(c.raw, c.seed, c.policy, c.admins)
		if got != c.want || (err == nil) != c.ok {
			t.Errorf("parseLocalMode(%q, %q, %q, %v) = %v, %v", c.raw, c.seed, c.policy, c.admins, got, err)
		}
	}
}
