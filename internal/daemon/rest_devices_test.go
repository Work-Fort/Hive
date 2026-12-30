// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const deviceGrantsPath = "/v1/me/devices/android/R58M123/grants"

func (e *dbPolicyEnv) authzCheck(token string, body map[string]any) (bool, string) {
	e.t.Helper()
	out := e.expect(http.StatusOK, http.MethodPost, "/v1/authz/check", token, body)
	var dec struct {
		Allowed bool   `json:"allowed"`
		Reason  string `json:"reason"`
	}
	if err := json.Unmarshal(out, &dec); err != nil {
		e.t.Fatalf("decode check: %v (%s)", err, out)
	}
	return dec.Allowed, dec.Reason
}

func carolDevice() map[string]any {
	return map[string]any{"type": "device", "kind": "android", "serial": "R58M123", "owner": "sub-carol"}
}

func TestREST_DeviceGrantsAndAuthzCheck(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		e.tokens["nexus-tok"] = hiveauth.Identity{Subject: "nexus-svc", Username: "nexus-svc", AuthMethod: "mtls"}
		agentA, ops := e.agentA.ID, e.opsName

		wantCheck := func(token string, body map[string]any, allowed bool, reason string) {
			t.Helper()
			gotAllowed, gotReason := e.authzCheck(token, body)
			if gotAllowed != allowed || gotReason != reason {
				t.Errorf("check %v as %s = (%v, %q), want (%v, %q)", body, token, gotAllowed, gotReason, allowed, reason)
			}
		}
		deviceUse := func(principal string) map[string]any {
			body := map[string]any{"capability": "device:use", "resource": carolDevice()}
			if principal != "" {
				body["principal"] = principal
			}
			return body
		}

		// Grants are self only and for human (OIDC) owners.
		e.expect(http.StatusUnauthorized, http.MethodGet, deviceGrantsPath, "", nil)
		e.expect(http.StatusForbidden, http.MethodGet, deviceGrantsPath, "agent-tok", nil)
		e.expect(http.StatusForbidden, http.MethodPut, deviceGrantsPath, "agent-tok",
			map[string]any{"grants": []map[string]string{{"kind": "agent", "id": agentA}}})
		out := e.expect(http.StatusOK, http.MethodGet, deviceGrantsPath, "carol-tok", nil)
		var list deviceGrantsResponse
		if err := json.Unmarshal(out, &list); err != nil || list.Owner != "sub-carol" || len(list.Grants) != 0 {
			t.Fatalf("empty list = %+v, %v", list, err)
		}
		e.expect(http.StatusNotFound, http.MethodDelete, deviceGrantsPath, "carol-tok", nil)
		e.expect(http.StatusNotFound, http.MethodPut, deviceGrantsPath, "carol-tok",
			map[string]any{"grants": []map[string]string{{"kind": "agent", "id": "ghost"}}})
		e.expect(http.StatusNotFound, http.MethodPut, deviceGrantsPath, "carol-tok",
			map[string]any{"grants": []map[string]string{{"kind": "team", "id": "no-such-team"}}})
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, deviceGrantsPath, "carol-tok",
			map[string]any{"grants": []map[string]string{{"kind": "agent", "id": agentA}, {"kind": "agent", "id": ""}}})
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/me/devices/Bad%20Kind/R58M123/grants", "carol-tok",
			map[string]any{"grants": []map[string]string{}})

		out = e.expect(http.StatusOK, http.MethodPut, deviceGrantsPath, "carol-tok",
			map[string]any{"grants": []map[string]string{{"kind": "agent", "id": agentA}}})
		if err := json.Unmarshal(out, &list); err != nil || len(list.Grants) != 1 ||
			list.Grants[0].Kind != "agent" || list.Grants[0].ID != agentA || list.Grants[0].CreatedBy != "carol" {
			t.Fatalf("put = %+v, %v", list, err)
		}
		// Another owner's device with the same kind and serial is separate.
		out = e.expect(http.StatusOK, http.MethodGet, deviceGrantsPath, "reader-tok", nil)
		if err := json.Unmarshal(out, &list); err != nil || list.Owner != "sub-rita" || len(list.Grants) != 0 {
			t.Fatalf("rita's list = %+v, %v", list, err)
		}

		// The owner may always use their own device, with no capability.
		wantCheck("carol-tok", deviceUse(""), true, ReasonOwner)
		// On the list: allowed, with no device:use policy rule.
		wantCheck("agent-tok", deviceUse(""), true, ReasonGrantedAgent)
		// A device:use policy rule doesn't replace the list.
		e.grant(ops, "team-a", "device:use")
		wantCheck("ops-tok", deviceUse(""), false, ReasonNotGranted)
		// A human who is neither the owner nor on the list.
		wantCheck("reader-tok", deviceUse(""), false, ReasonNotGranted)

		// Granting the team covers its members.
		// A team named by both name and ID is one grant.
		out = e.expect(http.StatusOK, http.MethodPut, deviceGrantsPath, "carol-tok", map[string]any{"grants": []map[string]string{
			{"kind": "agent", "id": agentA}, {"kind": "team", "id": "team-a"}, {"kind": "team", "id": e.teamA.ID}}})
		if err := json.Unmarshal(out, &list); err != nil || len(list.Grants) != 2 || list.Grants[1].Kind != "team" || list.Grants[1].ID != e.teamA.ID {
			t.Fatalf("team put = %+v, %v", list, err)
		}
		wantCheck("ops-tok", deviceUse(""), true, ReasonGrantedTeam)

		// Asking on behalf of someone else needs authz:check.
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/authz/check", "agent-tok", deviceUse(ops))
		e.expect(http.StatusForbidden, http.MethodPost, "/v1/authz/check", "nexus-tok", deviceUse(agentA))
		e.grant("nexus-svc", "*", "authz:check")
		wantCheck("nexus-tok", deviceUse(agentA), true, ReasonGrantedAgent)
		wantCheck("nexus-tok", deviceUse("agent:"+ops), true, ReasonGrantedTeam)
		wantCheck("nexus-tok", deviceUse("user:sub-carol"), true, ReasonOwner)
		wantCheck("nexus-tok", deviceUse("sub-carol"), true, ReasonOwner)
		wantCheck("nexus-tok", deviceUse("sub-rita"), false, ReasonNotGranted)
		wantCheck("nexus-tok", deviceUse("agent:ghost"), false, ReasonUnknownPrincipal)
		// The checking service itself is not on the list.
		wantCheck("nexus-tok", deviceUse(""), false, ReasonNotGranted)

		// Ordinary capabilities use the policy evaluator.
		wantCheck("agent-tok", map[string]any{"capability": "task:read"}, false, ReasonMissingCapability)
		e.grant(agentA, "self", "task:read")
		wantCheck("agent-tok", map[string]any{"capability": "task:read"}, false, ReasonMissingCapability)
		wantCheck("agent-tok", map[string]any{"capability": "task:read", "resource": map[string]any{"type": "team", "team": "team-a"}},
			true, ReasonPolicyAllows)
		wantCheck("nexus-tok", map[string]any{"capability": "task:read", "principal": agentA,
			"resource": map[string]any{"type": "team", "team": e.teamA.ID}}, true, ReasonPolicyAllows)
		wantCheck("root-tok", map[string]any{"capability": "agent:manage"}, true, ReasonPolicyAllows)

		// Malformed checks.
		e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/authz/check", "agent-tok", map[string]any{"capability": "nope:nope"})
		e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/authz/check", "agent-tok",
			map[string]any{"capability": "task:read", "resource": carolDevice()})
		e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/authz/check", "agent-tok",
			map[string]any{"capability": "device:use", "resource": map[string]any{"type": "device", "kind": "android"}})
		e.expect(http.StatusNotFound, http.MethodPost, "/v1/authz/check", "agent-tok",
			map[string]any{"capability": "task:read", "resource": map[string]any{"type": "team", "team": "no-such-team"}})

		// Removing the allow-list revokes use, but not the owner's.
		e.expect(http.StatusNoContent, http.MethodDelete, deviceGrantsPath, "carol-tok", nil)
		e.expect(http.StatusNotFound, http.MethodDelete, deviceGrantsPath, "carol-tok", nil)
		wantCheck("agent-tok", deviceUse(""), false, ReasonNotGranted)
		wantCheck("carol-tok", deviceUse(""), true, ReasonOwner)
	})
}

// The owner's allow-list is sufficient to use a device: no device:use policy
// rule is needed (#scope#4859). Everyone it doesn't name, and every disabled
// agent, is refused.
func TestOwnerDeviceAllowListWorksWithoutExtraPolicy(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		agent, other := e.agentA.ID, e.opsName
		must(t, store.CreateTeam(ctx, &domain.Team{ID: "tm-b", Name: "team-b"}))
		must(t, store.CreateAgent(ctx, &domain.Agent{ID: "outsider", Name: "outsider", TeamID: "tm-b"}))
		e.tokens["outsider-tok"] = hiveauth.Identity{Subject: "outsider", Username: "outsider", AuthMethod: "mtls"}
		e.tokens["nexus-tok"] = hiveauth.Identity{Subject: "nexus-svc", Username: "nexus-svc", AuthMethod: "mtls"}
		e.tokens["scoped-tok"] = hiveauth.Identity{Subject: agent, Username: agent, AuthMethod: hiveauth.AuthMethodAPIKey, Scopes: []string{"task:read"}}
		e.tokens["device-scoped-tok"] = hiveauth.Identity{Subject: agent, Username: agent, AuthMethod: hiveauth.AuthMethodAPIKey, Scopes: []string{"device:use"}}
		e.grant("nexus-svc", "*", "authz:check") // the only policy rule

		tokens := map[string]string{agent: "agent-tok", other: "ops-tok", "outsider": "outsider-tok"}
		body := func() map[string]any {
			return map[string]any{"capability": "device:use", "resource": carolDevice()}
		}
		check := func(token string, body map[string]any, want string) {
			t.Helper()
			wantAllowed := want == ReasonGrantedAgent || want == ReasonGrantedTeam
			if allowed, reason := e.authzCheck(token, body); allowed != wantAllowed || reason != want {
				t.Errorf("check %v as %s = (%v, %q), want (%v, %q)", body, token, allowed, reason, wantAllowed, want)
			}
		}
		// wantUse checks an agent that asks for itself, and Nexus asking for it.
		wantUse := func(agentID, want string) {
			t.Helper()
			check(tokens[agentID], body(), want)
			onBehalf := body()
			onBehalf["principal"] = agentID
			check("nexus-tok", onBehalf, want)
		}
		allow := func(grants ...map[string]string) {
			t.Helper()
			e.expect(http.StatusOK, http.MethodPut, deviceGrantsPath, "carol-tok", map[string]any{"grants": append([]map[string]string{}, grants...)})
		}
		setAccess := func(state domain.AgentAccessState) {
			t.Helper()
			must(t, store.SetAgentAccess(ctx, agent, domain.AgentAccess{State: state}))
		}

		wantUse(agent, ReasonNotGranted)

		for _, c := range []struct {
			grant        map[string]string
			agent, other string // reasons
		}{
			{map[string]string{"kind": "agent", "id": agent}, ReasonGrantedAgent, ReasonNotGranted},
			{map[string]string{"kind": "team", "id": e.teamA.ID}, ReasonGrantedTeam, ReasonGrantedTeam},
		} {
			allow(c.grant)
			wantUse(agent, c.agent)
			wantUse(other, c.other)
			wantUse("outsider", ReasonNotGranted)

			// The scopes of an API key still limit it.
			check("scoped-tok", body(), ReasonMissingCapability)
			check("device-scoped-tok", body(), c.agent)

			// Disabled while still listed.
			setAccess(domain.AgentAccessDisabled)
			onBehalf := body()
			onBehalf["principal"] = agent
			check("nexus-tok", onBehalf, ReasonMissingCapability)
			setAccess(domain.AgentAccessActive)
			wantUse(agent, c.agent)

			// Removed from the list.
			allow()
			wantUse(agent, ReasonNotGranted)
			wantUse(other, ReasonNotGranted)
		}
	})
}

const myDeviceGrantsPath = "/v1/me/devices/grants"

// myDeviceGrants lists the caller's device grants over REST.
func (e *dbPolicyEnv) myDeviceGrants(token string) *hivev1.ListDeviceGrantsResponse {
	e.t.Helper()
	out := &hivev1.ListDeviceGrantsResponse{}
	if err := wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, myDeviceGrantsPath, token, nil), out); err != nil {
		e.t.Fatalf("decode device grants: %v", err)
	}
	return out
}

func TestREST_ListMyDeviceGrants(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})

		e.expect(http.StatusUnauthorized, http.MethodGet, myDeviceGrantsPath, "", nil)
		e.expect(http.StatusForbidden, http.MethodGet, myDeviceGrantsPath, "agent-tok", nil)
		if out := e.expect(http.StatusOK, http.MethodGet, myDeviceGrantsPath, "carol-tok", nil); string(out) != "{}" && string(out) != "{}\n" {
			t.Errorf("empty list = %s", out)
		}

		put := func(token, kind, serial string, grants ...map[string]string) {
			t.Helper()
			e.expect(http.StatusOK, http.MethodPut, "/v1/me/devices/"+kind+"/"+serial+"/grants", token, map[string]any{"grants": grants})
		}
		agent, team := map[string]string{"kind": "agent", "id": e.agentA.ID}, map[string]string{"kind": "team", "id": e.teamA.ID}
		put("carol-tok", "usb", "A1", agent)
		put("carol-tok", "android", "S2", team, agent)
		put("carol-tok", "android", "S10", agent)
		put("reader-tok", "android", "RITA", agent)

		devices := e.myDeviceGrants("carol-tok").GetDevices()
		var names []string
		for _, d := range devices {
			names = append(names, d.GetKind()+"/"+d.GetSerial())
			// Each is what the route of that device answers.
			one := &hivev1.DeviceGrants{}
			if err := wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/me/devices/"+names[len(names)-1]+"/grants", "carol-tok", nil), one); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(d, one) {
				t.Errorf("%s = %v, its own route has %v", names[len(names)-1], d, one)
			}
		}
		if len(names) != 3 || names[0] != "android/S10" || names[1] != "android/S2" || names[2] != "usb/A1" {
			t.Fatalf("devices = %v", names)
		}
		if g := devices[1].GetGrants(); len(g) != 2 || g[0].GetKind() != "agent" || g[1].GetKind() != "team" || g[0].GetCreatedBy() != "carol" {
			t.Errorf("grants of S2 = %v", g)
		}
		// Another person sees only their own devices.
		if ds := e.myDeviceGrants("reader-tok").GetDevices(); len(ds) != 1 || ds[0].GetSerial() != "RITA" || ds[0].GetOwner() != "sub-rita" {
			t.Errorf("rita's devices = %v", ds)
		}

		// A device whose list is removed is no longer listed.
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/me/devices/usb/A1/grants", "carol-tok", nil)
		put("carol-tok", "android", "S10")
		if ds := e.myDeviceGrants("carol-tok").GetDevices(); len(ds) != 1 || ds[0].GetSerial() != "S2" {
			t.Errorf("devices after removal = %v", ds)
		}
	})
}

func TestREST_ListMyDeviceGrants_NotCached(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
	r := httptest.NewRequest(http.MethodGet, myDeviceGrantsPath, nil)
	r.Header.Set("Authorization", "Bearer carol-tok")
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	if got := rr.Header().Get("Cache-Control"); rr.Code != http.StatusOK || got != "private, no-store" {
		t.Errorf("%d, Cache-Control = %q", rr.Code, got)
	}
}

// TestDeviceGrantVectors runs the device_grants part of Proto's
// contract-tests/hive_device_grants_and_runtime_settings.json.
func TestDeviceGrantVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/hive_device_grants_and_runtime_settings.json")
	must(t, err)
	var file struct {
		DeviceGrants struct {
			Lists []struct {
				ID     string
				Stored []json.RawMessage
				Body   json.RawMessage
			}
			Callers []struct {
				ID         string
				AuthMethod string `json:"auth_method"`
				Subject    string
				Status     int
			}
		} `json:"device_grants"`
	}
	must(t, json.Unmarshal(raw, &file))
	if len(file.DeviceGrants.Lists) == 0 || len(file.DeviceGrants.Callers) == 0 {
		t.Fatal("no vectors")
	}
	for _, c := range file.DeviceGrants.Lists {
		t.Run(c.ID, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
				e.tokens["alice"] = hiveauth.Identity{Subject: "sub-1", Username: "alice", AuthMethod: hiveauth.AuthMethodOIDC}
				ctx := context.Background()
				must(t, store.CreateTeam(ctx, &domain.Team{ID: "tm_1", Name: "vector-team"}))
				for _, id := range []string{"agt_1", "agt_2"} {
					must(t, store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm_1"}))
				}
				for _, s := range c.Stored {
					var d hivev1.DeviceGrants
					must(t, wire.Unmarshal(s, &d))
					grants := []map[string]string{}
					for _, g := range d.GetGrants() {
						grants = append(grants, map[string]string{"kind": g.GetKind(), "id": g.GetId()})
					}
					e.expect(http.StatusOK, http.MethodPut, "/v1/me/devices/"+d.GetKind()+"/"+d.GetSerial()+"/grants", "alice", map[string]any{"grants": grants})
				}
				var want hivev1.ListDeviceGrantsResponse
				must(t, wire.Unmarshal(c.Body, &want))
				got := e.myDeviceGrants("alice")
				// The store sets the time of a grant.
				for _, l := range []*hivev1.ListDeviceGrantsResponse{&want, got} {
					for _, d := range l.GetDevices() {
						for _, g := range d.GetGrants() {
							if !g.GetCreatedAt().IsValid() {
								t.Errorf("%s: no created_at", d.GetSerial())
							}
							g.CreatedAt = nil
						}
					}
				}
				if !proto.Equal(got, &want) {
					t.Errorf("list = %s\nwant %s", prototext.Format(got), prototext.Format(&want))
				}
			})
		})
	}

	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
	for _, c := range file.DeviceGrants.Callers {
		e.tokens[c.ID] = hiveauth.Identity{Subject: c.Subject, Username: "alice", AuthMethod: c.AuthMethod}
		e.expect(c.Status, http.MethodGet, myDeviceGrantsPath, c.ID, nil)
	}
}
