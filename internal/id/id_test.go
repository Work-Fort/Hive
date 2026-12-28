// SPDX-License-Identifier: Apache-2.0
package id

import (
	"strings"
	"testing"
)

func TestNew_Format(t *testing.T) {
	tests := []struct {
		prefix string
	}{
		{"tm"},
		{"rl"},
		{"ag"},
		{"doc"},
		{"tk"},
	}
	for _, tt := range tests {
		id := New(tt.prefix)
		if !strings.HasPrefix(id, tt.prefix+"_") {
			t.Errorf("New(%q) = %q, missing prefix", tt.prefix, id)
		}
		// prefix + "_" + 16 hex chars
		wantLen := len(tt.prefix) + 1 + 16
		if len(id) != wantLen {
			t.Errorf("New(%q) = %q, len %d, want %d", tt.prefix, id, len(id), wantLen)
		}
	}
}

func TestNew_Unique(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 1000; i++ {
		id := New("tm")
		if seen[id] {
			t.Fatalf("duplicate ID: %s", id)
		}
		seen[id] = true
	}
}
