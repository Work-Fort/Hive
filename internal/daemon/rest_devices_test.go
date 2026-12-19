// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"encoding/json"
	"net/http"
	"testing"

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
		// On the list without device:use: denied.
		wantCheck("agent-tok", deviceUse(""), false, ReasonMissingCapability)

		// device:use is team-scoped like the other capabilities.
		e.grant(agentA, "self", "device:use")
		e.grant(ops, "team-a", "device:use")
		// On the list with device:use: allowed.
		wantCheck("agent-tok", deviceUse(""), true, ReasonGrantedAgent)
		// device:use but not on the list: denied.
		wantCheck("ops-tok", deviceUse(""), false, ReasonNotGranted)
		// A non-owner human without device:use.
		wantCheck("reader-tok", deviceUse(""), false, ReasonMissingCapability)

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
		wantCheck("nexus-tok", deviceUse("sub-rita"), false, ReasonMissingCapability)
		wantCheck("nexus-tok", deviceUse("agent:ghost"), false, ReasonUnknownPrincipal)
		// The checking service itself holds no device:use.
		wantCheck("nexus-tok", deviceUse(""), false, ReasonMissingCapability)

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
