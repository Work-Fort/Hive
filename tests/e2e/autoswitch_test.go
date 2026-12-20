// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
)

func TestAutoSwitch_SettingAndCalls(t *testing.T) {
	h := newHarness(t)
	c := h.Client
	tok := h.SignJWT("00000000-0000-0000-0000-000000000000", "e2e-admin", "E2E Admin", []string{"admin"})

	team, err := c.CreateTeam(ctx(), "workfort")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"agt_dev", "agt_other", "agt_fallback"} {
		if _, err := c.CreateAgentWithInput(ctx(), client.CreateAgentInput{ID: id, Name: id, TeamID: team.ID}); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []string{"claude-work", "claude-personal"} {
		if out, err := runHiveAs(t, h, tok, "catalog", "accounts", "create", a, "--kind", "claude-acp", "--credential-ref", a); err != nil {
			t.Fatalf("create %s: %v\n%s", a, err, out)
		}
		if out, err := runHiveAs(t, h, tok, "catalog", "models", "add", a, "claude-opus-5-5"); err != nil {
			t.Fatalf("models add %s: %v\n%s", a, err, out)
		}
	}
	for id, acct := range map[string]string{"agt_dev": "claude-personal", "agt_other": "claude-personal", "agt_fallback": "claude-personal"} {
		if out, err := runHiveAs(t, h, tok, "profile", "set", id, "--account", acct, "--model", "claude-opus-5-5"); err != nil {
			t.Fatalf("profile set %s: %v\n%s", id, err, out)
		}
	}
	before, err := c.GetAgentProfile(ctx(), "agt_dev")
	if err != nil || before.Effective == nil {
		t.Fatalf("profile = %+v, %v", before, err)
	}

	// CLI: set only the auto switch; the revision stays.
	if out, err := runHiveAs(t, h, tok, "profile", "set", "agt_dev",
		"--auto-switch-account", "claude-work:claude-opus-5-5", "--auto-switch-account", "claude-personal"); err != nil {
		t.Fatalf("auto switch set: %v\n%s", err, out)
	}
	out, err := runHiveAs(t, h, tok, "profile", "get", "agt_dev", "--json")
	if err != nil {
		t.Fatalf("profile get: %v\n%s", err, out)
	}
	var got client.AgentProfile
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Profile == nil || got.Profile.AutoSwitch == nil || !got.Profile.AutoSwitch.Enabled || len(got.Profile.AutoSwitch.Accounts) != 2 ||
		got.Profile.Account != "claude-personal" || got.Effective.ProfileRevision != before.Effective.ProfileRevision ||
		got.Effective.RestartRequestedRevision != before.Effective.RestartRequestedRevision {
		t.Fatalf("after set: %+v / %+v", got.Profile, got.Effective)
	}
	if out, err := runHiveAs(t, h, tok, "profile", "get", "agt_dev"); err != nil || !strings.Contains(out, "auto_switch") {
		t.Errorf("profile get shows no auto switch: %v\n%s", err, out)
	}
	// off keeps the list.
	if out, err := runHiveAs(t, h, tok, "profile", "set", "agt_other", "--auto-switch", "on", "--auto-switch-account", "claude-work"); err != nil {
		t.Fatalf("other: %v\n%s", err, out)
	}
	if out, err := runHiveAs(t, h, tok, "profile", "set", "agt_other", "--auto-switch", "off"); err != nil {
		t.Fatalf("off: %v\n%s", err, out)
	}
	if p, err := c.GetAgentProfile(ctx(), "agt_other"); err != nil || p.Profile.AutoSwitch == nil || p.Profile.AutoSwitch.Enabled || len(p.Profile.AutoSwitch.Accounts) != 1 {
		t.Fatalf("off = %+v, %v", p.Profile, err)
	}

	// The list shows only agents that are on.
	list, err := c.ListAutoSwitchAgents(ctx())
	if err != nil || len(list) != 1 || list[0].AgentID != "agt_dev" || list[0].Account != "claude-personal" || len(list[0].Accounts) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// 422: an agent that is off, or an account that is not listed.
	if _, err := c.StartAutoSwitch(ctx(), client.AutoSwitchRequest{Account: "claude-work", Agents: []string{"agt_other"}}); err == nil {
		t.Error("an agent with the setting off was switched")
	}
	if _, err := c.StartAutoSwitch(ctx(), client.AutoSwitchRequest{Account: "claude-off", Agents: []string{"agt_dev"}}); err == nil {
		t.Error("an unlisted account was accepted")
	}

	res, err := c.StartAutoSwitch(ctx(), client.AutoSwitchRequest{Account: "claude-work", Agents: []string{"agt_dev"}})
	if err != nil || res.RolloutID == "" || res.Total != 1 {
		t.Fatalf("start = %+v, %v", res, err)
	}
	var r *client.AccountRollout
	for i := 0; i < 40; i++ {
		if r, err = c.GetAccountRollout(ctx(), res.RolloutID); err == nil && r.Final() {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if err != nil || r == nil || r.Scope != "agents" || len(r.Agents) != 1 || r.Agents[0].AgentID != "agt_dev" {
		t.Fatalf("rollout = %+v, %v", r, err)
	}
	after, err := c.GetAgentProfile(ctx(), "agt_other")
	if err != nil || after.Profile.Account != "claude-personal" {
		t.Errorf("an agent outside the call changed: %+v, %v", after.Profile, err)
	}
}
