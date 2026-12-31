// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/postgres"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/policy"
)

const setupPath = "/v1/policy/setup-grants/"

// setupPolicy has a policy administrator, a delegated one, and a permission by
// hand for service-flow on team-hand only.
const setupPolicy = `{
  "hive": [
    {"team": "*", "principals": ["user:root"], "capabilities": ["policy:admin"]},
    {"team": "*", "principals": ["user:manager"], "capabilities": ["policy:manage", "policy:read"]},
    {"team": "team-hand", "principals": ["agent:service-hand"], "capabilities": ["provisioning:delegate"]},
    {"team": "*", "principals": ["user:person-1"], "capabilities": ["agent:manage", "team:manage", "role:write", "team:read"]}
  ]}`

// setupEnv is provEnv with setupPolicy. team-a and team-b are older than any
// opt-in.
func setupEnv(t *testing.T, store domain.Store) *provEnv {
	t.Helper()
	e := newProvEnv(t, store)
	pol, err := policy.Parse([]byte(setupPolicy))
	must(t, err)
	e.policy.p = pol
	return e
}

func (e *provEnv) team(id string) {
	e.t.Helper()
	must(e.t, e.store.CreateTeam(context.Background(), &domain.Team{ID: id, Name: id}))
}

// setup calls a setup grant route and requires the status.
func (e *provEnv) setup(caller string, want int, method, path string, body any) map[string]any {
	e.t.Helper()
	status, out := e.call(caller, method, setupPath+path, body)
	if status != want {
		e.t.Fatalf("%s %s by %s: HTTP %d %v, want %d", method, path, caller, status, out, want)
	}
	return out
}

func (e *provEnv) rulesRevision() any {
	e.t.Helper()
	return e.setup("user:root", http.StatusOK, http.MethodGet, "rules", nil)["revision"]
}

func (e *provEnv) enable(key, service string, ops ...string) map[string]any {
	e.t.Helper()
	return e.setup("user:root", http.StatusOK, http.MethodPost, "rules/enable",
		obj{"idempotency_key": key, "service_principal": service, "operations": ops, "base_revision": e.rulesRevision()})
}

func (e *provEnv) activeGrants(query string) []string {
	e.t.Helper()
	list, _ := e.setup("user:root", http.StatusOK, http.MethodGet, "grants?"+query, nil)["grants"].([]any)
	var out []string
	for _, g := range list {
		m := g.(map[string]any)
		out = append(out, fmt.Sprintf("%v %v %v", m["service_principal"], m["operation"], m["team_id"]))
	}
	return out
}

// newProject provisions a project on a team; the project key is also its name.
func (e *provEnv) newProject(caller, team, key string) (int, any) {
	e.t.Helper()
	c := execCtx("run-1")
	c["team_id"] = team
	status, out := e.call(caller, http.MethodPost, "/v1/provisioning/projects",
		obj{"context": c, "idempotency_key": key, "project": obj{"name": key, "team_id": team}})
	return status, out["code"]
}

func (e *provEnv) expectProject(want int, caller, team, key string) {
	e.t.Helper()
	status, code := e.newProject(caller, team, key)
	if status != want || (want == http.StatusForbidden && code != "PROVISIONING_ERROR_CODE_DELEGATION_DENIED") {
		e.t.Errorf("project %s on %s by %s: HTTP %d %v, want %d", key, team, caller, status, code, want)
	}
}

// forEachReopenable runs fn on each database, with a function that opens it
// again as a restarted daemon does.
func forEachReopenable(t *testing.T, fn func(t *testing.T, store domain.Store, reopen func() domain.Store)) {
	run := func(t *testing.T, open func() (domain.Store, error)) {
		opened := func() domain.Store {
			s, err := open()
			must(t, err)
			t.Cleanup(func() { s.Close() })
			return s
		}
		first := opened()
		fn(t, first, func() domain.Store { must(t, first.Close()); return opened() })
	}
	t.Run("sqlite", func(t *testing.T) {
		path := sqlitetest.Path(t)
		run(t, func() (domain.Store, error) { return sqlite.Open(path) })
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("HIVE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("set HIVE_TEST_POSTGRES_DSN to run PostgreSQL tests")
		}
		db, err := sql.Open("pgx", dsn)
		must(t, err)
		_, err = db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
		db.Close()
		must(t, err)
		run(t, func() (domain.Store, error) { return postgres.Open(dsn) })
	})
}

// TestDisableAutoSetupKeepsIssuedGrants: disabling stops new grants only. Issued
// ones work after a restart until they are revoked, one at a time or in bulk; a
// retry can't bring them back, and permissions given by hand never change.
func TestDisableAutoSetupKeepsIssuedGrants(t *testing.T) {
	forEachReopenable(t, func(t *testing.T, store domain.Store, reopen func() domain.Store) {
		e := setupEnv(t, store)
		op := domain.SetupOpProjectCreate
		e.expectProject(http.StatusForbidden, "service-hand", "team-a", "early") // off by default
		e.enable("on", "service-hand", op)
		for _, team := range []string{"team-1", "team-2", "team-3"} {
			e.team(team)
			e.expectProject(http.StatusCreated, "service-hand", team, "p-"+team)
		}
		e.expectProject(http.StatusForbidden, "service-hand", "team-a", "older-team")
		e.team("team-hand")
		e.expectProject(http.StatusCreated, "service-hand", "team-hand", "by-hand")
		out := e.setup("user:root", http.StatusOK, http.MethodPost, "rules/disable", obj{"idempotency_key": "off", "service_principal": "service-hand", "operations": []string{op}})
		rule := out["rules"].([]any)[0].(map[string]any)
		if rule["state"] != "SETUP_GRANT_RULE_STATE_DISABLED" || rule["active_grant_count"] != 3.0 {
			t.Errorf("disabled rule %v, want 3 active grants: the permission by hand is none", rule)
		}

		// The daemon starts again on the same database.
		e.srv.Close()
		pol := e.policy
		again := &provEnv{t: t, store: reopen(), nexus: e.nexus, nodeURL: e.nodeURL, policy: pol, ids: map[string]string{}}
		again.srv = serveProvisioning(t, again)
		e = again

		e.team("team-late")
		e.expectProject(http.StatusForbidden, "service-hand", "team-late", "late")
		for _, team := range []string{"team-1", "team-2", "team-3"} {
			e.expectProject(http.StatusCreated, "service-hand", team, "after-"+team)
		}
		if got := e.activeGrants("service_principal=service-hand"); len(got) != 3 {
			t.Errorf("active grants %q, want 3", got)
		}

		e.setup("user:root", http.StatusOK, http.MethodPost, "grants/revoke", obj{"service_principal": "service-hand", "operation": op, "team_id": "team-1"})
		e.expectProject(http.StatusForbidden, "service-hand", "team-1", "p-team-1") // a replay
		e.expectProject(http.StatusCreated, "service-hand", "team-2", "still-2")
		if out := e.setup("user:root", http.StatusOK, http.MethodPost, "grants/bulk-revoke",
			obj{"service_principal": "service-hand", "operations": []string{op}, "all_teams": true}); out["revoked_count"] != 2.0 {
			t.Errorf("bulk revocation: %v, want 2", out)
		}
		e.enable("on-again", "service-hand", op)
		for _, team := range []string{"team-1", "team-2", "team-3"} {
			e.expectProject(http.StatusForbidden, "service-hand", team, "p-"+team)
			e.expectProject(http.StatusForbidden, "service-hand", team, "retry-"+team)
		}
		e.expectProject(http.StatusCreated, "service-hand", "team-hand", "by-hand-still")
		if got := e.activeGrants(""); len(got) != 0 {
			t.Errorf("active grants %q, want none", got)
		}
		if got := e.activeGrants("include_revoked=true"); len(got) != 3 {
			t.Errorf("grants %q, want the 3 revoked ones", got)
		}
	})
}

// setupCall is a call of one route with everything its operation needs.
type setupCall struct {
	op, path string
	body     obj
}

func setupCalls(e *provEnv) []setupCall {
	return []setupCall{
		{domain.SetupOpPreview, "preview", obj{"context": obj{"actor_issuer": testIssuer, "actor_subject": "person-1", "team_id": "team-new"}, "project_name": "comet", "requested_audience": "AUDIENCE_SCOPE_TEAM"}},
		{domain.SetupOpProjectCreate, "projects", obj{"idempotency_key": "k-project", "project": obj{"name": "orbit", "team_id": "team-new"}}},
		{domain.SetupOpRoleCreate, "roles", obj{"idempotency_key": "k-role", "role": obj{"name": "dev", "owner_team_id": "team-new"}}},
		{domain.SetupOpAgentCreate, "agents", obj{"idempotency_key": "k-agent", "agent": obj{"id": "agt-1", "name": "agt-1", "team_id": "team-new"}}},
		{domain.SetupOpAgentRuntime, "agents/agt-1/runtime", obj{"idempotency_key": "k-rt", "agent_id": "agt-1",
			"drives": []obj{{"role": "state", "size": "10G", "mount_path": "/state"}}, "wake_spec": obj{"cores": 2, "memory_gib": 4}}},
		{domain.SetupOpAgentCleanup, "agents/agt-1/conditional-delete", e.cleanAgent("k-clean", "agt-1", "k-agent")},
		{domain.SetupOpProjectCleanup, "projects/prj-1/conditional-delete", obj{"idempotency_key": "k-clean-p", "project_id": "prj-1", "expected_idempotency_key": "k-project", "expected_revision": "1"}},
	}
}

func (e *provEnv) onNewTeam(c setupCall) (int, map[string]any) {
	e.t.Helper()
	if c.body["context"] == nil {
		ctx := execCtx("run-1")
		ctx["team_id"] = "team-new"
		c.body["context"] = ctx
	}
	return e.call("service-flow", http.MethodPost, "/v1/provisioning/"+c.path, c.body)
}

// TestAutoSetupGranularOpsNoWildcardOrBroadDelegate: each operation opens its own
// route and no other.
func TestAutoSetupGranularOpsNoWildcardOrBroadDelegate(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := setupEnv(t, store)
		calls := setupCalls(e)
		if len(calls) != len(domain.SetupGrantOperations()) {
			t.Fatalf("%d calls for %d operations", len(calls), len(domain.SetupGrantOperations()))
		}
		// One service per operation, so that each has exactly one.
		for i, c := range calls {
			e.enable(c.op, fmt.Sprintf("service-%d", i), c.op)
		}
		e.team("team-new")
		for i := range calls {
			for j, c := range calls {
				if i == j {
					continue
				}
				c.body["operation"] = calls[i].op // a claim in the body counts for nothing
				if c.body["context"] == nil {
					ctx := execCtx("run-1")
					ctx["team_id"] = "team-new"
					c.body["context"] = ctx
				}
				status, out := e.call(fmt.Sprintf("service-%d", i), http.MethodPost, "/v1/provisioning/"+c.path, c.body)
				if status != http.StatusForbidden || out["code"] != "PROVISIONING_ERROR_CODE_DELEGATION_DENIED" {
					t.Errorf("%s with only %s: HTTP %d %v, want 403", c.path, calls[i].op, status, out)
				}
				delete(c.body, "operation")
			}
		}
		if got := e.activeGrants(""); len(got) != 0 {
			t.Fatalf("refused calls left grants %q", got)
		}

		e2 := domain.SetupGrantOperations()
		e.enable("all", "service-flow", e2...)
		e.team("team-newer")
		// team-new is older than this opt-in.
		if status, _ := e.onNewTeam(calls[1]); status != http.StatusForbidden {
			t.Errorf("team older than the opt-in: HTTP %d, want 403", status)
		}
		for i, c := range calls {
			raw := strings.NewReplacer("team-new", "team-newer")
			c.body = renameIn(c.body, raw)
			ctx, _ := c.body["context"].(obj)
			if ctx == nil {
				ctx = execCtx("run-1")
			}
			ctx["team_id"] = "team-newer"
			c.body["context"] = ctx
			status, out := e.call("service-flow", http.MethodPost, "/v1/provisioning/"+c.path, c.body)
			if status >= 300 {
				t.Fatalf("%s with its operation: HTTP %d %v", c.path, status, out)
			}
			e.learn(out)
			if got := e.activeGrants("service_principal=service-flow"); len(got) != i+1 {
				t.Errorf("after %s: grants %q, want %d", c.path, got, i+1)
			}
		}
		if got := e.activeGrants("team_id=team-newer&operation=" + domain.SetupOpAgentRuntime); len(got) != 1 {
			t.Errorf("runtime grants %q, want 1", got)
		}

		// With all operations on, everything else stays closed.
		for _, path := range []string{"/v1/provisioning/teams", "/v1/provisioning/agents/agt-1/enrollment"} {
			status, out := e.call("service-flow", http.MethodPost, path, obj{"context": func() obj {
				c := execCtx("run-1")
				c["team_id"] = "team-newer"
				return c
			}(), "idempotency_key": "k-x", "agent_id": "agt-1", "team": obj{"name": "sneaky"}})
			if status != http.StatusForbidden || out["code"] != "PROVISIONING_ERROR_CODE_DELEGATION_DENIED" {
				t.Errorf("%s: HTTP %d %v, want 403", path, status, out)
			}
		}
		e.expectProject(http.StatusForbidden, "service-other", "team-newer", "other-service")
		e.expectProject(http.StatusForbidden, "user:service-flow", "team-newer", "person-with-the-name")
		for _, team := range []string{"*", "team-*", "team-?", "unknown"} {
			e.expectProject(http.StatusForbidden, "service-flow", team, "wild")
		}
		for _, op := range []string{"provisioning:delegate", "provisioning:*", "provisioning:delegate_*", "*", "agent:worker-enroll", "policy:admin", ""} {
			e.setup("user:root", http.StatusBadRequest, http.MethodPost, "rules/enable",
				obj{"idempotency_key": "bad", "service_principal": "service-flow", "operations": []string{op}, "base_revision": e.rulesRevision()})
		}
		for _, name := range []string{"", "*", "service-*", "group:services", "agent:service-flow"} {
			e.setup("user:root", http.StatusBadRequest, http.MethodPost, "rules/enable",
				obj{"idempotency_key": "bad", "service_principal": name, "operations": []string{domain.SetupOpPreview}, "base_revision": e.rulesRevision()})
		}
		e.setup("user:root", http.StatusBadRequest, http.MethodPost, "grants/revoke",
			obj{"service_principal": "service-flow", "operation": domain.SetupOpPreview, "team_id": "*"})
	})
}

// renameIn replaces names in the strings of a body.
func renameIn(b obj, r *strings.Replacer) obj {
	out := obj{}
	for k, v := range b {
		switch x := v.(type) {
		case string:
			v = r.Replace(x)
		case obj:
			v = renameIn(x, r)
		}
		out[k] = v
	}
	return out
}

// A person without the rights leaves no grant, and is checked on a retry too.
func TestAutoSetupChecksPersonFirst(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := setupEnv(t, store)
		e.enable("on", "service-flow", domain.SetupGrantOperations()...)
		e.team("team-new")
		allowed := e.policy.p
		weak, err := policy.Parse([]byte(strings.Replace(setupPolicy, `"agent:manage", "team:manage", "role:write", "team:read"`, `"memory:read"`, 1)))
		must(t, err)
		e.policy.p = weak
		for _, c := range setupCalls(e) {
			if status, out := e.onNewTeam(c); status != http.StatusForbidden {
				t.Errorf("%s: HTTP %d %v, want 403", c.path, status, out)
			}
		}
		if got := e.activeGrants(""); len(got) != 0 {
			t.Errorf("grants %q, want none", got)
		}
		e.policy.p = allowed
		// The name of a protected agent: refused by the check in the write.
		c := execCtx("run-1")
		c["team_id"] = "team-new"
		if status, out := e.call("service-flow", http.MethodPost, "/v1/provisioning/agents", obj{
			"context": c, "idempotency_key": "k-bad", "agent": obj{"id": "service-hand", "name": "service-hand", "team_id": "team-new"},
		}); status != http.StatusForbidden || len(e.activeGrants("")) != 0 {
			t.Errorf("protected agent: HTTP %d %v, grants %q; want 403 and none", status, out, e.activeGrants(""))
		}
		e.expectProject(http.StatusCreated, "service-flow", "team-new", "retry")
		e.policy.p = weak
		e.expectProject(http.StatusForbidden, "service-flow", "team-new", "retry")
	})
}

// TestAutoSetupAdminsOnly: only policy:manage and policy:admin manage setup
// grants. Enabling
// needs the current revision; stopping never waits for it.
func TestAutoSetupAdminsOnly(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := setupEnv(t, store)
		op := domain.SetupOpProjectCreate
		body := func(key string, more obj) obj {
			b := obj{"idempotency_key": key, "service_principal": "service-flow", "operations": []string{op}}
			for k, v := range more {
				b[k] = v
			}
			return b
		}
		routes := []struct {
			method, path string
			body         obj
		}{
			{http.MethodGet, "rules", nil},
			{http.MethodGet, "grants", nil},
			{http.MethodPost, "rules/enable", body("k", obj{"base_revision": "0"})},
			{http.MethodPost, "rules/disable", body("k", nil)},
			{http.MethodPost, "grants/revoke", obj{"service_principal": "service-flow", "operation": op, "team_id": "team-a"}},
			{http.MethodPost, "grants/bulk-revoke", obj{"service_principal": "service-flow", "operations": []string{op}, "all_teams": true}},
		}
		for _, caller := range []string{"user:person-1", "service-flow", "service-hand"} {
			for _, r := range routes {
				e.setup(caller, http.StatusForbidden, r.method, r.path, r.body)
			}
			e.setup(caller, http.StatusForbidden, http.MethodPost, "rules/enable", obj{}) // before the body is looked at
		}
		if rev := e.rulesRevision(); rev != "0" {
			t.Fatalf("revision %v after refused calls, want 0", rev)
		}

		e.setup("user:root", http.StatusBadRequest, http.MethodPost, "rules/enable", body("k", nil))
		first := e.setup("user:manager", http.StatusOK, http.MethodPost, "rules/enable", body("k", obj{"base_revision": "0"}))
		by, _ := first["rules"].([]any)[0].(map[string]any)["updated_by"].(map[string]any)
		if first["revision"] != "1" || by["id"] != "manager" || by["kind"] != "user" {
			t.Errorf("enabled: %v", first)
		}
		e.team("team-new")
		e.expectProject(http.StatusCreated, "service-flow", "team-new", "p")

		stale := e.setup("user:root", http.StatusConflict, http.MethodPost, "rules/enable", body("k2", obj{"base_revision": "0"}))
		if stale["code"] != "PROVISIONING_ERROR_CODE_POLICY_REVISION_STALE" {
			t.Errorf("stale enable: %v", stale)
		}
		stale = e.setup("user:root", http.StatusConflict, http.MethodPost, "rules/disable", body("k3", obj{"base_revision": "0"}))
		if stale["code"] != "PROVISIONING_ERROR_CODE_POLICY_REVISION_STALE" {
			t.Errorf("stale disable: %v", stale)
		}
		if out := e.setup("user:manager", http.StatusConflict, http.MethodPost, "rules/disable", body("k", nil)); out["code"] != "PROVISIONING_ERROR_CODE_IDEMPOTENCY_CONFLICT" {
			t.Errorf("key used twice: %v", out)
		}
		// Neither needs a revision.
		e.setup("user:manager", http.StatusOK, http.MethodPost, "rules/disable", body("off", nil))
		e.setup("user:manager", http.StatusOK, http.MethodPost, "grants/revoke", obj{"service_principal": "service-flow", "operation": op, "team_id": "team-new"})
		e.setup("user:root", http.StatusNotFound, http.MethodPost, "grants/revoke", obj{"service_principal": "service-flow", "operation": op, "team_id": "team-a"})
		for _, targets := range []obj{{}, {"all_teams": true, "team_ids": []string{"team-new"}}, {"all_teams": true, "operations": []string{}}} {
			e.setup("user:root", http.StatusBadRequest, http.MethodPost, "grants/bulk-revoke", body("", targets))
		}
		// A replay has the first answer, whatever happened since.
		replay := e.setup("user:manager", http.StatusOK, http.MethodPost, "rules/enable", body("k", obj{"base_revision": "0"}))
		if fmt.Sprint(replay) != fmt.Sprint(first) {
			t.Errorf("replay %v, want %v", replay, first)
		}
		e.expectProject(http.StatusForbidden, "service-flow", "team-new", "p2")
	})
}

// Grants are listed in pages.
func TestSetupGrantPages(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := setupEnv(t, store)
		e.enable("on", "service-flow", domain.SetupOpProjectCreate)
		for i := range 5 {
			team := fmt.Sprintf("team-%d", i)
			e.team(team)
			e.expectProject(http.StatusCreated, "service-flow", team, "p-"+team)
		}
		token, teams := "", []string{}
		for range 4 {
			out := e.setup("user:root", http.StatusOK, http.MethodGet, "grants?limit=2&page_token="+token, nil)
			list, _ := out["grants"].([]any)
			for _, g := range list {
				teams = append(teams, g.(map[string]any)["team_id"].(string))
			}
			if token, _ = out["next_page_token"].(string); token == "" {
				break
			}
		}
		if got := strings.Join(teams, " "); got != "team-0 team-1 team-2 team-3 team-4" {
			t.Errorf("pages have %s", got)
		}
		e.setup("user:root", http.StatusBadRequest, http.MethodGet, "grants?page_token=x", nil)
	})
}
