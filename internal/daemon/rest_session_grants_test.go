// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// sessionBody asks whether principal may use carol's device. A nil session
// leaves session_grants out.
func sessionBody(principal string, session map[string]any) map[string]any {
	body := map[string]any{"capability": "device:use", "principal": principal, "resource": carolDevice()}
	if session != nil {
		body["session_grants"] = session
	}
	return body
}

func TestSessionGrantCheckRejectsWrongMode(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		svc := hiveauth.Identity{Subject: "svc", Username: "svc", AuthMethod: "mtls"}
		e.tokens["svc-tok"] = svc
		e.tokens["key-tok"] = hiveauth.Identity{Subject: e.agentA.ID, Username: e.agentA.ID, AuthMethod: hiveauth.AuthMethodAPIKey}
		e.tokens["weak-tok"] = hiveauth.Identity{Subject: "weak", Username: "weak", AuthMethod: "mtls"}
		for _, p := range []string{"svc", e.agentA.ID, e.opsName, "carol"} {
			e.grant(p, "*", "authz:check")
		}
		must(t, store.CreateTeam(ctx, &domain.Team{ID: "tm-session", Name: "session-team"}))
		must(t, store.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-carol"}))
		agent, other := e.agentA.ID, e.opsName
		member := &domain.TeamMember{TeamID: "tm-session", Kind: domain.MemberKindAgent, Principal: agent}
		must(t, store.UpsertTeamMember(ctx, member))

		device := domain.DeviceRef{Owner: "sub-carol", Kind: "android", Serial: "R58M123"}
		stored := func(want int) {
			t.Helper()
			all, err := store.ListOwnerDeviceGrants(ctx, device.Owner)
			must(t, err)
			n := 0
			for _, d := range all {
				n += len(d.Grants)
			}
			if n != want {
				t.Errorf("%d stored grants, want %d", n, want)
			}
		}
		agents := func(ids ...string) map[string]any { return map[string]any{"agent_ids": ids} }
		teams := func(ids ...string) map[string]any { return map[string]any{"team_ids": ids} }
		none := map[string]any{}
		check := func(name, principal string, session map[string]any, want string) {
			t.Helper()
			wantAllowed := want == ReasonSessionAgent || want == ReasonSessionTeam || want == ReasonGrantedAgent || want == ReasonGrantedTeam
			if allowed, reason := e.authzCheck("svc-tok", sessionBody(principal, session)); allowed != wantAllowed || reason != want {
				t.Errorf("%s = (%v, %q), want (%v, %q)", name, allowed, reason, wantAllowed, want)
			}
		}

		// Only a service with a global authz:check.
		e.expect(http.StatusUnauthorized, http.MethodPost, "/v1/authz/check", "", sessionBody(agent, agents(agent)))
		for _, token := range []string{"root-tok", "carol-tok", "agent-tok", "ops-tok", "key-tok", "weak-tok"} {
			for _, session := range []map[string]any{none, agents(agent)} {
				e.expect(http.StatusForbidden, http.MethodPost, "/v1/authz/check", token, sessionBody(agent, session))
			}
		}

		// Requests that are no session-grant check.
		for name, change := range map[string]func(body map[string]any){
			"owner_lend":              func(b map[string]any) { b["owner_lend"] = true },
			"no resource":             func(b map[string]any) { delete(b, "resource") },
			"team resource":           func(b map[string]any) { b["resource"] = map[string]any{"type": "team", "team": "team-a"} },
			"no serial":               func(b map[string]any) { delete(b["resource"].(map[string]any), "serial") },
			"no kind":                 func(b map[string]any) { delete(b["resource"].(map[string]any), "kind") },
			"no owner":                func(b map[string]any) { delete(b["resource"].(map[string]any), "owner") },
			"other capability":        func(b map[string]any) { b["capability"] = "task:read" },
			"no principal":            func(b map[string]any) { delete(b, "principal") },
			"prefix only":             func(b map[string]any) { b["principal"] = "agent:" },
			"caller":                  func(b map[string]any) { b["principal"] = "svc" },
			"caller with a prefix":    func(b map[string]any) { b["principal"] = "user:svc" },
			"empty agent ID":          func(b map[string]any) { b["session_grants"] = agents(agent, "") },
			"blank agent ID":          func(b map[string]any) { b["session_grants"] = agents(" ") },
			"agent ID with a newline": func(b map[string]any) { b["session_grants"] = agents(agent + "\n") },
			"empty team ID":           func(b map[string]any) { b["session_grants"] = teams("") },
			"blank team ID":           func(b map[string]any) { b["session_grants"] = teams("tm-session", "\t") },
		} {
			for _, session := range []map[string]any{none, agents(agent)} {
				body := sessionBody(agent, session)
				change(body)
				if code, out := e.do(http.MethodPost, "/v1/authz/check", "svc-tok", body); code != http.StatusUnprocessableEntity {
					t.Errorf("%s = %d %s, want 422", name, code, out)
				}
			}
		}

		// The list is sufficient, without a device:use rule.
		check("listed agent", agent, agents(other, agent), ReasonSessionAgent)
		check("agent: prefix", "agent:"+agent, agents(agent), ReasonSessionAgent)
		check("agent before team", agent, map[string]any{"agent_ids": []string{agent}, "team_ids": []string{"tm-session"}}, ReasonSessionAgent)
		check("listed team", agent, teams("tm-none", "tm-session"), ReasonSessionTeam)
		check("primary team", other, teams(e.teamA.ID), ReasonSessionTeam)
		check("not listed", other, agents(agent), ReasonNotGranted)
		check("other team", other, teams("tm-session"), ReasonNotGranted)
		check("team by name", agent, teams("session-team"), ReasonNotGranted)
		check("the owner", "sub-carol", none, ReasonNotGranted)
		check("a person is no agent", "sub-carol", agents("sub-carol"), ReasonNotGranted)
		for _, p := range []string{"nobody", "agent:nobody", "user:" + agent} {
			check("unknown "+p, p, agents("nobody", agent), ReasonUnknownPrincipal)
		}
		stored(0)

		// Stored grants of the same device are not used, and absent uses them.
		must(t, store.ReplaceDeviceGrants(ctx, device, []domain.DeviceGrant{{AgentID: agent}, {TeamID: e.teamA.ID}}))
		check("empty over a stored agent grant", agent, none, ReasonNotGranted)
		check("empty lists over a stored agent grant", agent, map[string]any{"agent_ids": []string{}, "team_ids": []string{}}, ReasonNotGranted)
		check("empty over a stored team grant", other, none, ReasonNotGranted)
		check("others over a stored team grant", other, agents(agent), ReasonNotGranted)
		check("absent, agent", agent, nil, ReasonGrantedAgent)
		check("absent, team", other, nil, ReasonGrantedTeam)

		// The service itself tells nil and empty apart as well.
		sctx := hiveauth.ContextWithIdentity(ctx, svc)
		req := AuthzCheckRequest{Capability: CapDeviceUse, Principal: agent,
			Resource: &AuthzCheckResource{Type: AuthzResourceDevice, Owner: device.Owner, Kind: device.Kind, Serial: device.Serial}}
		for _, c := range []struct {
			session *SessionDeviceGrants
			want    AuthzDecision
		}{
			{nil, AuthzDecision{true, ReasonGrantedAgent}},
			{&SessionDeviceGrants{}, AuthzDecision{false, ReasonNotGranted}},
			{&SessionDeviceGrants{AgentIDs: []string{agent}}, AuthzDecision{true, ReasonSessionAgent}},
			{&SessionDeviceGrants{TeamIDs: []string{"tm-session"}}, AuthzDecision{true, ReasonSessionTeam}},
		} {
			req.SessionGrants = c.session
			if got, err := e.authz.CheckAuthz(sctx, req); err != nil || got != c.want {
				t.Errorf("CheckAuthz with %+v = %+v, %v, want %+v", c.session, got, err, c.want)
			}
		}
		req.OwnerLend = true
		if _, err := e.authz.CheckAuthz(sctx, req); !errors.Is(err, ErrInvalidAuthzCheck) {
			t.Errorf("with OwnerLend: %v", err)
		}

		// A disabled agent is refused, listed or in a listed team.
		must(t, store.SetAgentAccess(ctx, agent, domain.AgentAccess{State: domain.AgentAccessDisabled}))
		check("disabled, listed", agent, agents(agent), ReasonMissingCapability)
		check("disabled, in a listed team", agent, teams("tm-session"), ReasonMissingCapability)
		must(t, store.SetAgentAccess(ctx, agent, domain.AgentAccess{State: domain.AgentAccessActive}))

		// Leaving the team counts at once.
		check("before leaving", agent, teams("tm-session"), ReasonSessionTeam)
		must(t, store.RemoveTeamMember(ctx, "tm-session", domain.MemberKindAgent, agent))
		check("after leaving", agent, teams("tm-session"), ReasonNotGranted)
		stored(2)
	})
}

// An active agent on the session list needs no device:use policy rule, like one
// on the owner's stored allow-list (#scope#4859).
func TestSessionGrantWorksWithoutDeviceUseRule(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		e.tokens["svc-tok"] = hiveauth.Identity{Subject: "svc", Username: "svc", AuthMethod: "mtls"}
		e.grant("svc", "*", "authz:check") // the only policy rule
		agent := e.agentA.ID

		lend := sessionBody(agent, nil)
		lend["owner_lend"] = true
		if allowed, reason := e.authzCheck("svc-tok", lend); allowed || reason != ReasonMissingCapability {
			t.Fatalf("the agent has device:use: %v, %q", allowed, reason)
		}
		if allowed, reason := e.authzCheck("svc-tok", sessionBody(agent, map[string]any{"agent_ids": []string{agent}})); !allowed || reason != ReasonSessionAgent {
			t.Errorf("listed agent = %v, %q", allowed, reason)
		}
		if allowed, reason := e.authzCheck("svc-tok", sessionBody(agent, map[string]any{"team_ids": []string{e.teamA.ID}})); !allowed || reason != ReasonSessionTeam {
			t.Errorf("agent of a listed team = %v, %q", allowed, reason)
		}
	})
}

// knownVectorDifferences are checks that Hive answers differently from the
// vectors of Proto v0.195.0 on purpose: they ask for a device:use policy rule as
// for an owner-lend, which a session grant doesn't need
// (TestSessionGrantWorksWithoutDeviceUseRule).
var knownVectorDifferences = map[string]string{
	"listed_without_device_use": `{"allowed":true,"reason":"session_agent"}`,
}

// TestSessionGrantVectors runs Proto's contract-tests/hive_session_device_grants.json.
func TestSessionGrantVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/hive_session_device_grants.json")
	must(t, err)
	type decision struct {
		Allowed bool
		Reason  string
	}
	var v struct {
		Principals []struct {
			ID, Kind, Access string
			DeviceUse        bool `json:"device_use"`
			Teams            []string
		}
		Grants []struct{ Owner, Kind, Serial, Agent, Team string }
		Checks []struct {
			ID     string
			Caller *struct {
				Type, Principal string
				Capabilities    []string
			}
			Body   json.RawMessage
			Status int
			Answer json.RawMessage
		}
	}
	must(t, json.Unmarshal(raw, &v))
	if len(v.Principals) == 0 || len(v.Grants) == 0 || len(v.Checks) == 0 {
		t.Fatal("no vectors")
	}
	differences := maps.Clone(knownVectorDifferences)
	for _, c := range v.Checks {
		delete(differences, c.ID)
	}
	if len(differences) != 0 {
		t.Errorf("differences without a vector: %v", differences)
	}

	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		for _, id := range []string{"tm_1", "tm_2", "tm_3"} {
			must(t, store.CreateTeam(ctx, &domain.Team{ID: id, Name: "vector-" + id}))
		}
		for _, p := range v.Principals {
			kind := domain.MemberKindUser
			if p.Kind == "agent" {
				kind = domain.MemberKindAgent
				must(t, store.CreateAgent(ctx, &domain.Agent{ID: p.ID, Name: p.ID, TeamID: e.teamA.ID}))
				if p.Access == "AGENT_ACCESS_STATE_DISABLED" {
					must(t, store.SetAgentAccess(ctx, p.ID, domain.AgentAccess{State: domain.AgentAccessDisabled}))
				}
			} else {
				must(t, store.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: p.ID}))
			}
			for _, team := range p.Teams {
				must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: team, Kind: kind, Principal: p.ID}))
			}
			if p.DeviceUse {
				must(t, store.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "use-" + p.ID, Team: "*", Principals: []string{p.ID}, Capabilities: []string{"device:use"}}))
			}
		}
		grants := map[domain.DeviceRef][]domain.DeviceGrant{}
		for _, g := range v.Grants {
			d := domain.DeviceRef{Owner: g.Owner, Kind: g.Kind, Serial: g.Serial}
			grants[d] = append(grants[d], domain.DeviceGrant{AgentID: g.Agent, TeamID: g.Team})
		}
		for d, list := range grants {
			must(t, store.ReplaceDeviceGrants(ctx, d, list))
		}

		for _, c := range v.Checks {
			t.Run(c.ID, func(t *testing.T) {
				token := ""
				if c.Caller != nil {
					token = "caller"
					method := "mtls"
					if c.Caller.Type == "user" {
						method = hiveauth.AuthMethodOIDC
					}
					e.tokens[token] = hiveauth.Identity{Subject: c.Caller.Principal, Username: c.Caller.Principal, AuthMethod: method}
					for i, capability := range c.Caller.Capabilities {
						team := "*"
						if capability == "authz:check@team" {
							capability, team = "authz:check", "team-a"
						}
						id := fmt.Sprint("caller-", i)
						must(t, store.CreatePolicyRule(ctx, &domain.PolicyRule{ID: id, Team: team, Principals: []string{c.Caller.Principal}, Capabilities: []string{capability}}))
						defer func() { must(t, store.DeletePolicyRule(ctx, id)) }()
					}
				}
				code, out := e.do(http.MethodPost, "/v1/authz/check", token, c.Body)
				if code != c.Status {
					t.Fatalf("%d %s, want %d", code, out, c.Status)
				}
				if c.Answer == nil {
					return
				}
				answer := c.Answer
				if a, ok := knownVectorDifferences[c.ID]; ok {
					answer = json.RawMessage(a)
				}
				var got, want decision
				must(t, json.Unmarshal(out, &got))
				must(t, json.Unmarshal(answer, &want))
				if got != want {
					t.Errorf("answer %+v, want %+v", got, want)
				}
			})
		}
	})
}

// Neither list has a limit on its length: "Select all" works in a large Fort.
func TestDeviceAndSessionGrants_LargeLists(t *testing.T) {
	const n = 1250
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		e.tokens["svc-tok"] = hiveauth.Identity{Subject: "svc", Username: "svc", AuthMethod: "mtls"}
		e.grant("svc", "*", "authz:check")
		ids := make([]string, n)
		grants := make([]map[string]string, n)
		for i := range ids {
			ids[i] = fmt.Sprintf("agent-%04d", i)
			grants[i] = map[string]string{"kind": "agent", "id": ids[i]}
			must(t, store.CreateAgent(ctx, &domain.Agent{ID: ids[i], Name: ids[i], TeamID: e.teamA.ID}))
		}

		lists := func(name string, out []byte) {
			t.Helper()
			var list deviceGrantsResponse
			must(t, json.Unmarshal(out, &list))
			if len(list.Grants) != n {
				t.Fatalf("%s has %d grants, want %d", name, len(list.Grants), n)
			}
			for i, g := range list.Grants {
				if g.Kind != "agent" || g.ID != ids[i] {
					t.Fatalf("%s: grant %d = %+v, want %s", name, i, g, ids[i])
				}
			}
		}
		// Duplicates still count once.
		body := map[string]any{"grants": append(grants, grants...)}
		lists("PUT", e.expect(http.StatusOK, http.MethodPut, deviceGrantsPath, "carol-tok", body))
		lists("GET", e.expect(http.StatusOK, http.MethodGet, deviceGrantsPath, "carol-tok", nil))
		if ds := e.myDeviceGrants("carol-tok").GetDevices(); len(ds) != 1 || len(ds[0].GetGrants()) != n {
			t.Errorf("my devices = %d devices", len(ds))
		}

		session := map[string]any{"agent_ids": ids}
		for _, c := range []struct {
			name, principal string
			session         map[string]any
			want            string
		}{
			{"stored, last", ids[n-1], nil, ReasonGrantedAgent},
			{"stored, not listed", e.opsName, nil, ReasonNotGranted},
			{"session, last", ids[n-1], session, ReasonSessionAgent},
			{"session, not listed", e.opsName, session, ReasonNotGranted},
		} {
			start := time.Now()
			if _, reason := e.authzCheck("svc-tok", sessionBody(c.principal, c.session)); reason != c.want {
				t.Errorf("%s = %q, want %q", c.name, reason, c.want)
			}
			// Far above the normal few milliseconds, also with -race on a busy machine.
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("%s took %v", c.name, d)
			}
		}
	})
}
