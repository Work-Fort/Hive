// SPDX-License-Identifier: Apache-2.0
package cli

import "testing"

func TestParseMemorySources(t *testing.T) {
	srcs, err := parseMemorySources([]string{"agent:ag_1:doc_1", "team:tm_1:doc_2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(srcs) != 2 || srcs[1].Level != "team" || srcs[1].OwnerID != "tm_1" || srcs[1].DocumentID != "doc_2" {
		t.Fatalf("srcs = %+v", srcs)
	}
	if got := formatMemorySources(srcs); got != "agent:ag_1:doc_1, team:tm_1:doc_2" {
		t.Errorf("format = %q", got)
	}
	for _, bad := range []string{"agent:ag_1", "org:x:doc", "agent::doc", "agent:a:b:c"} {
		if _, err := parseMemorySources([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
