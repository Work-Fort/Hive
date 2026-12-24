// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/Work-Fort/Hive/internal/rollout"
)

type replaceEnv struct {
	*dbPolicyEnv
	nexus        *stillVM
	svc          *replace.Service
	provisioning *ProvisioningService
}

// newReplaceEnv has agent-alpha with a VM, led by the configure-only
// hive-lead. Replacements are queued, but nothing works them off.
func newReplaceEnv(t *testing.T) *replaceEnv {
	t.Helper()
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	lead := &domain.Agent{ID: "hive-lead", Name: "hive-lead", TeamID: e.teamA.ID}
	if err := e.store.CreateAgent(ctx, lead); err != nil {
		t.Fatal(err)
	}
	e.agentA.LeadID, e.agentA.NexusVMID = lead.ID, "vm1"
	if err := e.store.UpdateAgent(ctx, e.agentA); err != nil {
		t.Fatal(err)
	}
	e.tokens["lead-tok"] = hiveauth.Identity{Subject: lead.ID, Username: lead.ID, AuthMethod: "mtls"}
	e.grant(lead.ID, "self", "agent:configure")
	e.grant("rita", "*", "agent:read")
	e.grant("carol", e.teamA.Name, "agent:manage")

	health := NewHealthService()
	prov := NewProvisioningService(e.store, health, 10)
	vms := &stillVM{vm: nexus.VM{ID: "vm1", State: nexus.StateRunning, Env: map[string]string{replace.AgentNameEnv: e.agentA.ID}}}
	svc := replace.New(replace.Config{
		Store: e.store, VMs: vms, Resolve: prov.Profiles().Resolve, Timing: replace.DefaultTiming(),
		NewID: func() string { return NewID("rp") },
	})
	prov.Profiles().OnRestart(ReplaceOnRestart(e.store, svc))
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: health, Store: e.store, Provisioning: prov, Replacements: svc,
	})
	return &replaceEnv{dbPolicyEnv: e, nexus: vms, svc: svc, provisioning: prov}
}

func TestREST_ReplaceAgent(t *testing.T) {
	e := newReplaceEnv(t)
	base := "/v1/agents/" + e.agentA.ID

	e.expect(http.StatusForbidden, http.MethodPost, base+"/replace", "agent-tok", nil)
	e.expect(http.StatusForbidden, http.MethodPost, base+"/replace", "reader-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, base+"/replacements", "agent-tok", nil)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents/nope/replace", "agent-tok", nil)
	e.expect(http.StatusNotFound, http.MethodPost, "/v1/agents/nope/replace", "root-tok", nil)
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/agents/hive-lead/replace", "root-tok", nil)

	first := decodeJSON[replacementResponse](t, e.expect(http.StatusAccepted, http.MethodPost, base+"/replace", "lead-tok", nil))
	if first.State != "pending" || first.NexusVMID != "vm1" || first.Actor != "hive-lead" || first.Source != "manual" {
		t.Errorf("replacement = %+v", first)
	}
	again := decodeJSON[replacementResponse](t, e.expect(http.StatusAccepted, http.MethodPost, base+"/replace", "root-tok", nil))
	if again.ID != first.ID {
		t.Errorf("pending replacement was not reused: %+v", again)
	}

	// The previous environment never leaves the store.
	ctx := context.Background()
	open, err := e.store.ListOpenReplacements(ctx)
	if err != nil || len(open) != 1 {
		t.Fatalf("open = %v, %v", open, err)
	}
	secret := "hunter22"
	open[0].State, open[0].PrevEnv = domain.ReplacementUpdating, map[string]*string{"SECRET_KEY": &secret}
	if err := e.store.UpdateAgentReplacement(ctx, open[0]); err != nil {
		t.Fatal(err)
	}
	raw := string(e.expect(http.StatusOK, http.MethodGet, base+"/replacements", "reader-tok", nil))
	if !strings.Contains(raw, `"available":true`) || !strings.Contains(raw, `"state":"updating"`) ||
		strings.Contains(raw, "hunter22") || strings.Contains(raw, "SECRET_KEY") || strings.Contains(raw, "prev_env") {
		t.Errorf("list = %s", raw)
	}
	raw = string(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/hive-lead/replacements", "reader-tok", nil))
	if !strings.Contains(raw, `"available":false`) || !strings.Contains(raw, `"replacements":[]`) {
		t.Errorf("list without VM = %s", raw)
	}
}

func TestREST_ReplaceDisabled(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	base := "/v1/agents/" + e.agentA.ID
	e.expect(http.StatusOK, http.MethodPut, base, "root-tok", map[string]any{"name": "a", "team_id": e.teamA.ID, "nexus_vm_id": "vm1"})
	e.expect(http.StatusServiceUnavailable, http.MethodPost, base+"/replace", "root-tok", nil)
	raw := string(e.expect(http.StatusOK, http.MethodGet, base+"/replacements", "root-tok", nil))
	if !strings.Contains(raw, `"available":false`) {
		t.Errorf("list = %s", raw)
	}
	// Rollout tools can still lock the agent.
	e.expect(http.StatusOK, http.MethodPost, base+"/replacement-lock", "root-tok", map[string]any{})
}

func TestREST_ApplyImmediatelyQueuesReplacement(t *testing.T) {
	e := newReplaceEnv(t)
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "work", "kind": "claude-acp", "credential_ref": "work"})
	open := func() []*domain.AgentReplacement {
		t.Helper()
		list, err := e.store.ListOpenReplacements(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	put := func(path, tok, model string, now bool) {
		t.Helper()
		e.expect(http.StatusOK, http.MethodPut, path, tok, map[string]any{"account": "work", "model": model, "apply_immediately": now})
	}
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	put(own, "lead-tok", "m1", false)
	if n := len(open()); n != 0 {
		t.Fatalf("%d replacements without apply_immediately", n)
	}
	put(own, "lead-tok", "m2", true)
	list := open()
	if len(list) != 1 || list[0].TargetRevision != 2 || list[0].Source != "profile" || list[0].Actor != "hive-lead" {
		t.Fatalf("open = %+v", list)
	}
	// A newer change reuses the pending one, which reads the target revision
	// when it starts.
	put(own, "lead-tok", "m3", true)
	if again := open(); len(again) != 1 || again[0].ID != list[0].ID {
		t.Fatalf("%d open replacements, want the pending one", len(again))
	}
	// Agents without a VM are skipped, not an error.
	put("/v1/agents/hive-lead/profile", "root-tok", "m1", true)
	if n := len(open()); n != 1 {
		t.Errorf("%d open replacements", n)
	}
}

func TestREST_ReplacementLock(t *testing.T) {
	e := newReplaceEnv(t)
	path := "/v1/agents/" + e.agentA.ID + "/replacement-lock"
	e.expect(http.StatusForbidden, http.MethodPost, path, "reader-tok", map[string]any{})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, path, "lead-tok", map[string]any{"ttl_seconds": 5})

	l := decodeJSON[replacementLockResponse](t, e.expect(http.StatusOK, http.MethodPost, path, "lead-tok",
		map[string]any{"holder": "rollout-7", "reason": "image rollout", "ttl_seconds": 60}))
	if l.Holder != "hive-lead/rollout-7" || time.Until(l.ExpiresAt) > time.Minute || time.Until(l.ExpiresAt) < 30*time.Second {
		t.Errorf("lock = %+v", l)
	}
	renewed := decodeJSON[replacementLockResponse](t, e.expect(http.StatusOK, http.MethodPost, path, "lead-tok",
		map[string]any{"holder": "rollout-7", "ttl_seconds": 600}))
	if !renewed.ExpiresAt.After(l.ExpiresAt) {
		t.Errorf("renewed = %+v", renewed)
	}

	// Everyone else learns who holds it and until when.
	conflict := decodeJSON[struct {
		Status    int       `json:"status"`
		Detail    string    `json:"detail"`
		Holder    string    `json:"holder"`
		ExpiresAt time.Time `json:"expires_at"`
	}](t, e.expect(http.StatusConflict, http.MethodPost, path, "root-tok", map[string]any{"holder": "rollout-7"}))
	if conflict.Status != 409 || conflict.Detail == "" || conflict.Holder != renewed.Holder || !conflict.ExpiresAt.Equal(renewed.ExpiresAt) {
		t.Errorf("conflict = %+v", conflict)
	}
	if raw := string(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/replacements", "reader-tok", nil)); !strings.Contains(raw, `"holder":"hive-lead/rollout-7"`) {
		t.Errorf("list = %s", raw)
	}

	e.expect(http.StatusConflict, http.MethodDelete, path, "carol-tok", nil)
	e.expect(http.StatusConflict, http.MethodDelete, path+"?holder=other", "lead-tok", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, path+"?holder=rollout-7", "lead-tok", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, path+"?holder=rollout-7", "lead-tok", nil)

	// Force needs agent:manage.
	e.expect(http.StatusOK, http.MethodPost, path, "root-tok", map[string]any{})
	e.expect(http.StatusForbidden, http.MethodDelete, path+"?force=true", "lead-tok", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, path+"?force=true", "carol-tok", nil)
	e.expect(http.StatusOK, http.MethodPost, path, "lead-tok", map[string]any{})
}

func TestREST_NexusVMID(t *testing.T) {
	e := newReplaceEnv(t)
	path := "/v1/agents/" + e.agentA.ID
	body := func(vm string) map[string]any {
		return map[string]any{"name": "agent-alpha", "team_id": e.teamA.ID, "nexus_vm_id": vm}
	}
	get := func() string {
		return decodeJSON[agentDetailResponse](t, e.expect(http.StatusOK, http.MethodGet, path, "root-tok", nil)).NexusVMID
	}
	// carol manages team-a only, which is not enough to pick a VM.
	e.expect(http.StatusForbidden, http.MethodPut, path, "carol-tok", body("vm9"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/agents", "carol-tok",
		map[string]any{"id": "x", "name": "x", "team_id": e.teamA.ID, "nexus_vm_id": "vm9"})
	e.expect(http.StatusOK, http.MethodPut, path, "carol-tok", body("vm1"))
	if got := get(); got != "vm1" {
		t.Errorf("nexus_vm_id = %q", got)
	}
	// An update without the field keeps the mapping.
	e.expect(http.StatusOK, http.MethodPut, path, "root-tok", map[string]any{"name": "agent-alpha", "team_id": e.teamA.ID})
	if got := get(); got != "vm1" {
		t.Errorf("nexus_vm_id = %q after an unrelated update", got)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, "root-tok", body("../vm"))
	e.expect(http.StatusConflict, http.MethodPut, "/v1/agents/hive-lead", "root-tok", body("vm1"))
	e.expect(http.StatusOK, http.MethodPut, path, "root-tok", body(""))
	if got := get(); got != "" {
		t.Errorf("nexus_vm_id = %q after clearing", got)
	}
}

// bootFailVM is a Nexus VM whose agent drains at once and fails to start with
// whatever profile it gets, like a credential folder that is not mounted.
type bootFailVM struct {
	vm      nexus.VM
	drain   string
	rev     int64
	bootErr string
	calls   []string
}

func (f *bootFailVM) GetVM(_ context.Context, id string) (*nexus.VM, error) {
	if id != f.vm.ID {
		return nil, nexus.ErrVMNotFound
	}
	vm := f.vm
	return &vm, nil
}

func (f *bootFailVM) Drain(context.Context, string) error {
	f.calls = append(f.calls, "drain")
	f.drain = "drained"
	return nil
}

func (f *bootFailVM) CancelDrain(context.Context, string) error {
	f.drain = "running"
	return nil
}

func (f *bootFailVM) DrainStatus(context.Context, string) (*nexus.DrainStatus, error) {
	ready, rev := f.bootErr == "", uint32(f.rev)
	// Hive's own preflight passes: the credentials look mounted.
	return &nexus.DrainStatus{State: f.drain, Ready: &ready, ProfileRevision: &rev, Error: f.bootErr,
		AuthRefs: []string{"work", "gemini"}}, nil
}

func (f *bootFailVM) Stop(context.Context, string, int) error {
	f.calls = append(f.calls, "stop")
	f.vm.State, f.vm.ExitReason = "stopped", "stopped"
	return nil
}

func (f *bootFailVM) Start(context.Context, string) error {
	f.calls = append(f.calls, "start")
	f.vm.State, f.vm.ExitReason, f.drain = nexus.StateRunning, "", "running"
	f.bootErr = `credential_ref "gemini": folder is not mounted`
	return nil
}

func (f *bootFailVM) ResizeVM(_ context.Context, _ string, cores, memoryGiB int) error {
	f.calls = append(f.calls, fmt.Sprintf("resize %d %d", cores, memoryGiB))
	return nil
}

func (f *bootFailVM) SetImage(_ context.Context, _, image string, _ nexus.SetImageOptions) error {
	f.calls = append(f.calls, "image "+image)
	f.vm.Image = image
	return nil
}

func (f *bootFailVM) PatchEnv(context.Context, string, map[string]string, []string) error {
	f.calls = append(f.calls, "env")
	return nil
}

func (f *bootFailVM) HasImage(context.Context, string, string) (bool, error) { return true, nil }

func (f *bootFailVM) PatchShares(context.Context, string, []string, []string) error {
	return nexus.ErrSharesUnsupported
}

func (f *bootFailVM) CheckPatchShares(context.Context, string, string) error {
	return nexus.ErrSharesUnsupported
}

// newBootFailEnv has agent-alpha on a VM that cannot boot, the accounts openai
// and agy-gemini, and a replacement service that restores profiles.
func newBootFailEnv(t *testing.T) (*dbPolicyEnv, *replace.Service, *ProvisioningService) {
	t.Helper()
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	e.agentA.NexusVMID = "vm1"
	if err := e.store.UpdateAgent(ctx, e.agentA); err != nil {
		t.Fatal(err)
	}
	health := NewHealthService()
	prov := NewProvisioningService(e.store, health, 10)
	vms := &bootFailVM{vm: nexus.VM{ID: "vm1", NodeID: "node-1", State: nexus.StateRunning, Image: "localhost/adjutant-openai:v1",
		Env: map[string]string{replace.AgentNameEnv: e.agentA.ID}}, drain: "running"}
	timing := replace.Timing{Interval: time.Hour, DrainPoll: time.Millisecond, DrainTimeout: time.Second,
		VerifyPoll: time.Millisecond, VerifyTimeout: time.Second, Retry: time.Millisecond, LockTTL: time.Minute}
	svc := replace.New(replace.Config{
		Store: e.store, VMs: vms, Resolve: prov.Profiles().Resolve, RestoreProfile: prov.Profiles().RestoreAgentProfile,
		Timing: timing, NewID: func() string { return NewID("rp") },
	})
	prov.Profiles().OnRestart(ReplaceOnRestart(e.store, svc))
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: health, Store: e.store, Provisioning: prov, Replacements: svc,
	})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "openai", "kind": "claude-acp", "credential_ref": "work"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "agy-gemini", "kind": "agy-acp", "credential_ref": "gemini"})
	return e, svc, prov
}

// A profile saved with apply_immediately whose agent then fails to boot is
// rolled back together with the VM: the agent gets its previous own profile
// (or none) back, and its revision moves on once.
func TestREST_FailedReplacementRestoresProfile(t *testing.T) {
	for name, hadOwn := range map[string]bool{"own profile": true, "no own profile": false} {
		t.Run(name, func(t *testing.T) {
			e, svc, _ := newBootFailEnv(t)
			ctx := context.Background()
			own := "/v1/agents/" + e.agentA.ID + "/profile"
			if hadOwn {
				e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "openai", "model": "m1"})
			}
			before, err := e.store.GetProfileRevision(ctx, e.agentA.ID)
			if err != nil {
				t.Fatal(err)
			}
			svc.VMs.(*bootFailVM).rev = before.ProfileRevision

			e.expect(http.StatusOK, http.MethodPut, own, "root-tok",
				map[string]any{"account": "agy-gemini", "model": "gemini-pro", "apply_immediately": true})
			open, err := e.store.ListOpenReplacements(ctx)
			if err != nil || len(open) != 1 {
				t.Fatalf("open = %v, %v", open, err)
			}
			if !open[0].PrevProfileSaved || (open[0].PrevProfile != nil) != hadOwn ||
				(hadOwn && (open[0].PrevProfile.Account != "openai" || open[0].PrevProfile.Model != "m1")) {
				t.Fatalf("previous profile = %v saved=%t", open[0].PrevProfile, open[0].PrevProfileSaved)
			}
			raw := string(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/replacements", "root-tok", nil))
			if strings.Contains(raw, "prev_profile") || strings.Contains(raw, "PrevProfile") {
				t.Errorf("list exposes the previous profile: %s", raw)
			}

			svc.RunPending(ctx)
			list, err := e.store.ListAgentReplacements(ctx, e.agentA.ID, 1)
			if err != nil || len(list) != 1 {
				t.Fatalf("replacements = %v, %v", list, err)
			}
			if r := list[0]; r.State != domain.ReplacementFailed || !strings.Contains(r.Error, "not mounted") {
				t.Fatalf("replacement = %s %q", r.State, r.Error)
			}
			ap, err := e.store.GetAgentProfile(ctx, e.agentA.ID)
			switch {
			case hadOwn && (err != nil || ap.Account != "openai" || ap.Model != "m1"):
				t.Errorf("profile after rollback = %+v, %v", ap, err)
			case !hadOwn && !errors.Is(err, domain.ErrNotFound):
				t.Errorf("profile after rollback = %+v, %v, want none", ap, err)
			}
			after, err := e.store.GetProfileRevision(ctx, e.agentA.ID)
			if err != nil {
				t.Fatal(err)
			}
			// One bump for the save, one for the restore.
			if after.ProfileRevision != before.ProfileRevision+2 {
				t.Errorf("revision %d -> %d, want +2", before.ProfileRevision, after.ProfileRevision)
			}
			// Running it again changes nothing.
			svc.RunPending(ctx)
			if again, _ := e.store.GetProfileRevision(ctx, e.agentA.ID); again.ProfileRevision != after.ProfileRevision {
				t.Errorf("revision moved again to %d", again.ProfileRevision)
			}
		})
	}
}

// An account rollout's replacement that fails to boot: the rollout's hook and
// the replacement restore the same profile, and the rollout restores it once
// more when it marks the agent failed. The revision moves once.
func TestRolloutRollbackRestoresProfileOnce(t *testing.T) {
	e, svc, prov := newBootFailEnv(t)
	ctx := context.Background()
	rollouts := NewRollouts(e.store, prov.Profiles(), svc, nil)
	svc.OnRollBack(rollouts.RolledBack)
	if _, err := e.store.AddDiscoveredModels(ctx, "agy-gemini", []domain.DiscoveredModel{{ModelID: "gemini-pro"}}, 100); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+e.agentA.ID+"/profile", "root-tok", map[string]any{"account": "openai", "model": "m1"})
	before, err := e.store.GetProfileRevision(ctx, e.agentA.ID)
	if err != nil {
		t.Fatal(err)
	}
	svc.VMs.(*bootFailVM).rev = before.ProfileRevision
	if _, _, err := rollouts.Create(ctx, rollout.Request{AgentIDs: []string{e.agentA.ID}, Account: "agy-gemini", Model: "gemini-pro", Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := rollouts.Step(ctx); err != nil {
		t.Fatal(err)
	}
	open, err := e.store.ListOpenReplacements(ctx)
	if err != nil || len(open) != 1 || !open[0].PrevProfileSaved || open[0].PrevProfile == nil || open[0].PrevProfile.Account != "openai" {
		t.Fatalf("open = %+v, %v", open, err)
	}

	svc.RunPending(ctx)
	for busy := true; busy; {
		if busy, err = rollouts.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	r, err := rollouts.Get(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Agents[0].Status != domain.RolloutAgentFailed || !strings.Contains(r.Agents[0].Reason, "not mounted") {
		t.Errorf("rollout agent = %s %q", r.Agents[0].Status, r.Agents[0].Reason)
	}
	if ap, err := e.store.GetAgentProfile(ctx, e.agentA.ID); err != nil || ap.Account != "openai" || ap.Model != "m1" {
		t.Errorf("profile = %+v, %v", ap, err)
	}
	after, err := e.store.GetProfileRevision(ctx, e.agentA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.ProfileRevision != before.ProfileRevision+2 {
		t.Errorf("revision %d -> %d, want +2 (switch and one restore)", before.ProfileRevision, after.ProfileRevision)
	}
}
