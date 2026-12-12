// SPDX-License-Identifier: GPL-3.0-or-later
package skills

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestSkillsListAndShow(t *testing.T) {
	var listOut bytes.Buffer
	cmd := NewCmd()
	cmd.SetOut(&listOut)
	cmd.SetArgs([]string{"list"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("skills list: %v", err)
	}
	if !strings.Contains(listOut.String(), "hive-agent-quickstart") || !strings.Contains(listOut.String(), "hive-operator-guide") {
		t.Fatalf("unexpected skills list output:\n%s", listOut.String())
	}

	var jsonOut bytes.Buffer
	cmdJSON := NewCmd()
	cmdJSON.SetOut(&jsonOut)
	cmdJSON.SetArgs([]string{"list", "--json"})
	if err := cmdJSON.Execute(); err != nil {
		t.Fatalf("skills list --json: %v", err)
	}
	var parsed []SkillSummary
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal skills list --json: %v\n%s", err, jsonOut.String())
	}
	if len(parsed) != 2 || parsed[0].Name != "hive-agent-quickstart" || parsed[1].Name != "hive-operator-guide" {
		t.Fatalf("unexpected parsed JSON skills: %+v", parsed)
	}

	internalsRe := regexp.MustCompile(`(?i)(` + "kaz" + "atronics|" + "mlt" + "vs|" + "box" + "ite|" + "kaz" + `w)`)
	for _, s := range parsed {
		var showOut bytes.Buffer
		showCmd := NewCmd()
		showCmd.SetOut(&showOut)
		showCmd.SetArgs([]string{"show", s.Name})
		if err := showCmd.Execute(); err != nil {
			t.Fatalf("skills show %s: %v", s.Name, err)
		}
		if showOut.Len() == 0 {
			t.Fatalf("empty output for skill %s", s.Name)
		}
		if internalsRe.Match(showOut.Bytes()) {
			t.Errorf("embedded skill %s contains deployment-specific internals", s.Name)
		}
	}

	errCmd := NewCmd()
	errCmd.SetArgs([]string{"show", "nonexistent-skill"})
	if err := errCmd.Execute(); err == nil {
		t.Fatal("expected error for unknown skill name")
	}
}
