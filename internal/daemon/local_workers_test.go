// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

func newLocalWorkersEnv(t *testing.T, localMode bool) *dbPolicyEnv {
	t.Helper()
	e := newDBPolicyEnv(t, nil)
	ctx := context.Background()
	for i, r := range []domain.PolicyRule{
		{Principals: []string{"flow"}, Capabilities: []string{"agent:manage"}},
		{Principals: []string{"human-sub"}, Capabilities: []string{"*"}},
		{Principals: []string{"local-worker-*"}, Capabilities: []string{"task:read"}},
		{Principals: []string{"local-worker-root"}, Capabilities: []string{"policy:admin"}},
		{Principals: []string{"delegate"}, Capabilities: []string{"policy:manage"}},
	} {
		r.ID, r.Team = NewID("pr")+string(rune('0'+i)), "*"
		if err := e.store.CreatePolicyRule(ctx, &r); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.prov.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	e.tokens["flow-tok"] = hiveauth.Identity{Subject: "flow", Username: "flow", AuthMethod: "api_key", Scopes: []string{"agent:manage"}}
	e.tokens["human-tok"] = hiveauth.Identity{Subject: "human-sub", Username: "localuser", AuthMethod: "oidc"}
	e.tokens["delegate-tok"] = hiveauth.Identity{Subject: "delegate", Username: "delegate", AuthMethod: "oidc"}
	cfg := ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, Health: NewHealthService(), Store: e.store, LocalHumanSub: "human-sub",
	}
	if localMode {
		cfg.LocalWorkers = &domain.LocalMode{WorkerPrefix: "local-worker-", WorkerTeamID: e.teamA.ID}
	}
	e.srv = NewServer(cfg)
	return e
}

func keyFor(principal string, scopes ...string) map[string]any {
	return map[string]any{"name": principal, "principal": principal, "scopes": scopes}
}

func TestLocalWorkers_KeyRegistersAgent(t *testing.T) {
	e := newLocalWorkersEnv(t, true)
	ctx := context.Background()
	const worker = "local-worker-wi-1"

	// Flow cleans up by principal, even when nothing was ever minted.
	if out := e.expect(http.StatusOK, http.MethodGet, "/v1/api-keys?principal="+worker, "flow-tok", nil); string(out) != "[]\n" {
		t.Errorf("keys of an unknown worker = %s", out)
	}
	for range 2 {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "flow-tok", keyFor(worker, "task:read"))
	}
	if a, err := e.store.GetAgent(ctx, worker); err != nil || a.TeamID != e.teamA.ID {
		t.Errorf("agent = %+v, %v", a, err)
	}

	// Every other check still applies, and a refused key registers nobody.
	for _, c := range []struct {
		name, token string
		body        map[string]any
	}{
		{"unscoped", "flow-tok", keyFor("local-worker-a")},
		{"privileged scope", "flow-tok", keyFor("local-worker-a", "policy:admin")},
		{"privileged principal", "flow-tok", keyFor("local-worker-root", "task:read")},
		{"other name", "flow-tok", keyFor("worker-a", "task:read")},
		{"prefix alone", "flow-tok", keyFor("local-worker-", "task:read")},
		{"odd characters", "flow-tok", keyFor("local-worker-*", "task:read")},
		{"the human", "flow-tok", keyFor("human-sub", "task:read")},
		{"no agent:manage", "delegate-tok", keyFor("local-worker-a", "task:read")},
	} {
		if code, out := e.do(http.MethodPost, "/v1/api-keys", c.token, c.body); code != http.StatusForbidden {
			t.Errorf("%s: %d %s", c.name, code, out)
		}
		if _, err := e.store.GetAgent(ctx, c.body["principal"].(string)); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: agent lookup = %v", c.name, err)
		}
	}
}

func TestLocalWorkers_KeySetsRuntime(t *testing.T) {
	e := newLocalWorkersEnv(t, true)
	ctx := context.Background()
	const worker = "local-worker-wi-1"
	withRuntime := func(body map[string]any, runtime string) map[string]any {
		body["runtime"] = runtime
		return body
	}
	expectRuntime := func(name, want string) {
		t.Helper()
		if a, err := e.store.GetAgent(ctx, worker); err != nil || a.Runtime != want || a.TeamID != e.teamA.ID {
			t.Errorf("%s: agent = %+v, %v, want runtime %q", name, a, err, want)
		}
	}
	for _, c := range []struct {
		name string
		body map[string]any
		want string
	}{
		{"new worker without runtime", keyFor(worker, "task:read"), ""},
		{"runtime added", withRuntime(keyFor(worker, "task:read"), " acp "), "acp"},
		{"runtime changed", withRuntime(keyFor(worker, "task:read"), "openai"), "openai"},
		{"omitted", keyFor(worker, "task:read"), "openai"},
		{"blank", withRuntime(keyFor(worker, "task:read"), "  "), "openai"},
	} {
		e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "flow-tok", c.body)
		expectRuntime(c.name, c.want)
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "flow-tok", withRuntime(keyFor("local-worker-wi-2", "task:read"), "acp"))
	if a, err := e.store.GetAgent(ctx, "local-worker-wi-2"); err != nil || a.Runtime != "acp" {
		t.Errorf("new worker with runtime = %+v, %v", a, err)
	}

	// A refused key changes nothing.
	expired := withRuntime(keyFor(worker, "task:read"), "acp")
	expired["expires_at"] = "2020-01-01T00:00:00Z"
	for _, c := range []struct {
		name, token string
		body        map[string]any
		want        int
	}{
		{"unscoped", "flow-tok", withRuntime(keyFor(worker), "acp"), http.StatusForbidden},
		{"privileged scope", "flow-tok", withRuntime(keyFor(worker, "policy:admin"), "acp"), http.StatusForbidden},
		{"no agent:manage", "delegate-tok", withRuntime(keyFor(worker, "task:read"), "acp"), http.StatusForbidden},
		{"expired", "flow-tok", expired, http.StatusBadRequest},
	} {
		if code, out := e.do(http.MethodPost, "/v1/api-keys", c.token, c.body); code != c.want {
			t.Errorf("%s: %d %s", c.name, code, out)
		}
		expectRuntime(c.name, "openai")
	}

	e.expectRuntimeRefused("other-agent")
}

// expectRuntimeRefused checks that a key for principal, a new agent that is not
// a local worker, is refused with a runtime but not with a blank one.
func (e *dbPolicyEnv) expectRuntimeRefused(principal string) {
	e.t.Helper()
	ctx := context.Background()
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: principal, Name: principal, TeamID: e.teamA.ID, Runtime: "go-adk"}); err != nil {
		e.t.Fatal(err)
	}
	body := keyFor(principal, "task:read")
	body["runtime"] = "acp"
	e.expect(http.StatusBadRequest, http.MethodPost, "/v1/api-keys", "flow-tok", body)
	if keys, err := e.store.ListAPIKeys(ctx, principal); err != nil || len(keys) != 0 {
		e.t.Errorf("keys after the refusal = %d, %v", len(keys), err)
	}
	body["runtime"] = " "
	e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "flow-tok", body)
	if a, err := e.store.GetAgent(ctx, principal); err != nil || a.Runtime != "go-adk" {
		e.t.Errorf("agent = %+v, %v", a, err)
	}
}

func TestLocalWorkers_OnlyInLocalMode(t *testing.T) {
	e := newLocalWorkersEnv(t, false)
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/api-keys", "flow-tok", keyFor("local-worker-wi-1", "task:read"))
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/api-keys?principal=local-worker-wi-1", "flow-tok", nil)
	e.expectRuntimeRefused("local-worker-wi-1")
}

// TestLocalHuman_NameIsReserved covers an agent that is named like the human's
// sub, with a key made offline, on a server without local mode.
func TestLocalHuman_NameIsReserved(t *testing.T) {
	e := newLocalWorkersEnv(t, false)
	e.tokens["key-tok"] = hiveauth.Identity{Subject: "human-sub", Username: "human-sub", AuthMethod: "api_key"}
	e.tokens["namesake-tok"] = hiveauth.Identity{Subject: "other", Username: "localuser", AuthMethod: "oidc"}
	e.expect(http.StatusOK, http.MethodGet, "/v1/policy", "human-tok", nil)
	e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/policy", "key-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/policy", "namesake-tok", nil)
}

func TestPolicyAPI_PrefixPrincipals(t *testing.T) {
	e := newLocalWorkersEnv(t, true)
	rule := func(p string) map[string]any {
		return map[string]any{"team": "*", "principals": []string{p}, "capabilities": []string{"task:read"}}
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "delegate-tok", rule("agent-*"))
	e.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/rules", "delegate-tok", rule("human-*"))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "human-tok", rule("human-*"))
	e.expect(http.StatusBadRequest, http.MethodPost, "/v1/policy/rules", "human-tok", rule("a*b"))
	e.expect(http.StatusBadRequest, http.MethodPost, "/v1/policy/groups", "human-tok", map[string]any{"name": "g", "members": []string{"a*"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/groups", "human-tok", map[string]any{"name": "g"})
	e.expect(http.StatusBadRequest, http.MethodPost, "/v1/policy/groups/g/members", "human-tok", map[string]any{"principal": "a*"})
}
