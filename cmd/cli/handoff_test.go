// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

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

	p.Handoff.NoteVersion = "nv_1"
	buf.Reset()
	printProvisioningMarkdown(&buf, p)
	if want := "\n_Saved 2026-12-15T05:00:00Z, version nv_1_\n"; !strings.Contains(buf.String(), want) {
		t.Fatalf("output missing %q:\n%s", want, buf.String())
	}
}

// The proof goes from the environment to the request body, and is never shown.
func TestHandoffCommands_ProofAndVersion(t *testing.T) {
	const proof = "hcr_test_secret"
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = fmt.Sprintf("%s %s %s If-Match=%q", r.Method, r.URL.RequestURI(), b, r.Header.Values("If-Match"))
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/provisioning"):
			_, _ = w.Write([]byte(`{"agent":{"id":"a1"},"handoff_context_ref":"` + proof + `"}`))
		case strings.Contains(string(b), "context_ref"):
			_, _ = w.Write([]byte(`{"agent_id":"a1","content":"note","updated_at":"2026-12-15T05:00:00Z","note_version":"nv_1"}`))
		default:
			_, _ = w.Write([]byte(`{"agent_id":"a1","content":"note","updated_at":"2026-12-15T05:00:00Z"}`))
		}
	}))
	defer srv.Close()
	run := func(cmd *cobra.Command, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd.SetArgs(append(args, "--url", srv.URL))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if strings.Contains(out.String(), proof) {
			t.Errorf("%v printed the proof: %s", args, out.String())
		}
		return out.String()
	}
	check := func(want string) {
		t.Helper()
		if got != want {
			t.Errorf("request = %s, want %s", got, want)
		}
	}

	t.Setenv("HIVE_TOKEN", "tok")
	t.Setenv(handoffContextRefEnv, "")
	if out := run(newHandoffCmd(), "set", "--content", "note"); !strings.Contains(out, "saved without a proof") {
		t.Errorf("no warning without a proof: %s", out)
	}
	check(`PUT /v1/agents/me/handoff {"content":"note"} If-Match=[]`)
	t.Setenv(handoffContextRefEnv, proof)
	if out := run(newHandoffCmd(), "set", "--content", "note"); strings.Contains(out, "Warning") {
		t.Errorf("warning with a proof: %s", out)
	}
	check(`PUT /v1/agents/me/handoff {"content":"note","context_ref":"` + proof + `"} If-Match=[]`)
	for _, version := range []string{"nv_1", `"nv_1"`} {
		run(newHandoffCmd(), "clear", "--if-match", version)
		check(`DELETE /v1/agents/me/handoff  If-Match=["\"nv_1\""]`)
	}
	run(newHandoffCmd(), "clear")
	check(`DELETE /v1/agents/me/handoff  If-Match=[]`)

	run(newGetProvisioningCmd(), "--json")

	setCmd, _, err := newHandoffCmd().Find([]string{"set"})
	if err != nil || setCmd.Flag("context-ref") != nil {
		t.Errorf("set has a flag for the proof (%v)", err)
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
