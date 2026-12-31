// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	stateActive   = "AGENT_ACCESS_STATE_ACTIVE"
	stateDisabled = "AGENT_ACCESS_STATE_DISABLED"
)

func accessPath(id string) string { return "/v1/agents/" + id + "/access" }

func (e *dbPolicyEnv) setAccess(want int, token, id, state string) []byte {
	e.t.Helper()
	return e.expect(want, http.MethodPut, accessPath(id), token, map[string]any{"access_state": state})
}

func (e *dbPolicyEnv) storedAccess(id string) domain.AgentAccess {
	e.t.Helper()
	a, err := e.store.GetAgent(context.Background(), id)
	must(e.t, err)
	return a.Access
}

func (e *dbPolicyEnv) power(id string, on bool) {
	e.t.Helper()
	a, err := e.store.GetAgent(context.Background(), id)
	must(e.t, err)
	a.Switch.Enabled, a.Switch.Step = on, domain.SwitchOff
	if on {
		a.Switch.Step = domain.SwitchOn
	}
	must(e.t, e.store.UpdateAgentSwitch(context.Background(), id, &a.Switch))
}

// A disabled agent is refused by every route and method; a powered-off one
// isn't, and power never ends a quarantine.
func TestAgentAccess_Enforced(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newHandoffEnvOn(t, store)
		e.tokens["oidc-agent"] = hiveauth.Identity{Subject: "sub-writer", Username: "writer", AuthMethod: hiveauth.AuthMethodOIDCAgent}
		e.tokens["person"] = hiveauth.Identity{Subject: "sub-p", Username: "writer", AuthMethod: hiveauth.AuthMethodOIDC}
		e.tokens["service"] = hiveauth.Identity{Subject: "service-flow", Username: "service-flow", AuthMethod: "mtls"}
		plaintext, prefix, hash, err := hiveauth.GenerateAPIKey()
		must(t, err)
		must(t, store.CreateAPIKey(context.Background(), &domain.APIKey{ID: "ak-w", Name: "w", Principal: "writer", KeyPrefix: prefix, KeyHash: hash}))
		health := NewHealthService()
		e.srv = NewServer(ServerConfig{
			OIDCValidator: e.tokens, APIKeyValidator: hiveauth.NewAPIKeyValidator(store), Policy: e.prov,
			BootstrapAdmins: []string{"root-admin"}, Health: health, Store: store, Provisioning: NewProvisioningService(store, health, 10),
		})
		agentTokens := []string{"writer", "oidc-agent", plaintext}
		routes := [][2]string{
			{http.MethodGet, "/v1/agents/me"}, {http.MethodGet, myProvisioning}, {http.MethodGet, myHandoff}, {http.MethodPut, myHandoff},
			{http.MethodGet, "/v1/agents/writer/memory"}, {http.MethodGet, "/v1/tasks?team_id=" + e.teamA.ID}, {http.MethodGet, "/v1/directory/principals"},
			{http.MethodPost, "/v1/worker-attempt-enrollments"}, {http.MethodPost, "/v1/authz/check"}, {http.MethodPost, "/mcp"}, {http.MethodGet, "/mcp"},
		}
		works := func(when string) {
			t.Helper()
			for _, tok := range agentTokens {
				if code, out := e.do(http.MethodGet, "/v1/agents/me", tok, nil); code != http.StatusOK {
					t.Errorf("%s: me = %d %s", when, code, out)
				}
				if code, out := e.do(http.MethodPost, "/mcp", tok, mcpInitialize); code != http.StatusOK {
					t.Errorf("%s: mcp = %d %s", when, code, out)
				}
			}
		}
		refused := func(when string) {
			t.Helper()
			for _, tok := range agentTokens {
				for _, r := range routes {
					if code, out := e.do(r[0], r[1], tok, map[string]any{}); code != http.StatusForbidden || !strings.Contains(string(out), "agent access is disabled") {
						t.Errorf("%s: %s %s = %d %s, want 403", when, r[0], r[1], code, out)
					}
				}
			}
			// People and services go on, also a person named like the agent.
			for _, tok := range []string{"person", "service", "root-tok", "reader"} {
				e.expect(http.StatusOK, http.MethodGet, "/v1/directory/principals", tok, nil)
			}
			e.expect(http.StatusOK, http.MethodGet, "/v1/agents/writer", "root-tok", nil)
			e.expect(http.StatusOK, http.MethodGet, "/v1/agents/writer/provisioning", "root-tok", nil)
		}

		works("at first")
		e.power("writer", false)
		works("switched off")
		e.setAccess(http.StatusOK, "root-tok", "writer", stateDisabled)
		refused("disabled")
		e.power("writer", true)
		refused("switched on")
		if got := e.storedAccess("writer").State; got != domain.AgentAccessDisabled {
			t.Errorf("access after switching on = %q", got)
		}
		check := decodeJSON[struct {
			Allowed bool
			Reason  string
		}](t, e.expect(http.StatusOK, http.MethodPost, "/v1/authz/check", "root-tok", map[string]any{"capability": "memory:read", "principal": "agent:writer"}))
		if check.Allowed || check.Reason != ReasonMissingCapability {
			t.Errorf("authz check = %+v", check)
		}
		e.setAccess(http.StatusOK, "root-tok", "writer", stateActive)
		works("enabled again")

		// A key for the agent's name is a key of the agent.
		a, err := store.GetAgent(context.Background(), "writer")
		must(t, err)
		a.Name = "Writer Name"
		must(t, store.UpdateAgent(context.Background(), a))
		e.tokens["by-name"] = hiveauth.Identity{Subject: "Writer Name", Username: "Writer Name", AuthMethod: "api_key"}
		e.expect(http.StatusOK, http.MethodGet, "/v1/directory/principals", "by-name", nil)
		e.setAccess(http.StatusOK, "root-tok", "writer", stateDisabled)
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/directory/principals", "by-name", nil)
		e.tokens["by-name"] = hiveauth.Identity{Subject: "Writer Name", Username: "Writer Name", AuthMethod: "mtls"}
		e.expect(http.StatusOK, http.MethodGet, "/v1/directory/principals", "by-name", nil) // a service
	})
}

var mcpInitialize = map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
	"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "1"},
}}

// The mTLS listener refuses the agent on a connection that is already open.
func TestAgentAccess_MTLSListener(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	must(t, store.CreateTeam(ctx, &domain.Team{ID: "team-a", Name: "team-a"}))
	must(t, store.CreateAgent(ctx, &domain.Agent{ID: "agt-1", Name: "agt-1", TeamID: "team-a"}))
	ca := newTestCA(t, "agents")
	base, roots := serveMTLS(t, store, NewEnrollmentService(store, EnrollmentOptions{}), ca, newTestCA(t, "nodes"))
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: roots, ServerName: "hive.test", Certificates: []tls.Certificate{ca.leaf(t, "agt-1", []string{"agt-1"})},
	}}}
	defer client.CloseIdleConnections()
	get := func(path string) (int, string) {
		resp, err := client.Get(base + path)
		must(t, err)
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		must(t, err)
		return resp.StatusCode, string(b)
	}
	if code, out := get("/v1/directory/principals"); code != http.StatusOK {
		t.Fatalf("active: %d %s", code, out)
	}
	must(t, store.SetAgentAccess(ctx, "agt-1", domain.AgentAccess{State: domain.AgentAccessDisabled}))
	for _, path := range []string{"/v1/directory/principals", "/mcp"} {
		if code, out := get(path); code != http.StatusForbidden || !strings.Contains(out, "agent access is disabled") {
			t.Errorf("%s of a disabled agent: %d %s", path, code, out)
		}
	}
}

func TestAgentAccess_Handoff(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newHandoffEnvOn(t, store)
		ref, _ := e.bootSession("writer")
		e.putNote("writer", "note", ref)
		e.setAccess(http.StatusOK, "root-tok", "writer", stateDisabled)
		if v := e.storedVersion("writer"); v != "" {
			t.Errorf("the note is still there: %s", v)
		}
		e.setAccess(http.StatusOK, "root-tok", "writer", stateActive)
		e.expect(http.StatusNotFound, http.MethodGet, myHandoff, "writer", nil)
		e.expect(http.StatusConflict, http.MethodPut, myHandoff, "writer", withProof("again", ref))
	})
}

// A request that was authenticated before the change writes nothing after it.
func TestAgentAccess_CheckedAgainWithTheWrite(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newHandoffEnvOn(t, store)
		ctx := hiveauth.ContextWithIdentity(context.Background(), e.tokens["writer"])
		wrote := func() bool {
			ran := false
			_ = e.authz.authorizedWrite(ctx, "writer", func(domain.GuardedWriter) error { ran = true; return nil }, "memory:write")
			return ran
		}
		if !wrote() {
			t.Fatal("the active agent may not write")
		}
		must(t, store.SetAgentAccess(ctx, "writer", domain.AgentAccess{State: domain.AgentAccessDisabled}))
		if wrote() {
			t.Error("the disabled agent wrote")
		}
	})
}

func TestAgentAccess_WhoMayChangeIt(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e, _ := newDelegatedEnvOn(t, store)
		for _, state := range []string{stateDisabled, stateActive} {
			e.setAccess(http.StatusOK, "ops-tok", "plain", state)
			e.setAccess(http.StatusOK, "ops-tok", "bundle-mgr", state) // policy:manage only
			// Super-admins, through rules or bundles.
			for _, id := range []string{"bundle-admin", "self-locker"} {
				from := e.storedAccess(id).State
				e.setAccess(http.StatusForbidden, "ops-tok", id, state)
				if got := e.storedAccess(id).State; got != from {
					t.Errorf("%s: %q -> %q", id, from, got)
				}
				e.setAccess(http.StatusOK, "root-tok", id, state)
			}
			e.setAccess(http.StatusForbidden, "agent-tok", "plain", state)
			e.setAccess(http.StatusForbidden, "ops-tok", e.opsName, state) // itself
			e.setAccess(http.StatusUnauthorized, "", "plain", state)
		}
		// A delegated caller can't end the quarantine of an admin either.
		e.setAccess(http.StatusOK, "root-tok", "bundle-admin", stateDisabled)
		e.setAccess(http.StatusForbidden, "ops-tok", "bundle-admin", stateActive)
		if got := e.storedAccess("bundle-admin").State; got != domain.AgentAccessDisabled {
			t.Errorf("bundle-admin = %q", got)
		}
		e.setAccess(http.StatusNotFound, "root-tok", "nobody", stateDisabled)
		e.setAccess(http.StatusForbidden, "agent-tok", "nobody", stateDisabled)
	})
}

// A grant for one team covers the agents of that team only.
func TestAgentAccess_TeamScope(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	e := newHandoffEnvOn(t, store)
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok", ruleBody("team-a", "user:sub-rita", "agent:manage"))
	e.setAccess(http.StatusOK, "reader-tok", "writer", stateDisabled)
	e.setAccess(http.StatusForbidden, "reader-tok", "outsider", stateDisabled)
	if a := e.storedAccess("writer"); a.ChangedBy != "rita" {
		t.Errorf("changed_by = %q", a.ChangedBy)
	}
}

// TestAgentAccessVectors runs Proto's
// contract-tests/hive_directory_access_state.json against Hive's answers.
func TestAgentAccessVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/hive_directory_access_state.json")
	must(t, err)
	var file struct {
		Requests []struct {
			ID    string
			Valid bool
			State string `json:"access_state"`
			Body  json.RawMessage
		}
		Transitions []struct {
			ID                string
			Before, After     json.RawMessage
			Request, Response json.RawMessage
		}
	}
	must(t, json.Unmarshal(raw, &file))
	if len(file.Requests) == 0 || len(file.Transitions) != 2 {
		t.Fatal("no vectors")
	}
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"alice"})
		e.tokens["alice"] = hiveauth.Identity{Subject: "248289761001", Username: "alice", Name: "Alice", AuthMethod: hiveauth.AuthMethodOIDC}
		must(t, store.CreateAgent(context.Background(), &domain.Agent{ID: "agt_dev", Name: "example-dev", TeamID: e.teamA.ID}))

		for _, c := range file.Requests {
			// Start from the other state, to see that a refusal changes nothing.
			from := stateDisabled
			if c.State == stateDisabled {
				from = stateActive
			}
			e.setAccess(http.StatusOK, "alice", "agt_dev", from)
			before := e.storedAccess("agt_dev")
			code, out := e.do(http.MethodPut, accessPath("agt_dev"), "alice", c.Body)
			if !c.Valid {
				if code != http.StatusBadRequest || e.storedAccess("agt_dev") != before {
					t.Errorf("%s: %d %s, stored %+v; want 400 and no change", c.ID, code, out, e.storedAccess("agt_dev"))
				}
				continue
			}
			var resp hivev1.SetAgentAccessResponse
			must(t, wire.Unmarshal(out, &resp))
			if code != http.StatusOK || resp.GetAccessState().String() != c.State || accessStateName(e.storedAccess("agt_dev").State) != c.State {
				t.Errorf("%s: %d %s", c.ID, code, out)
			}
		}

		// directory returns the agent's and the person's state, and the ETag.
		directory := func() (agent, person hivev1.AgentAccessState, etag string) {
			var dir hivev1.PrincipalDirectory
			must(t, wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/directory/principals", "alice", nil), &dir))
			for _, p := range dir.GetPrincipals() {
				switch p.GetPrincipal() {
				case "agt_dev":
					agent = p.GetAgentAccessState()
				case "248289761001":
					person = p.GetAgentAccessState()
				}
			}
			return agent, person, dir.GetEtag()
		}
		record := func() *hivev1.AgentRecord {
			var r hivev1.AgentRecord
			must(t, wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/agt_dev", "alice", nil), &r))
			return &r
		}
		vectorState := func(body json.RawMessage) hivev1.AgentAccessState {
			var d hivev1.PrincipalDirectory
			must(t, wire.Unmarshal(body, &d))
			return d.GetPrincipals()[0].GetAgentAccessState()
		}
		e.setAccess(http.StatusOK, "alice", "agt_dev", stateActive)
		for i, tr := range file.Transitions {
			e.power("agt_dev", i == 0) // the vectors' switch: on, then off
			was, person, etag := directory()
			if was != vectorState(tr.Before) || person != 0 {
				t.Errorf("%s: before = %v, person %v", tr.ID, was, person)
			}
			recordBefore := record()
			out := e.expect(http.StatusOK, http.MethodPut, accessPath("agt_dev"), "alice", tr.Request)
			var got, want hivev1.SetAgentAccessResponse
			must(t, wire.Unmarshal(out, &got))
			must(t, wire.Unmarshal(tr.Response, &want))
			if at := got.GetChangedAt().AsTime(); time.Since(at) > time.Minute {
				t.Errorf("%s: changed_at = %v", tr.ID, at)
			}
			got.ChangedAt, want.ChangedAt = nil, nil
			if !proto.Equal(&got, &want) {
				t.Errorf("%s: response = %v, want %v", tr.ID, &got, &want)
			}
			now, person, newTag := directory()
			if now != vectorState(tr.After) || person != 0 || newTag == etag {
				t.Errorf("%s: after = %v, person %v, etag %s -> %s", tr.ID, now, person, etag, newTag)
			}
			if rr := e.getDirectory("/v1/directory/principals", "alice", `"`+etag+`"`); rr.Code != http.StatusOK {
				t.Errorf("%s: the old ETag still answers %d", tr.ID, rr.Code)
			}
			after := record()
			if after.GetAccessState() != now || !proto.Equal(after.GetSwitch(), recordBefore.GetSwitch()) || after.GetSwitch().GetEnabled() != (i == 0) {
				t.Errorf("%s: record %v -> %v", tr.ID, recordBefore, after)
			}
		}
		// Users have no key at all, agents always one.
		var plain struct{ Principals []map[string]any }
		must(t, json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/directory/principals", "alice", nil), &plain))
		for _, p := range plain.Principals {
			if _, has := p["agent_access_state"]; has != (p["kind"] == "agent") {
				t.Errorf("principal %v", p)
			}
		}
	})
}

func TestAgentAccess_Bodies(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	id := e.agentA.ID
	for body, want := range map[string]int{
		`{"access_state":"disabled"}`:                     200,
		`{"accessState":"active"}`:                        200,
		`{"access_state":2,"later":1}`:                    200,
		`{"access_state":"Disabled"}`:                     400,
		`{"access_state":""}`:                             400,
		`{"access_state":"disabled","reason":"a\u0000b"}`: 400,
		`{"access_state":"disabled","reason":"` + strings.Repeat("x", maxAccessReason+1) + `"}`: 422,
	} {
		e.expect(want, http.MethodPut, accessPath(id), "root-tok", json.RawMessage(body))
	}
	list := decodeJSON[[]map[string]any](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents", "root-tok", nil))
	for _, a := range list {
		want := stateActive
		if a["ID"] == id {
			want = accessStateName(e.storedAccess(id).State)
		}
		if a["access_state"] != want {
			t.Errorf("%v: access_state = %v, want %s", a["ID"], a["access_state"], want)
		}
	}
}
