// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// HasImage knows every image called built/... on node-1.
func (s *stillVM) HasImage(_ context.Context, nodeID, ref string) (bool, error) {
	return nodeID == "node-1" && strings.HasPrefix(ref, "built/"), nil
}

func TestREST_ToolSets(t *testing.T) {
	e := newReplaceEnv(t)
	e.nexus.vm.NodeID = "node-1"
	e.agentA.Runtime = "claude" // Adjutant's name of adjutant-acp
	if err := e.store.UpdateAgent(context.Background(), e.agentA); err != nil {
		t.Fatal(err)
	}
	const path = "/v1/tool-sets/media"
	sum := strings.Repeat("ab", 32)
	content := map[string]any{
		"description": "Audio", "packages": []any{map[string]any{"name": "ffmpeg-free", "source": "rpmfusion"}},
		"binaries": []any{map[string]any{"name": "tool", "version": "1.0", "arch": map[string]any{"arm64": map[string]any{"url": "https://example.com/t", "sha256": sum}}}},
		"env":      map[string]any{"TOOL_HOME": "/opt"}, "checks": []any{map[string]any{"name": "runs", "script": "a\nb"}},
	}
	report := func(image string) map[string]any {
		return map[string]any{"runtime": "adjutant-acp", "node_id": "node-1", "image": image, "set_revision": 1}
	}
	agent := "/v1/agents/" + e.agentA.ID
	assign := func(name any) map[string]any {
		return map[string]any{"name": "agent-alpha", "team_id": e.teamA.ID, "runtime": "claude", "tool_set": name}
	}

	if ts := decodeJSON[toolSetResponse](t, e.expect(http.StatusOK, http.MethodPut, path, "root-tok", content)); ts.Revision != 1 || ts.Images == nil || ts.Packages[0].Source != "rpmfusion" {
		t.Errorf("created = %+v", ts)
	}

	// Neither the agent itself, nor its lead with agent:configure, nor someone
	// who manages one team may change what runs in the VMs.
	for _, tok := range []string{"agent-tok", "lead-tok", "carol-tok", "reader-tok"} {
		e.expect(http.StatusForbidden, http.MethodPut, path, tok, content)
		e.expect(http.StatusForbidden, http.MethodPut, "/v1/tool-sets/own", tok, content)
		e.expect(http.StatusForbidden, http.MethodDelete, path, tok, nil)
		e.expect(http.StatusForbidden, http.MethodPost, path+"/images", tok, report("built/media:1"))
		e.expect(http.StatusForbidden, http.MethodPut, agent, tok, assign("media"))
	}
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", "carol-tok",
		map[string]any{"id": "x", "name": "x", "team_id": e.teamA.ID, "tool_set": "media"})
	e.expect(http.StatusForbidden, http.MethodGet, path, "agent-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/tool-sets", "agent-tok", nil)
	e.expect(http.StatusOK, http.MethodGet, path, "reader-tok", nil)

	// Refused content, including fields that do not exist.
	for name, body := range map[string]map[string]any{
		"build command":  {"run": []string{"make"}},
		"package field":  {"packages": []any{map[string]any{"name": "a", "url": "https://example.com"}}},
		"package option": {"packages": []any{map[string]any{"name": "--nogpgcheck"}}},
		"arch":           {"binaries": []any{map[string]any{"name": "t", "version": "1", "arch": map[string]any{"mips": map[string]any{"url": "https://example.com/t", "sha256": sum}}}}},
		"env":            {"env": map[string]any{"HIVE_URL": "x"}},
	} {
		if raw := string(e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, "root-tok", body)); raw == "" {
			t.Errorf("%s: empty problem", name)
		}
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/tool-sets/Media", "root-tok", content)
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/tool-sets/nope", "root-tok", nil)

	// The reference is tri-state and in every agent response.
	e.expect(http.StatusNotFound, http.MethodPut, agent, "root-tok", assign("nope"))
	if a := decodeJSON[agentResponse](t, e.expect(http.StatusOK, http.MethodPut, agent, "root-tok", assign("media"))); a.ToolSet != "media" {
		t.Errorf("updated agent = %+v", a)
	}
	unrelated := assign("")
	delete(unrelated, "tool_set")
	e.expect(http.StatusOK, http.MethodPut, agent, "carol-tok", unrelated)
	e.expect(http.StatusOK, http.MethodPut, agent, "carol-tok", assign("media")) // no change
	e.expect(http.StatusForbidden, http.MethodPut, agent, "carol-tok", assign(""))
	for _, p := range []string{agent, "/v1/agents"} {
		if raw := string(e.expect(http.StatusOK, http.MethodGet, p, "root-tok", nil)); !strings.Contains(raw, `"ToolSet":"media"`) {
			t.Errorf("%s = %s", p, raw)
		}
	}
	e.expect(http.StatusConflict, http.MethodDelete, path, "root-tok", nil)
	if open, _ := e.store.ListOpenReplacements(context.Background()); len(open) != 0 {
		t.Errorf("assigning a set queued %+v", open[0])
	}

	// Reports.
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, path+"/images", "root-tok", report("missing:1"))
	e.expect(http.StatusNotFound, http.MethodPost, "/v1/tool-sets/nope/images", "root-tok", report("built/media:1"))
	out := decodeJSON[struct {
		Image  toolSetImageResponse `json:"image"`
		Queued []struct {
			AgentID       string `json:"agent_id"`
			ReplacementID string `json:"replacement_id"`
		} `json:"queued"`
		Skipped []any `json:"skipped"`
	}](t, e.expect(http.StatusOK, http.MethodPost, path+"/images", "root-tok", report("built/media:1")))
	if out.Image.Image != "built/media:1" || out.Image.ReportedBy != "root-admin" || len(out.Queued) != 1 || out.Queued[0].AgentID != e.agentA.ID || out.Queued[0].ReplacementID == "" || out.Skipped == nil {
		t.Errorf("report = %+v", out)
	}
	if open, _ := e.store.ListOpenReplacements(context.Background()); len(open) != 1 || open[0].Source != domain.ReplacementSourceToolSet {
		t.Errorf("open = %+v", open)
	}
	e.expect(http.StatusOK, http.MethodPut, "/v1/tool-sets/other", "root-tok", map[string]any{})
	e.expect(http.StatusConflict, http.MethodPost, "/v1/tool-sets/other/images", "root-tok", report("built/media:1"))
	if ts := decodeJSON[toolSetResponse](t, e.expect(http.StatusOK, http.MethodGet, path, "root-tok", nil)); len(ts.Images) != 1 || ts.Images[0].NodeID != "node-1" || ts.Images[0].SetRevision != 1 {
		t.Errorf("set = %+v", ts)
	}

	e.expect(http.StatusOK, http.MethodPut, agent, "root-tok", assign(""))
	e.expect(http.StatusNoContent, http.MethodDelete, path, "root-tok", nil)
}

func TestREST_ReportToolSetImageWithoutNexus(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.expect(http.StatusOK, http.MethodPut, "/v1/tool-sets/media", "root-tok", map[string]any{})
	e.expect(http.StatusServiceUnavailable, http.MethodPost, "/v1/tool-sets/media/images", "root-tok",
		map[string]any{"runtime": "adjutant-acp", "node_id": "node-1", "image": "built/media:1", "set_revision": 1})
}
