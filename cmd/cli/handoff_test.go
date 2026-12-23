// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
)

func TestPrintProvisioningMarkdown_Handoff(t *testing.T) {
	p := &client.ProvisioningResponse{Memory: []client.Document{{ID: "doc_1", Title: "Notes", Content: "n"}}}
	var buf bytes.Buffer
	printProvisioningMarkdown(&buf, p)
	if strings.Contains(buf.String(), "Pending Handoff") {
		t.Fatalf("handoff rendered when absent:\n%s", buf.String())
	}

	p.Handoff = &client.ProvisioningHandoff{Content: "resume here\n", UpdatedAt: time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC)}
	buf.Reset()
	printProvisioningMarkdown(&buf, p)
	want := "\n## Pending Handoff\n_Saved 2026-12-15T05:00:00Z_\n\nresume here\n\n## Agent Memory (1)\n"
	if !strings.Contains(buf.String(), want) {
		t.Fatalf("output missing %q:\n%s", want, buf.String())
	}
}

func TestHandoffSet_RejectsMissingContent(t *testing.T) {
	for _, args := range [][]string{
		{"set"},
		{"set", "--content", " "},
		{"set", "--content-file", "-"},
		{"set", "--content", "a", "--content-file", "-"},
	} {
		cmd := newHandoffCmd()
		cmd.SetArgs(args)
		cmd.SetIn(strings.NewReader("\n"))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "content") && !strings.Contains(err.Error(), "not both") {
			t.Errorf("hive handoff %v err = %v", args, err)
		}
	}
}

func TestPrintProvisioningMarkdown_AllotSlugs(t *testing.T) {
	p := &client.ProvisioningResponse{Profile: &client.ResolvedProfile{Account: "claude-work", AccountKind: "claude-acp", Model: "m"}}
	var buf bytes.Buffer
	printProvisioningMarkdown(&buf, p)
	if strings.Contains(buf.String(), "- Allot:") {
		t.Fatalf("allot rendered when unset:\n%s", buf.String())
	}
	p.Profile.AllotProvider, p.Profile.AllotAccount = "claude-max", "work-fleet"
	buf.Reset()
	printProvisioningMarkdown(&buf, p)
	if !strings.Contains(buf.String(), "(restart requested: 0)\n- Allot: claude-max / work-fleet\n") {
		t.Fatalf("allot line missing:\n%s", buf.String())
	}
}

func TestPrintProvisioningMarkdown_Wakeable(t *testing.T) {
	var buf bytes.Buffer
	printProvisioningMarkdown(&buf, &client.ProvisioningResponse{Wakeable: true})
	if !strings.Contains(buf.String(), "- Wakeable: yes\n") {
		t.Fatalf("wakeable line missing:\n%s", buf.String())
	}
	buf.Reset()
	printProvisioningMarkdown(&buf, &client.ProvisioningResponse{WakeBlocker: "no_wake_spec"})
	if !strings.Contains(buf.String(), "- Wakeable: no (no_wake_spec)\n") {
		t.Fatalf("blocker line missing:\n%s", buf.String())
	}
}
