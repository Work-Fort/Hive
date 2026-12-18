// SPDX-License-Identifier: Apache-2.0
package daemon

import (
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
	Warnings []string `json:"warnings"`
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
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	e.grant(e.agentA.ID, "self", "role:read")
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "native", "kind": "openai-compatible", "base_url": "https://llm.example/v1"})
	put := func(account string) []string {
		t.Helper()
		return decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": account, "model": "m"})).Warnings
	}
	if w := put("agy"); len(w) != 0 {
		t.Errorf("first save: %v", w)
	}
	if w := put("agy"); len(w) != 0 {
		t.Errorf("same runtime: %v", w)
	}
	// Different ACP harness (agy -> copilot), and copilot's secret is not mounted.
	w := put("copilot")
	if len(w) != 2 || !strings.Contains(w[0], "ACP harness changes from agy to copilot") || !strings.Contains(w[1], "/run/secrets/copilot-token") {
		t.Errorf("harness change: %q", w)
	}
	// Saved again, mounted: nothing to warn about (nothing reported yet).
	vms.st.SecretRefs = []string{"copilot-token"}
	if w := put("copilot"); len(w) != 0 {
		t.Errorf("mounted, same harness: %q", w)
	}
	// Cross-runtime.
	w = put("native")
	if len(w) != 1 || !strings.Contains(w[0], "runtime changes from adjutant-acp to") || !strings.Contains(w[0], "Replace") {
		t.Errorf("runtime change: %q", w)
	}
	// apply_immediately: never warnings.
	if w := decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok",
		map[string]any{"account": "copilot", "model": "m", "apply_immediately": true})).Warnings; len(w) != 0 {
		t.Errorf("apply_immediately: %q", w)
	}
	// The agent still runs what it last reported: staging the same profile
	// again warns against that.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/me/applied-profile", "agent-tok",
		map[string]any{"applied_profile_revision": 1, "runtime": "adjutant-native"})
	w = put("copilot")
	if len(w) != 1 || !strings.Contains(w[0], "runtime changes from adjutant-native to adjutant-acp") {
		t.Errorf("against applied: %q", w)
	}
	// DELETE without apply_immediately: nothing resolves without a team
	// default, so there is nothing to warn about.
	if w := decodeJSON[appliedView](t, e.expect(http.StatusOK, http.MethodDelete, own, "root-tok", nil)).Warnings; len(w) != 0 {
		t.Errorf("delete to nothing: %q", w)
	}
}
