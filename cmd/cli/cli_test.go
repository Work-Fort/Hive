// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCommands_RegistrationAndZeroSecretFlags(t *testing.T) {
	cmds := Commands()
	wantNames := []string{
		"get-provisioning",
		"health",
		"teams",
		"directory",
		"prefs",
		"devices",
		"roles",
		"base-prompts",
		"catalog",
		"profile",
		"docs",
		"memory",
		"history",
		"handoff",
		"tasks",
		"agents",
		"tool-sets",
		"runtime-images",
		"runtime-env",
		"settings",
		"project",
		"pool",
		"rollout", "fleet",
	}
	var gotNames []string
	for _, c := range cmds {
		gotNames = append(gotNames, c.Name())

		// Ensure no command exposes raw --token or --api-key in argv.
		for _, forbidden := range []string{"token", "api-key", "secret"} {
			if c.Flags().Lookup(forbidden) != nil || c.PersistentFlags().Lookup(forbidden) != nil {
				t.Errorf("command %q exposes forbidden raw secret flag --%s", c.Name(), forbidden)
			}
		}

		// Verify --help renders cleanly.
		var buf bytes.Buffer
		c.SetOut(&buf)
		c.SetArgs([]string{"--help"})
		if err := c.Execute(); err != nil {
			t.Errorf("command %q --help failed: %v", c.Name(), err)
		}
		if !strings.Contains(buf.String(), c.Use) {
			t.Errorf("command %q help missing use string", c.Name())
		}
	}

	if !slices.Equal(gotNames, wantNames) {
		t.Errorf("Commands() = %v, want %v", gotNames, wantNames)
	}
}

func TestReadTextInput(t *testing.T) {
	file := filepath.Join(t.TempDir(), "input.md")
	if err := os.WriteFile(file, []byte("# File Body\n"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	if s, ok, err := readTextInput("inline", "", true, false, strings.NewReader("")); err != nil || !ok || s != "inline" {
		t.Errorf("inline: got (%q, %v, %v)", s, ok, err)
	}
	if s, ok, err := readTextInput("", file, false, true, strings.NewReader("")); err != nil || !ok || s != "# File Body\n" {
		t.Errorf("file: got (%q, %v, %v)", s, ok, err)
	}
	if s, ok, err := readTextInput("", "-", false, true, strings.NewReader("stdin data")); err != nil || !ok || s != "stdin data" {
		t.Errorf("stdin: got (%q, %v, %v)", s, ok, err)
	}
	if _, _, err := readTextInput("a", file, true, true, strings.NewReader("")); err == nil {
		t.Error("expected conflict error when both inline and file are provided")
	}
}

func TestParseRoleAssignments(t *testing.T) {
	got, err := parseRoleAssignments([]string{"rl_one:5", "rl_two"})
	if err != nil {
		t.Fatalf("parseRoleAssignments: %v", err)
	}
	if len(got) != 2 || got[0].RoleID != "rl_one" || got[0].Priority != 5 || got[1].RoleID != "rl_two" || got[1].Priority != 2 {
		t.Fatalf("unexpected assignments: %+v", got)
	}
	if _, err := parseRoleAssignments([]string{"rl_bad:notanint"}); err == nil {
		t.Error("expected error for non-integer priority")
	}
}
