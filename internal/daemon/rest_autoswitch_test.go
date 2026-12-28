// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

type autoSwitchListResp struct {
	Agents []autoSwitchAgentResponse `json:"agents"`
}

func TestREST_AutoSwitchSetting(t *testing.T) {
	e, _ := newPreflightEnv(t)
	ctx := context.Background()
	if _, err := e.store.AddDiscoveredModels(ctx, "agy", []domain.DiscoveredModel{{ModelID: "gemini-pro"}}, 100); err != nil {
		t.Fatal(err)
	}
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	base := map[string]any{"account": "agy", "model": "gemini-pro"}
	with := func(as any) map[string]any {
		b := map[string]any{"auto_switch": as}
		for k, v := range base {
			b[k] = v
		}
		return b
	}
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", base)

	// Validation.
	for name, as := range map[string]any{
		"unknown account":   map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "nope"}}},
		"duplicate":         map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "agy"}, {"account": "agy"}}},
		"model not offered": map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "agy", "model": "other"}}},
		"enabled but empty": map[string]any{"enabled": true},
		"bad slug":          map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "Not A Slug"}}},
	} {
		if raw := e.expect(http.StatusUnprocessableEntity, http.MethodPut, own, "root-tok", with(as)); len(raw) == 0 {
			t.Errorf("%s: empty body", name)
		}
	}
	// A team default never has it.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", "root-tok", map[string]any{
		"account": "agy", "model": "gemini-pro", "auto_switch": map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "claude"}}},
	})

	// Saving it changes nothing the runner applies.
	before, err := e.store.GetProfileRevision(ctx, e.agentA.ID)
	if err != nil {
		t.Fatal(err)
	}
	on := map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "claude", "model": "m"}, {"account": "agy", "model": "gemini-pro"}}}
	got := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", with(on)))
	if got.Profile == nil || got.Profile.AutoSwitch == nil || !got.Profile.AutoSwitch.Enabled || len(got.Profile.AutoSwitch.Accounts) != 2 {
		t.Fatalf("profile = %+v", got.Profile)
	}
	after, _ := e.store.GetProfileRevision(ctx, e.agentA.ID)
	if *after != *before || e.openReplacements() != 0 {
		t.Errorf("revision %+v -> %+v, %d replacements", before, after, e.openReplacements())
	}
	if got.Effective.ProfileRevision != before.ProfileRevision || got.Effective.RestartRequestedRevision != before.RestartRequestedRevision {
		t.Errorf("effective = %+v", got.Effective)
	}

	// Omitted: stays. Off: kept as disabled. A normal change still bumps.
	got = decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", base))
	if got.Profile.AutoSwitch == nil || !got.Profile.AutoSwitch.Enabled {
		t.Errorf("omitted cleared it: %+v", got.Profile)
	}
	got = decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", with(map[string]any{"enabled": false, "accounts": on["accounts"]})))
	if got.Profile.AutoSwitch == nil || got.Profile.AutoSwitch.Enabled {
		t.Errorf("off = %+v", got.Profile.AutoSwitch)
	}
	g := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "gemini-pro", "settings": map[string]any{"temperature": 0.5}}))
	if g.Effective.ProfileRevision <= before.ProfileRevision {
		t.Errorf("a real change did not bump: %+v", g.Effective)
	}
	// A save of only the setting after that stays quiet again.
	rev := g.Effective.ProfileRevision
	g = decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{
		"account": "agy", "model": "gemini-pro", "settings": map[string]any{"temperature": 0.5}, "auto_switch": on}))
	if g.Effective.ProfileRevision != rev {
		t.Errorf("setting-only save bumped: %d -> %d", rev, g.Effective.ProfileRevision)
	}
	if g.AutoSwitchOffList || hasOffListWarning(g.Warnings) {
		t.Errorf("agy is listed: off_list = %v, warnings = %v", g.AutoSwitchOffList, g.Warnings)
	}

	// Moved by hand to an account outside the list: the save warns, and says how out.
	onlyClaude := map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "claude", "model": "m"}}}
	g = decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", with(onlyClaude)))
	if !g.AutoSwitchOffList || !hasOffListWarning(g.Warnings) {
		t.Fatalf("off the list: off_list = %v, warnings = %v", g.AutoSwitchOffList, g.Warnings)
	}
	if w := strings.Join(g.Warnings, " "); !strings.Contains(w, "--auto-switch off") || !strings.Contains(w, "--auto-switch-account agy") {
		t.Errorf("warning names no way out: %s", w)
	}
	// A read shows the flag too, but warnings stay for saves.
	got = decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodGet, own, "root-tok", nil))
	if !got.AutoSwitchOffList || hasOffListWarning(got.Warnings) {
		t.Errorf("get: off_list = %v, warnings = %v", got.AutoSwitchOffList, got.Warnings)
	}
	// Turned off: no warning.
	g = decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", with(map[string]any{"enabled": false, "accounts": onlyClaude["accounts"]})))
	if g.AutoSwitchOffList || hasOffListWarning(g.Warnings) {
		t.Errorf("off: off_list = %v, warnings = %v", g.AutoSwitchOffList, g.Warnings)
	}
}

// An agent that follows its team default keeps following it, and neither its
// revision nor its VM changes, when only auto switch is saved on it.
func TestREST_AutoSwitchSettingInherited(t *testing.T) {
	e, _ := newPreflightEnv(t)
	ctx := context.Background()
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", "root-tok", map[string]any{"account": "agy", "model": "gemini-pro"})
	e.expect(http.StatusOK, http.MethodGet, own, "root-tok", nil)
	before, err := e.store.GetProfileRevision(ctx, e.agentA.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		got := decodeJSON[agentProfileResponse](t, e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{
			"settings": map[string]any{}, "apply_immediately": false,
			"auto_switch": map[string]any{"enabled": enabled, "accounts": []map[string]any{{"account": "agy"}}},
		}))
		if got.Profile == nil || got.Profile.AutoSwitch == nil || got.Profile.AutoSwitch.Enabled != enabled {
			t.Fatalf("enabled %v: profile = %+v", enabled, got.Profile)
		}
		if got.Profile.Account != "" || got.Profile.Model != "" || got.Effective == nil || got.Effective.Account != "agy" {
			t.Errorf("enabled %v: no longer inherits: own = %+v, effective = %+v", enabled, got.Profile, got.Effective)
		}
		after, err := e.store.GetProfileRevision(ctx, e.agentA.ID)
		if err != nil {
			t.Fatal(err)
		}
		if *after != *before || e.openReplacements() != 0 {
			t.Errorf("enabled %v: revision %+v -> %+v, %d replacements", enabled, before, after, e.openReplacements())
		}
	}
}

func hasOffListWarning(ws []string) bool {
	for _, w := range ws {
		if strings.Contains(w, "not in the auto switch list") {
			return true
		}
	}
	return false
}

func TestREST_AutoSwitchCalls(t *testing.T) {
	e, vms := newPreflightEnv(t)
	ctx := context.Background()
	if _, err := e.store.AddDiscoveredModels(ctx, "agy", []domain.DiscoveredModel{{ModelID: "gemini-pro"}}, 100); err != nil {
		t.Fatal(err)
	}
	e.grant(e.opsName, e.teamA.Name, "agent:auto-switch")
	flow := "ops-tok"
	const list, start = "/v1/auto-switch/agents", "/v1/auto-switch"
	for _, id := range []string{e.agentA.ID, "hive-lead"} {
		e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+id+"/profile", "root-tok", map[string]any{"account": "agy", "model": "gemini-pro"})
	}
	as := map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "claude", "model": "m"}, {"account": "agy"}}}
	// An agent that stays on another account is the fallback the rollout wants.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+e.opsName+"/profile", "root-tok", map[string]any{"account": "agy", "model": "gemini-pro"})
	setOn := func(id string) {
		e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+id+"/profile", "root-tok",
			map[string]any{"account": "agy", "model": "gemini-pro", "auto_switch": as})
	}

	// Permission.
	e.expect(http.StatusForbidden, http.MethodGet, list, "agent-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, list, "reader-tok", nil)
	e.expect(http.StatusForbidden, http.MethodPost, start, "agent-tok", map[string]any{"account": "claude", "agents": []string{"hive-lead"}})

	// Nobody opted in yet.
	if l := decodeJSON[autoSwitchListResp](t, e.expect(http.StatusOK, http.MethodGet, list, flow, nil)); len(l.Agents) != 0 {
		t.Errorf("list = %+v", l)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, start, flow, map[string]any{"account": "claude", "agents": []string{"hive-lead"}})
	if r, _ := e.store.GetActiveAccountRollout(ctx); r != nil {
		t.Fatalf("a rollout started: %+v", r)
	}

	setOn("hive-lead")
	l := decodeJSON[autoSwitchListResp](t, e.expect(http.StatusOK, http.MethodGet, list, flow, nil))
	if len(l.Agents) != 1 || l.Agents[0].ID != "hive-lead" || l.Agents[0].Switching || len(l.Agents[0].Accounts) != 2 || l.Agents[0].OffList {
		t.Fatalf("list = %+v", l)
	}
	// The wire carries off_list even when false, so Flow reads it explicitly.
	if raw := string(e.expect(http.StatusOK, http.MethodGet, list, flow, nil)); !strings.Contains(raw, `"off_list":false`) {
		t.Errorf("off_list missing: %s", raw)
	}
	// Moved by hand outside its list: flagged, so Flow leaves it there.
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/hive-lead/profile", "root-tok",
		map[string]any{"account": "agy", "model": "gemini-pro", "auto_switch": map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "claude", "model": "m"}}}})
	l = decodeJSON[autoSwitchListResp](t, e.expect(http.StatusOK, http.MethodGet, list, flow, nil))
	if len(l.Agents) != 1 || !l.Agents[0].OffList {
		t.Fatalf("off the list: %+v", l)
	}
	setOn("hive-lead")
	// hive-lead has no VM of its own: the credential is not checked. The
	// account claude needs a mounted login for an agent with a VM.
	setOn(e.agentA.ID)
	find := func(l autoSwitchListResp, id string) autoSwitchAgentResponse {
		for _, a := range l.Agents {
			if a.ID == id {
				return a
			}
		}
		t.Fatalf("%s not listed in %+v", id, l)
		return autoSwitchAgentResponse{}
	}
	raw := e.expect(http.StatusOK, http.MethodGet, list, flow, nil)
	// The wire carries usable even when false: Flow reads a missing usable
	// as usable (Proto AutoSwitchTarget.usable is optional).
	if !strings.Contains(string(raw), `"usable":false`) {
		t.Errorf("usable false missing: %s", raw)
	}
	l = decodeJSON[autoSwitchListResp](t, raw)
	a := find(l, e.agentA.ID)
	if a.Account != "agy" || a.Model != "gemini-pro" || a.Accounts[0].Usable || !strings.Contains(a.Accounts[0].Reason, "/run/workfort-auth/work") || !a.Accounts[1].Usable {
		t.Errorf("unmounted credential: %+v", a)
	}
	if h := find(l, "hive-lead"); !h.Accounts[0].Usable {
		t.Errorf("hive-lead = %+v", h)
	}
	// Mounting it changes the VM (its shares), so the list reads the
	// status again instead of its cached mounted refs.
	vms.st.AuthRefs = []string{"work"}
	vms.vm.Shares = []string{"auth/work"}
	l = decodeJSON[autoSwitchListResp](t, e.expect(http.StatusOK, http.MethodGet, list, flow, nil))
	if a := find(l, e.agentA.ID); !a.Accounts[0].Usable || a.Accounts[0].Reason != "" {
		t.Errorf("mounted credential: %+v", a)
	}

	// 422: an account or model the agent does not list, an agent without the setting.
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, start, flow, map[string]any{"account": "copilot", "agents": []string{"hive-lead"}})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, start, flow, map[string]any{"account": "claude", "model": "other", "agents": []string{"hive-lead"}})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, start, flow, map[string]any{"account": "claude", "agents": []string{"hive-lead", e.opsName}})
	e.expect(http.StatusNotFound, http.MethodPost, start, flow, map[string]any{"account": "claude", "agents": []string{"nope"}})
	// The permission covers the team of every agent only with the grant.
	e.expect(http.StatusForbidden, http.MethodPost, start, "lead-tok", map[string]any{"account": "claude", "agents": []string{"hive-lead"}})

	// Start one rollout with exactly those agents.
	res := decodeJSON[struct {
		ID string `json:"id"`
	}](t, e.expect(http.StatusCreated, http.MethodPost, start, flow, map[string]any{"account": "claude", "model": "m", "agents": []string{"hive-lead", e.agentA.ID}}))
	if res.ID == "" {
		t.Fatalf("start = %+v", res)
	}
	r := decodeJSON[rolloutResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/account-rollouts/"+res.ID, "root-tok", nil))
	if r.Scope != "auto" || r.Account != "claude" || r.Model != "m" || r.Actor != e.opsName || len(r.Agents) != 2 {
		t.Errorf("rollout = %+v", r)
	}
	// Flow reads the auto rollout, and only that: nothing else about rollouts.
	rpath := "/v1/account-rollouts/" + res.ID
	e.expect(http.StatusOK, http.MethodGet, rpath, flow, nil)
	for _, sub := range []string{"/pause", "/resume", "/cancel", "/skip/hive-lead"} {
		e.expect(http.StatusForbidden, http.MethodPost, rpath+sub, flow, nil)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/account-rollouts", flow, nil)
	e.expect(http.StatusForbidden, http.MethodGet, rpath, "agent-tok", nil)
	if l := decodeJSON[autoSwitchListResp](t, e.expect(http.StatusOK, http.MethodGet, list, flow, nil)); !find(l, "hive-lead").Switching {
		t.Errorf("rollout_active not set: %+v", l)
	}
	// One at a time.
	e.expect(http.StatusConflict, http.MethodPost, start, flow, map[string]any{"account": "agy", "agents": []string{"hive-lead"}})
}
