// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

// conflictFort is a daemon with a person who writes in the web UI and a worker
// who uses the CLI and MCP.
type conflictFort struct {
	url, humanToken, workerKey, worker string
}

// editorAnswer is what the web UI's editor reads of an answer.
type editorAnswer struct {
	status          int
	etag            string
	Revision        int    `json:"Revision"`
	ID              string `json:"ID"`
	Content         string `json:"Content"`
	CurrentRevision int    `json:"current_revision"`
	UpdatedBy       string `json:"updated_by"`
	UpdatedAt       string `json:"updated_at"`
}

// editor sends a request as the web UI does.
func (f conflictFort) editor(t *testing.T, method, path, ifMatch string, body any) editorAnswer {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(ctx(), method, f.url+path, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.humanToken)
	req.Header.Set("Content-Type", "application/json")
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	a := editorAnswer{status: resp.StatusCode, etag: resp.Header.Get("ETag")}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatalf("%s %s: %v in %s", method, path, err, raw)
		}
	}
	return a
}

// cli runs the worker's hive command and returns its output, and whether it
// succeeded.
func (f conflictFort) cli(t *testing.T, args ...string) (string, bool) {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte(f.workerKey), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(hiveBin, append(args, "--url", f.url, "--token-file", keyFile)...).CombinedOutput()
	return string(out), err == nil
}

// mcp calls a tool as the worker.
func (f conflictFort) mcp(t *testing.T, tool string, args map[string]any) (string, bool) {
	t.Helper()
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte(f.workerKey), 0o600); err != nil {
		t.Fatal(err)
	}
	call, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(hiveBin, "mcp-bridge", "--url", f.url, "--token-file", keyFile, "--log-level", "disabled")
	cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"e2e","version":"1.0"}}}` +
		"\n" + `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" + string(call) + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("mcp-bridge: %v\n%s", err, out)
	}
	for line := range strings.Lines(string(out)) {
		var answer struct {
			ID     int `json:"id"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(line), &answer) == nil && answer.ID == 2 && len(answer.Result.Content) > 0 {
			return answer.Result.Content[0].Text, !answer.Result.IsError
		}
	}
	t.Fatalf("no answer of %s in %s", tool, out)
	return "", false
}

// connectedFort is a daemon that people reach through an identity provider.
func connectedFort(t *testing.T) conflictFort {
	h := newHarness(t)
	team, err := h.Client.CreateTeam(ctx(), "writers")
	if err != nil {
		t.Fatal(err)
	}
	const worker = "memory-helper"
	if _, err := h.Client.CreateAgent(ctx(), worker, worker, team.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Client.CreatePolicyRule(ctx(), client.PolicyRuleInput{
		Team: "self", Principals: []string{worker}, Capabilities: []string{"memory:read", "memory:write"},
	}); err != nil {
		t.Fatal(err)
	}
	key, err := h.Client.CreateAPIKey(ctx(), client.CreateAPIKeyInput{Name: worker, Principal: worker})
	if err != nil {
		t.Fatal(err)
	}
	return conflictFort{
		url:        fmt.Sprintf("http://127.0.0.1:%d", h.port),
		humanToken: h.SignJWT("00000000-0000-0000-0000-000000000000", "e2e-admin", "E2E Admin", []string{"admin"}),
		workerKey:  key.Key, worker: worker,
	}
}

// embeddedFort is a daemon in local mode, as in the app, with an ephemeral
// worker that Flow minted a key for.
func embeddedFort(t *testing.T) conflictFort {
	stub, stop, sign := startOIDCStubFor(localIssuer, "workfort-local")
	t.Cleanup(stop)
	d := startLocalDaemon(t, freshDB(t), "--local-mode", "--seed-file", writeLocalSeed(t, stub+"/jwks"))
	d.waitHealthy()
	key, err := client.New(d.url, localFlowKey).CreateAPIKey(ctx(), client.CreateAPIKeyInput{
		Name: localWorker, Principal: localWorker, Scopes: []string{"memory:read", "memory:write"}, Runtime: "acp",
	})
	if err != nil {
		t.Fatal(err)
	}
	return conflictFort{url: d.url, humanToken: sign(localSub, "localuser", "Local User", nil), workerKey: key.Key, worker: localWorker}
}

// TestEditorConflictJourney is a person writing in the web UI while a worker
// changes the same document: the requests are those of the editor and its
// conflict window (web/src/memory), whose own tests cover what it shows.
func TestEditorConflictJourney(t *testing.T) {
	for name, fort := range map[string]func(*testing.T) conflictFort{"Connected": connectedFort, "Embedded": embeddedFort} {
		t.Run(name, func(t *testing.T) {
			f := fort(t)
			memory := "/v1/agents/" + f.worker + "/memory"
			save := func(content string) map[string]any { return map[string]any{"title": "Guide", "content": content} }
			const draft = "one\ntwo, by the person\nthree"

			opened := f.editor(t, "POST", memory, "", save("one\ntwo\nthree"))
			if opened.status != http.StatusCreated || opened.Revision != 1 || opened.etag != `"1"` {
				t.Fatalf("created = %+v", opened)
			}
			path := "/v1/documents/" + opened.ID

			// The worker saves first, from the revision it read.
			if out, ok := f.cli(t, "memory", "get", opened.ID); !ok || !strings.Contains(out, "Revision: 1\n") {
				t.Errorf("hive memory get = %s", out)
			}
			if out, ok := f.cli(t, "memory", "update", opened.ID, "--content", "one\ntwo\nthree\nfour, by the worker", "--base-revision", "1"); !ok || !strings.Contains(out, "revision 2") {
				t.Fatalf("hive memory update = %s", out)
			}

			// The person's save changes nothing, and says who was first.
			conflict := f.editor(t, "PUT", path, `"1"`, save(draft))
			if conflict.status != http.StatusConflict || conflict.CurrentRevision != 2 || conflict.etag != `"2"` || conflict.UpdatedBy != f.worker || conflict.UpdatedAt == "" {
				t.Fatalf("save over the worker = %+v", conflict)
			}
			reviewed := f.editor(t, "GET", path, "", nil)
			if reviewed.Revision != 2 || !strings.Contains(reviewed.Content, "four, by the worker") {
				t.Fatalf("current = %+v", reviewed)
			}

			// Another change arrives while the window is open.
			if out, ok := f.mcp(t, "update_memory", map[string]any{"id": opened.ID, "content": "zero, by the worker\none\ntwo\nthree\nfour, by the worker", "base_revision": 2}); !ok {
				t.Fatalf("update_memory = %s", out)
			}
			combined := save("zero, by the worker\none\ntwo, by the person\nthree\nfour, by the worker")
			if again := f.editor(t, "PUT", path, `"2"`, combined); again.status != http.StatusConflict || again.CurrentRevision != 3 {
				t.Fatalf("retry over a second change = %+v", again)
			}
			if saved := f.editor(t, "PUT", path, `"3"`, combined); saved.status != http.StatusOK || saved.Revision != 4 || saved.Content != combined["content"] {
				t.Fatalf("combined = %+v", saved)
			}

			// Now the worker is the one who is late.
			out, ok := f.cli(t, "memory", "update", opened.ID, "--content", "late", "--base-revision", "3")
			if ok || !strings.Contains(out, "nothing was saved") || !strings.Contains(out, "--base-revision 4") {
				t.Errorf("late hive memory update = %s", out)
			}
			if out, ok := f.mcp(t, "update_memory", map[string]any{"id": opened.ID, "content": "late", "base_revision": 3}); ok || !strings.Contains(out, "current revision is 4") {
				t.Errorf("late update_memory = %s", out)
			}

			// The worker deletes the document: a save never brings it back.
			if out, ok := f.cli(t, "memory", "delete", opened.ID); !ok {
				t.Fatalf("hive memory delete = %s", out)
			}
			if gone := f.editor(t, "PUT", path, `"4"`, save(draft)); gone.status != http.StatusNotFound || gone.etag != "" || gone.CurrentRevision != 0 {
				t.Errorf("save after the deletion = %+v", gone)
			}
			human := client.New(f.url, f.humanToken)
			page, err := human.ListDocumentRevisions(ctx(), opened.ID, client.RevisionListOptions{Limit: 1})
			if err != nil || len(page.Revisions) != 1 || page.Revisions[0].Action != "delete" || page.Revisions[0].Actor != f.worker || page.Revisions[0].Number != 5 {
				t.Fatalf("last version = %+v, %v", page, err)
			}
			restored := f.editor(t, "POST", path+"/revisions/5/restore", `"5"`, nil)
			if restored.status != http.StatusOK || restored.Revision != 6 {
				t.Fatalf("restore = %+v", restored)
			}
			if mine := f.editor(t, "PUT", path, `"6"`, save(draft)); mine.status != http.StatusOK || mine.Revision != 7 || mine.Content != draft {
				t.Errorf("save after the restore = %+v", mine)
			}

			// The Go client sees the same conflict, typed.
			var typed *client.DocumentConflictError
			_, err = human.UpdateDocument(ctx(), opened.ID, "Guide", "x", client.WithBaseRevision(6))
			if !errors.As(err, &typed) || !errors.Is(err, client.ErrConflict) || typed.CurrentRevision != 7 || typed.UpdatedBy == "" || typed.UpdatedAt.IsZero() {
				t.Errorf("client update = %v", err)
			}
			if err := human.DeleteDocument(ctx(), opened.ID, client.IfDocumentRevision(6)); !errors.As(err, &typed) {
				t.Errorf("client delete = %v", err)
			}
			if err := human.DeleteDocument(ctx(), opened.ID, client.IfDocumentRevision(7)); err != nil {
				t.Errorf("client delete of the current revision = %v", err)
			}
			if fresh := f.editor(t, "POST", memory, "", save(draft)); fresh.status != http.StatusCreated || fresh.Revision != 1 || fresh.ID == opened.ID || fresh.Content != draft {
				t.Errorf("saved as new = %+v", fresh)
			}
		})
	}
}
