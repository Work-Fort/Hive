// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// unhealthyVM is a VM that Nexus gave up restarting and whose Adjutant
// reports a reason.
type unhealthyVM struct {
	stillVM
	reason string
	images []string
}

func (u *unhealthyVM) DrainStatus(_ context.Context, id string) (*nexus.DrainStatus, error) {
	if id != u.vm.ID {
		return nil, nexus.ErrVMNotFound
	}
	healthy, ready := u.reason == "", u.reason == ""
	return &nexus.DrainStatus{State: "running", Ready: &ready, Healthy: &healthy, UnhealthyReason: u.reason}, nil
}

func (u *unhealthyVM) HasImage(_ context.Context, _, ref string) (bool, error) {
	for _, i := range u.images {
		if i == ref {
			return true, nil
		}
	}
	return false, nil
}

func newRecoveryEnv(t *testing.T) (*replaceEnv, *unhealthyVM) {
	t.Helper()
	e := newReplaceEnv(t)
	u := &unhealthyVM{stillVM: *e.nexus, reason: "start_failed", images: []string{"img:v1"}}
	u.vm.Image, u.vm.NodeID = "img:v2", "node-1"
	u.vm.Health = &nexus.Health{GaveUp: true, Restarts: 5}
	e.nexus.vm = u.vm
	e.svc.VMs = u
	return e, u
}

func TestREST_VerifiedState(t *testing.T) {
	e, u := newRecoveryEnv(t)
	base := "/v1/agents/" + e.agentA.ID + "/verified-state"

	e.expect(http.StatusNotFound, http.MethodGet, base, "reader-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, base, "agent-tok", nil)
	for _, tok := range []string{"agent-tok", "reader-tok"} {
		e.expect(http.StatusForbidden, http.MethodPut, base, tok, map[string]any{"image": "img:v1"})
	}
	for _, bad := range []map[string]any{
		{"image": "img v1"}, {"image": "img:\x01"}, {"image": strings.Repeat("x", 513)}, {"image": "img:v1", "source": "Bad Label"},
	} {
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, base, "lead-tok", bad)
	}
	// Without an image Hive asks Nexus; an agent without a VM cannot.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/hive-lead/verified-state", "root-tok", map[string]any{})

	u.vm.Env["SECRET_KEY"] = "hunter22"
	raw := string(e.expect(http.StatusOK, http.MethodPut, base, "lead-tok", map[string]any{}))
	if !strings.Contains(raw, `"verified_image":"img:v2"`) || !strings.Contains(raw, `"last_managed_image":"img:v2"`) ||
		!strings.Contains(raw, `"verified_source":"external"`) || !strings.Contains(raw, `"verified_actor":"hive-lead"`) ||
		!strings.Contains(raw, `"verified_profile_saved":true`) || strings.Contains(raw, "hunter22") {
		t.Errorf("put = %s", raw)
	}
	got := decodeJSON[verifiedStateResponse](t, e.expect(http.StatusOK, http.MethodPut, base, "carol-tok", map[string]any{"image": "img:v1", "source": "rollout-adjutant"}))
	if got.VerifiedImage != "img:v1" || got.VerifiedSource != "rollout-adjutant" || got.VerifiedProfile != nil {
		t.Errorf("put = %+v", got)
	}
	got = decodeJSON[verifiedStateResponse](t, e.expect(http.StatusOK, http.MethodGet, base, "reader-tok", nil))
	if got.VerifiedImage != "img:v1" {
		t.Errorf("get = %+v", got)
	}
	raw = string(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/replacements", "reader-tok", nil))
	if !strings.Contains(raw, `"verified_state":{`) {
		t.Errorf("list lacks the verified state: %s", raw)
	}
}

func TestREST_RecoverAgent(t *testing.T) {
	e, u := newRecoveryEnv(t)
	ctx := context.Background()
	path := "/v1/agents/" + e.agentA.ID + "/recover"

	for _, tok := range []string{"agent-tok", "reader-tok"} {
		e.expect(http.StatusForbidden, http.MethodPost, path, tok, nil)
	}
	e.expect(http.StatusNotFound, http.MethodPost, "/v1/agents/nope/recover", "root-tok", nil)
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/agents/hive-lead/recover", "root-tok", nil)

	res := decodeJSON[recoveryResponse](t, e.expect(http.StatusOK, http.MethodPost, path, "lead-tok", nil))
	if res.Action != "skipped" || res.Reason != "no_verified_state" {
		t.Fatalf("without baseline = %+v", res)
	}
	if err := e.store.UpsertAgentVerifiedState(ctx, &domain.AgentVerifiedState{
		AgentID: e.agentA.ID, VerifiedImage: "img:v1", LastManagedImage: "img:v2", VerifiedProfileSaved: true, VerifiedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	u.reason = "sign_in"
	res = decodeJSON[recoveryResponse](t, e.expect(http.StatusOK, http.MethodPost, path, "lead-tok", nil))
	if res.Action != "skipped" || res.Reason != "ineligible_reason" || res.UnhealthyReason != "sign_in" {
		t.Fatalf("sign_in = %+v", res)
	}
	u.reason = "start_failed"
	res = decodeJSON[recoveryResponse](t, e.expect(http.StatusAccepted, http.MethodPost, path, "carol-tok", nil))
	if res.Action != "queued" || !res.RevertImage || res.RevertProfile || res.TargetImage != "img:v1" ||
		res.Replacement == nil || res.Replacement.Source != "recovery" || res.Replacement.Actor != "carol" {
		t.Fatalf("queued = %+v", res)
	}
	res = decodeJSON[recoveryResponse](t, e.expect(http.StatusOK, http.MethodPost, path, "lead-tok", nil))
	if res.Action != "skipped" || res.Reason != "replacement_in_progress" {
		t.Fatalf("again = %+v", res)
	}
}

func TestREST_RecoverDisabled(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	base := "/v1/agents/" + e.agentA.ID
	e.expect(http.StatusOK, http.MethodPut, base, "root-tok", map[string]any{"name": "a", "team_id": e.teamA.ID, "nexus_vm_id": "vm1"})
	e.expect(http.StatusServiceUnavailable, http.MethodPost, base+"/recover", "root-tok", nil)
	// Without Nexus, rollout tools still report the image they verified.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, base+"/verified-state", "root-tok", map[string]any{})
	e.expect(http.StatusOK, http.MethodPut, base+"/verified-state", "root-tok", map[string]any{"image": "img:v1"})
}
