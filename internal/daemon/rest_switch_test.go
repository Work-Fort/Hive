// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/replace"
)

// stillVM is a Nexus whose only VM never changes.
type stillVM struct {
	replace.VMs
	vm nexus.VM
}

func (s *stillVM) GetVM(_ context.Context, id string) (*nexus.VM, error) {
	if id != s.vm.ID {
		return nil, nexus.ErrVMNotFound
	}
	vm := s.vm
	return &vm, nil
}

// DrainStatus reports an Adjutant without a profile revision, with the
// credential of the account "work" mounted.
func (s *stillVM) DrainStatus(_ context.Context, id string) (*nexus.DrainStatus, error) {
	if id != s.vm.ID {
		return nil, nexus.ErrVMNotFound
	}
	return &nexus.DrainStatus{State: "running", AuthRefs: []string{"work"}}, nil
}

func TestREST_SwitchAgent(t *testing.T) {
	e := newReplaceEnv(t)
	base := "/v1/agents/" + e.agentA.ID
	path := base + "/switch"
	off, on := map[string]any{"enabled": false}, map[string]any{"enabled": true}

	// The same rights as for a replacement.
	for _, tok := range []string{"agent-tok", "reader-tok"} {
		e.expect(http.StatusForbidden, http.MethodPut, path, tok, off)
	}
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/agents/nope/switch", "agent-tok", off)
	e.expect(http.StatusNotFound, http.MethodPut, "/v1/agents/nope/switch", "root-tok", off)
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/agents/hive-lead/switch", "root-tok", off)
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, "root-tok", map[string]any{})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, "root-tok", map[string]any{"enabled": true, "now": true})

	// Refused at once, with the reason and without environment values.
	e.nexus.vm.Env["SECRET_KEY"] = "hunter22"
	e.nexus.vm.StoppedTTLSec = 60
	if raw := string(e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, "lead-tok", off)); !strings.Contains(raw, "do-not-reap") || strings.Contains(raw, "hunter22") {
		t.Errorf("refusal = %s", raw)
	}
	e.nexus.vm.StoppedTTLSec = 0

	if raw := string(e.expect(http.StatusOK, http.MethodGet, base, "reader-tok", nil)); !strings.Contains(raw, `"Switch":{"enabled":true,"step":"on"}`) {
		t.Errorf("agent = %s", raw)
	}
	got := decodeJSON[agentResponse](t, e.expect(http.StatusAccepted, http.MethodPut, path, "lead-tok", off)).Switch
	if got.Enabled || got.Step != "queued" || got.Now || got.ChangedBy != "hive-lead" || got.ChangedAt == nil {
		t.Errorf("switch = %+v", got)
	}
	got = decodeJSON[agentResponse](t, e.expect(http.StatusAccepted, http.MethodPut, path, "carol-tok", map[string]any{"enabled": false, "now": true})).Switch
	if got.Step != "queued" || !got.Now || got.ChangedBy != "carol" {
		t.Errorf("stop now = %+v", got)
	}

	// Everyone who may read agents sees it, in the list too.
	for _, url := range []string{base, "/v1/agents", "/v1/agents?assigned=false"} {
		if raw := string(e.expect(http.StatusOK, http.MethodGet, url, "reader-tok", nil)); !strings.Contains(raw, `"Switch":{"enabled":false,"step":"queued","now":true,"changed_by":"carol"`) {
			t.Errorf("%s = %s", url, raw)
		}
	}

	// Nothing that starts the VM is queued.
	e.expect(http.StatusConflict, http.MethodPost, base+"/replace", "root-tok", nil)
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok", map[string]any{"name": "work", "kind": "claude-acp", "credential_ref": "work"})
	e.expect(http.StatusOK, http.MethodPut, base+"/profile", "root-tok", map[string]any{"account": "work", "model": "m1", "apply_immediately": true})
	if open, err := e.store.ListOpenReplacements(context.Background()); err != nil || len(open) != 0 {
		t.Errorf("open replacements = %v, %v", open, err)
	}
	e.expect(http.StatusConflict, http.MethodDelete, base, "root-tok", nil)

	// Its VM must not change meanwhile; other fields may.
	update := map[string]any{"name": e.agentA.Name, "team_id": e.agentA.TeamID}
	e.expect(http.StatusOK, http.MethodPut, base, "root-tok", update)
	for _, id := range []string{"", "other-vm"} {
		update["nexus_vm_id"] = id
		e.expect(http.StatusConflict, http.MethodPut, base, "root-tok", update)
	}

	got = decodeJSON[agentResponse](t, e.expect(http.StatusAccepted, http.MethodPut, path, "lead-tok", on)).Switch
	if !got.Enabled || got.Step != string(domain.SwitchResuming) || got.Now {
		t.Errorf("back on = %+v", got)
	}
}

func TestREST_SwitchWithoutNexus(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	base := "/v1/agents/" + e.agentA.ID
	e.expect(http.StatusOK, http.MethodPut, base, "root-tok", map[string]any{"name": "a", "team_id": e.teamA.ID, "nexus_vm_id": "vm1"})
	e.expect(http.StatusServiceUnavailable, http.MethodPut, base+"/switch", "root-tok", map[string]any{"enabled": false})
}
