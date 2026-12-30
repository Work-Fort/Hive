// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

type appliedView struct {
	Effective *struct {
		Runtime                string  `json:"runtime"`
		ProfileRevision        int64   `json:"profile_revision"`
		AppliedProfileRevision *int64  `json:"applied_profile_revision"`
		AppliedRuntime         string  `json:"applied_runtime"`
		AppliedHarness         string  `json:"applied_harness"`
		AppliedModel           string  `json:"applied_model"`
		AppliedAt              *string `json:"applied_at"`
	} `json:"effective"`
	Warnings          []string `json:"warnings"`
	ReplacementQueued bool     `json:"replacement_queued"`
	PendingReason     string   `json:"pending_reason"`
}

func TestREST_AppliedProfileReport(t *testing.T) {
	e, _ := newPreflightEnv(t)
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "m"})
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "m2"})
	const me = "/v1/agents/me/applied-profile"
	e.grant(e.agentA.ID, "self", "role:read")

	// Who may report.
	body := map[string]any{"applied_profile_revision": 1, "runtime": "adjutant-acp", "harness": "agy", "model": "m"}
	e.expect(http.StatusUnauthorized, http.MethodPut, me, "", body)
	e.expect(http.StatusForbidden, http.MethodPut, me, "root-tok", body)
	e.expect(http.StatusForbidden, http.MethodPut, me, "reader-tok", body)
	e.tokens["ghost-tok"] = hiveauth.Identity{Subject: "ghost", Username: "ghost", AuthMethod: "mtls"}
	e.expect(http.StatusNotFound, http.MethodPut, me, "ghost-tok", body)
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, me, "agent-tok", map[string]any{"applied_profile_revision": -1})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, me, "agent-tok", map[string]any{"runtime": "x"})

	got := decodeJSON[appliedProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, me, "agent-tok", body))
	if got.AgentID != e.agentA.ID || got.AppliedProfileRevision != 1 || got.ProfileRevision != 2 || got.InSync ||
		got.AppliedRuntime != "adjutant-acp" || got.AppliedHarness != "agy" || got.AppliedModel != "m" || got.AppliedAt.IsZero() {
		t.Errorf("report = %+v", got)
	}
	// Idempotent; in sync at the current revision.
	body["applied_profile_revision"], body["model"] = 2, "m2"
	for range 2 {
		got = decodeJSON[appliedProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, me, "agent-tok", body))
		if !got.InSync || got.ProfileRevision != 2 {
			t.Errorf("report = %+v", got)
		}
	}

	// Profile views show it, the fleet list from the store only.
	for _, path := range []string{own, "/v1/agent-profiles"} {
		raw := e.expect(http.StatusOK, http.MethodGet, path, "root-tok", nil)
		var v appliedView
		if path == own {
			v = decodeJSON[appliedView](t, raw)
		} else {
			for _, item := range decodeJSON[[]struct {
				AgentID string `json:"agent_id"`
				appliedView
			}](t, raw) {
				if item.AgentID == e.agentA.ID {
					v = item.appliedView
				}
			}
		}
		if v.Effective == nil || v.Effective.AppliedProfileRevision == nil || *v.Effective.AppliedProfileRevision != 2 ||
			v.Effective.AppliedModel != "m2" || v.Effective.AppliedHarness != "agy" || v.Effective.AppliedAt == nil {
			t.Errorf("%s: effective = %+v", path, v.Effective)
		}
	}
}

// Older Adjutant releases do not report: the single-agent view asks the VM,
// the fleet list never does.
func TestREST_AppliedProfileObserved(t *testing.T) {
	e, vms := newPreflightEnv(t)
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "m"})
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "m2"})
	*vms.st.ProfileRevision = 1

	list := func() *int64 {
		for _, item := range decodeJSON[[]struct {
			AgentID string `json:"agent_id"`
			appliedView
		}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agent-profiles", "root-tok", nil)) {
			if item.AgentID == e.agentA.ID && item.Effective != nil {
				return item.Effective.AppliedProfileRevision
			}
		}
		return nil
	}
	if rev := list(); rev != nil {
		t.Fatalf("fleet list before = %d", *rev)
	}
	// Only on request.
	if v := decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodGet, own, "root-tok", nil)); v.Effective.AppliedProfileRevision != nil {
		t.Fatalf("observed without asking = %+v", v.Effective)
	}
	own += "?observe_applied=true"
	v := decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodGet, own, "root-tok", nil))
	if v.Effective.AppliedProfileRevision == nil || *v.Effective.AppliedProfileRevision != 1 || v.Effective.AppliedModel != "" {
		t.Fatalf("observed = %+v", v.Effective)
	}
	if rev := list(); rev == nil || *rev != 1 {
		t.Errorf("fleet list after = %v", rev)
	}
	*vms.st.ProfileRevision = 2
	v = decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodGet, own, "root-tok", nil))
	if *v.Effective.AppliedProfileRevision != 2 || v.Effective.AppliedModel != "m2" || v.Effective.AppliedRuntime != "adjutant-acp" {
		t.Errorf("observed current = %+v", v.Effective)
	}
	// A stopped VM: the recorded state stays.
	vms.vm.State = "stopped"
	v = decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodGet, own, "root-tok", nil))
	if *v.Effective.AppliedProfileRevision != 2 {
		t.Errorf("after stop = %+v", v.Effective)
	}
}

func TestREST_StagedProfileWarnings(t *testing.T) {
	e, vms := newPreflightEnv(t)
	ctx := context.Background()
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	e.grant(e.agentA.ID, "self", "role:read")
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "native", "kind": "openai-compatible", "base_url": "https://llm.example/v1"})
	put := func(account string) appliedView {
		t.Helper()
		return decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": account, "model": "m"}))
	}
	if v := put("agy"); len(v.Warnings) != 0 || v.ReplacementQueued {
		t.Errorf("first save: %+v", v)
	}
	if v := put("agy"); len(v.Warnings) != 0 || v.ReplacementQueued || e.openReplacements() != 0 {
		t.Errorf("same runtime: %+v, %d open", v, e.openReplacements())
	}
	// Different ACP harness (agy -> copilot): a new image, so Hive queues the
	// replacement itself and nothing is left to warn about.
	if v := put("copilot"); len(v.Warnings) != 0 || !v.ReplacementQueued || v.PendingReason != "" || e.openReplacements() != 1 {
		t.Errorf("harness change: %+v, %d open", v, e.openReplacements())
	}
	// Same harness again: copilot's secret is not mounted, which still warns.
	v := put("copilot")
	if len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], "/run/secrets/copilot-token") || v.ReplacementQueued {
		t.Errorf("unmounted credential: %+v", v)
	}
	vms.st.SecretRefs = []string{"copilot-token"}
	if v := put("copilot"); len(v.Warnings) != 0 {
		t.Errorf("mounted, same harness: %+v", v)
	}
	// Cross-runtime: queued too; the pending replacement is reused.
	if v := put("native"); len(v.Warnings) != 0 || !v.ReplacementQueued || e.openReplacements() != 1 {
		t.Errorf("runtime change: %+v, %d open", v, e.openReplacements())
	}
	// apply_immediately: never warnings, and its own replacement path.
	if v := decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok",
		map[string]any{"account": "copilot", "model": "m", "apply_immediately": true})); len(v.Warnings) != 0 || v.ReplacementQueued {
		t.Errorf("apply_immediately: %+v", v)
	}
	// The agent still runs what it last reported: staging the same profile
	// again queues a replacement against that (a retry).
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/me/applied-profile", "agent-tok",
		map[string]any{"applied_profile_revision": 1, "runtime": "adjutant-native"})
	if v := put("copilot"); !v.ReplacementQueued || len(v.Warnings) != 0 {
		t.Errorf("against applied: %+v", v)
	}
	// Without a VM of its own Hive cannot replace the agent: the change waits,
	// and the answer says why.
	e.agentA.NexusVMID = ""
	if err := e.store.UpdateAgent(ctx, e.agentA); err != nil {
		t.Fatal(err)
	}
	v = put("native")
	if v.ReplacementQueued || !strings.Contains(v.PendingReason, "no VM of its own") ||
		len(v.Warnings) != 1 || !strings.Contains(v.Warnings[0], "runtime changes from adjutant-acp to") {
		t.Errorf("no VM: %+v", v)
	}
	// DELETE without apply_immediately: nothing resolves without a team
	// default, so there is nothing to warn about.
	if v := decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodDelete, own, "root-tok", nil)); len(v.Warnings) != 0 || v.ReplacementQueued {
		t.Errorf("delete to nothing: %+v", v)
	}
}

// The optional runtimes list is stored with the report and shown on the
// profile; reports without it (older runners) serve only their runtime.
func TestREST_AppliedProfileReportRuntimes(t *testing.T) {
	e, _ := newPreflightEnv(t)
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "m"})
	const me = "/v1/agents/me/applied-profile"
	e.grant(e.agentA.ID, "self", "role:read")
	served := func() []string {
		return decodeJSON[struct {
			ServedRuntimes []string `json:"served_runtimes"`
		}](t, e.expect(http.StatusOK, http.MethodGet, own, "root-tok", nil)).ServedRuntimes
	}
	body := map[string]any{"applied_profile_revision": 1, "runtime": "adjutant-acp", "harness": "agy", "model": "m",
		"runtimes": []string{"adjutant-acp", "adjutant-native", "adjutant-acp"}}
	e.expect(http.StatusOK, http.MethodPut, me, "agent-tok", body)
	if got := served(); strings.Join(got, ",") != "adjutant-acp,adjutant-native" {
		t.Errorf("served = %v", got)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, me, "agent-tok",
		map[string]any{"applied_profile_revision": 1, "runtimes": []string{"Bad Name"}})
	tooMany := make([]string, MaxReportedRuntimes+1)
	for i := range tooMany {
		tooMany[i] = "adjutant-acp"
	}
	for _, bad := range []any{tooMany, "adjutant-acp", []any{1}, []any{nil}} {
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, me, "agent-tok",
			map[string]any{"applied_profile_revision": 1, "runtimes": bad})
	}
	// Refused reports change nothing.
	if got := served(); strings.Join(got, ",") != "adjutant-acp,adjutant-native" {
		t.Errorf("served after refused reports = %v", got)
	}
	// Fields Hive doesn't know are ignored; null is the same as absent.
	body["not_a_field_yet"] = []string{"x"}
	e.expect(http.StatusOK, http.MethodPut, me, "agent-tok", body)
	if got := served(); strings.Join(got, ",") != "adjutant-acp,adjutant-native" {
		t.Errorf("served with an unknown field = %v", got)
	}
	body["runtimes"] = nil
	e.expect(http.StatusOK, http.MethodPut, me, "agent-tok", body)
	if got := served(); strings.Join(got, ",") != "adjutant-acp" {
		t.Errorf("served with null runtimes = %v", got)
	}
	delete(body, "runtimes")
	e.expect(http.StatusOK, http.MethodPut, me, "agent-tok", body)
	if got := served(); strings.Join(got, ",") != "adjutant-acp" {
		t.Errorf("served without runtimes = %v", got)
	}
}
