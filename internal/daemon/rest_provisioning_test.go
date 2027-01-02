// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/policy"
)

const testIssuer = "https://id.example.test"

type fixedPolicy struct{ p *policy.Policy }

func (f *fixedPolicy) Current() *policy.Policy { return f.p }

// keyedNexus serves the keyed drive routes. It remembers keys as Nexus does.
type keyedNexus struct {
	mu      sync.Mutex
	drives  map[string]string // child key -> drive ID
	deleted []string
	// loseAnswers creates the drive and then drops the connection.
	loseAnswers bool
	inUse       bool
	old         bool
	refuse      string
}

// set changes n between requests.
func (n *keyedNexus) set(change func(*keyedNexus)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	change(n)
}

// created returns the drives by child key.
func (n *keyedNexus) created() map[string]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return maps.Clone(n.drives)
}

// removed returns the IDs of the deleted drives.
func (n *keyedNexus) removed() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.deleted)
}

func (n *keyedNexus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	fail := func(status int, code string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"code":"PROVISIONING_ERROR_CODE_%s","message":"no"}`, code)
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	key, _ := body["idempotency_key"].(string)
	switch {
	case n.old:
		w.WriteHeader(http.StatusNotFound)
	case r.URL.Path == "/v1/keyed/drives":
		if n.refuse != "" {
			fail(http.StatusUnprocessableEntity, n.refuse)
			return
		}
		id, ok := n.drives[key]
		if !ok {
			id = fmt.Sprintf("drv-%d", len(n.drives)+1)
			n.drives[key] = id
		}
		if n.loseAnswers {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"drive":{"id":%q},"revision":"1"}`, id)
	case strings.HasSuffix(r.URL.Path, "/conditional-delete"):
		id, _ := body["drive_id"].(string)
		expected, _ := body["expected_idempotency_key"].(string)
		switch {
		case n.drives[expected] != id || body["expected_revision"] != "1":
			fail(http.StatusConflict, "RESOURCE_CHANGED")
		case n.inUse:
			fail(http.StatusConflict, "RESOURCE_IN_USE")
		default:
			n.deleted = append(n.deleted, id)
			fmt.Fprintf(w, `{"drive_id":%q}`, id)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type fakeEnrollments struct {
	confirmed bool
	calls     int
}

func (f *fakeEnrollments) RevokeForCleanup(context.Context, string, string) (bool, error) {
	f.calls++
	return f.confirmed, nil
}

// provEnv is a Hive with team-a and team-b, both with person-1.
type provEnv struct {
	t       *testing.T
	store   domain.Store
	nexus   *keyedNexus
	nodeURL string
	srv     *httptest.Server
	policy  *fixedPolicy
	enroll  *fakeEnrollments
	// ids maps the IDs of the vectors to the real ones.
	ids map[string]string
	// events counts the event steps of a vector so far.
	events int
}

const provPolicy = `{
  "groups": {"admins": ["agent:service-other"]},
  "hive": [
    {"team": "team-a", "principals": ["agent:service-flow"], "capabilities": ["provisioning:delegate"]},
    {"team": "*", "principals": ["agent:service-other", "group:admins", "user:admin"], "capabilities": ["*"]},
    {"team": "team-?", "principals": ["user:person-1"], "capabilities": ["agent:manage", "team:manage", "role:write"]}
    %s
  ]}`

func parsePolicy(t *testing.T, extra string) *policy.Policy {
	t.Helper()
	p, err := policy.Parse([]byte(fmt.Sprintf(provPolicy, extra)))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func newProvEnv(t *testing.T, store domain.Store, change ...func(*ServerConfig)) *provEnv {
	t.Helper()
	ctx := context.Background()
	e := &provEnv{t: t, store: store, nexus: &keyedNexus{drives: map[string]string{}}, policy: &fixedPolicy{parsePolicy(t, "")}, ids: map[string]string{}}
	for _, id := range []string{"team-a", "team-b"} {
		must(t, store.CreateTeam(ctx, &domain.Team{ID: id, Name: id}))
		must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: id, Kind: domain.MemberKindUser, Principal: "person-1", Username: "person-one"}))
	}
	must(t, store.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "person-1", Username: "person-one", LastSeenAt: time.Now()}))
	node := httptest.NewUnstartedServer(e.nexus)
	node.Config.ErrorLog = nil
	node.Start()
	t.Cleanup(node.Close)
	e.nodeURL = node.URL
	e.srv = serveProvisioning(t, e, change...)
	return e
}

// serveProvisioning starts a daemon on the store, policy and node of e.
func serveProvisioning(t *testing.T, e *provEnv, change ...func(*ServerConfig)) *httptest.Server {
	t.Helper()
	client, err := nexus.New(nexus.Config{URL: e.nodeURL})
	must(t, err)
	cfg := ServerConfig{
		Health: NewHealthService(), Store: e.store, Policy: e.policy, BootstrapAdmins: []string{"boot"}, OIDCIssuer: testIssuer,
		Drives:             func(u string) (NexusDrives, error) { return client.ForNode(u) },
		ProvisioningLimits: ProvisioningLimits{Nodes: []ProvisioningNode{{URL: e.nodeURL, ID: "node-1"}}, Shares: []string{"tools"}},
	}
	for _, c := range change {
		c(&cfg)
	}
	mux := buildMux(cfg)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := hiveauth.Identity{Subject: r.Header.Get("X-Caller"), Username: r.Header.Get("X-Caller"), AuthMethod: "mtls"}
		if user, ok := strings.CutPrefix(id.Subject, "user:"); ok {
			id = hiveauth.Identity{Subject: user, Username: map[string]string{"person-1": "person-one"}[user], AuthMethod: "oidc"}
		}
		ctx := hiveauth.ContextWithIdentity(r.Context(), id)
		if node, ok := strings.CutPrefix(id.Subject, "node:"); ok {
			ctx = hiveauth.ContextWithNode(r.Context(), node)
		}
		mux.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// call posts body, with the vectors' IDs replaced, as caller.
func (e *provEnv) call(caller, method, path string, body any) (int, map[string]any) {
	e.t.Helper()
	raw, err := json.Marshal(body)
	must(e.t, err)
	text := string(raw)
	for from, to := range e.ids {
		text = strings.ReplaceAll(text, `"`+from+`"`, `"`+to+`"`)
		path = strings.ReplaceAll(path, "/"+from+"/", "/"+to+"/")
	}
	req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(text))
	must(e.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Caller", caller)
	resp, err := http.DefaultClient.Do(req)
	must(e.t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	b, _ := io.ReadAll(resp.Body)
	if len(b) > 0 {
		if err := json.Unmarshal(b, &out); err != nil {
			e.t.Fatalf("%s %s: %s", method, path, b)
		}
	}
	return resp.StatusCode, out
}

func execCtx(run string) map[string]any {
	return map[string]any{
		"actor_issuer": testIssuer, "actor_subject": "person-1", "team_id": "team-a",
		"plan_id": "plan-1", "run_id": run, "step_id": "step",
	}
}

type obj = map[string]any

func (e *provEnv) flow(path string, body obj) (int, map[string]any) {
	e.t.Helper()
	if body["context"] == nil {
		body["context"] = execCtx("run-1")
	}
	return e.call("service-flow", http.MethodPost, "/v1/provisioning/"+path, body)
}

// ok is flow for a call that must succeed.
func (e *provEnv) ok(path string, body obj) map[string]any {
	e.t.Helper()
	status, out := e.flow(path, body)
	if status >= 300 {
		e.t.Fatalf("%s: HTTP %d %v", path, status, out)
	}
	return out
}

// refused is flow for a call that must be refused with code.
func (e *provEnv) refused(status int, code, path string, body obj) map[string]any {
	e.t.Helper()
	got, out := e.flow(path, body)
	if got != status || out["code"] != "PROVISIONING_ERROR_CODE_"+code {
		e.t.Fatalf("%s: HTTP %d %v, want %d %s", path, got, out, status, code)
	}
	return out
}

func (e *provEnv) project(key, name string) {
	e.t.Helper()
	out := e.ok("projects", obj{"idempotency_key": key, "project": obj{"name": name, "team_id": "team-a"}})
	e.learn(out)
}

func (e *provEnv) agent(key, id string, more obj) {
	e.t.Helper()
	a := obj{"id": id, "name": id, "team_id": "team-a"}
	body := obj{"idempotency_key": key, "agent": a}
	for k, v := range more {
		if k == "lead_id" {
			a[k] = v
		} else {
			body[k] = v
		}
	}
	e.ok("agents", body)
}

func (e *provEnv) cleanAgent(key, id, created string) obj {
	return obj{"idempotency_key": key, "agent_id": id, "expected_idempotency_key": created, "expected_revision": "1"}
}

func (e *provEnv) learn(out map[string]any) {
	if p, ok := out["project"].(map[string]any); ok {
		if id, ok := p["id"].(string); ok {
			e.ids["prj-1"], e.ids["prj_1"] = id, id
		}
	}
}

func normalKey(k string) string { return strings.ToLower(strings.ReplaceAll(k, "_", "")) }

// contains reports the first difference between want and the same fields of
// got. IDs that Hive makes are only checked to be there.
func contains(want, got any, path string) string {
	w, ok := want.(map[string]any)
	if !ok {
		made := strings.HasSuffix(path, ".id") && !strings.Contains(path, "agent") || strings.HasSuffix(path, ".projectid") || strings.HasSuffix(path, ".operationid")
		if s, isString := got.(string); made && isString && s != "" {
			return ""
		}
		if fmt.Sprint(want) != fmt.Sprint(got) {
			return fmt.Sprintf("%s = %v, want %v", path, got, want)
		}
		return ""
	}
	g, _ := got.(map[string]any)
	byKey := map[string]any{}
	for k, v := range g {
		byKey[normalKey(k)] = v
	}
	for k, v := range w {
		if d := contains(v, byKey[normalKey(k)], path+"."+normalKey(k)); d != "" {
			return d
		}
	}
	return ""
}

// TestProvisioningVectors runs the vectors of Proto's
// contract-tests/project_provisioning.json that name Hive. Those about
// enrollment are in TestEnrollmentVectors.
func TestProvisioningVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/project_provisioning.json")
	must(t, err)
	type step struct {
		Kind, Caller, Route string
		Request             map[string]any
		Expect              struct {
			HTTPStatus int            `json:"http_status"`
			Response   map[string]any `json:"response"`
		}
	}
	var file struct {
		Vectors []struct {
			ID       string
			Services []string
			Steps    []step
		}
	}
	must(t, json.Unmarshal(raw, &file))

	givenProject := func(e *provEnv) { e.project("k-project", "orbit") }
	givenAgent := func(e *provEnv) { e.agent("k-agent", "agt-1", nil) }
	rename := func(e *provEnv) {
		if _, err := e.store.UpdateProject(context.Background(), e.ids["prj-1"], "orbit-renamed", ""); err != nil {
			e.t.Fatal(err)
		}
	}
	type hooks struct {
		given func(*provEnv)
		event func(*provEnv)
		after func(*provEnv)
	}
	// Every vector that names Hive is here: a new one must be looked at.
	cases := map[string]hooks{
		"idempotent-replay":        {event: rename},
		"idempotency-key-mismatch": {},
		"resource-name-taken": {given: func(e *provEnv) {
			must(e.t, e.store.CreateProject(context.Background(), &domain.Project{ID: "prj-b", Name: "orbit", TeamID: "team-b"}))
		}},
		"unknown-outcome-reconciles": {given: func(e *provEnv) { givenAgent(e); e.nexus.set(func(n *keyedNexus) { n.loseAnswers = true }) }, after: func(e *provEnv) {
			e.nexus.set(func(n *keyedNexus) { n.loseAnswers = false })
			out := e.ok("agents/agt-1/runtime", obj{"idempotency_key": "k-rt", "agent_id": "agt-1", "context": func() obj {
				c := execCtx("run-1")
				c["step_id"] = "agent-runtime"
				return c
			}(), "drives": []obj{{"role": "state", "size": "10G", "mount_path": "/state"}}, "wake_spec": obj{"cores": 2, "memory_gib": 4}})
			if len(e.nexus.created()) != 1 || contains(obj{"state_drive": "drv-1"}, out["wake_spec"], "") != "" {
				e.t.Errorf("drives %v, answer %v; want the one drive", e.nexus.created(), out)
			}
		}},
		"preview-context-on-mutation":   {after: noProjects},
		"delegation-stale-permission":   {}, // Sharkfin's route: TestProvisioning_LiveRights
		"delegation-issuer-mismatch":    {given: givenProject},
		"delegation-caller-not-allowed": {after: noProjects},
		"delegation-cross-team-project": {}, // Flow's body: TestProvisioning_Agent
		// Not older any more: the route answers.
		"older-service-fails-closed":         {},
		"older-service-unconditional-delete": {},
		"cleanup-unchanged":                  {given: givenProject, after: noProjects},
		"cleanup-concurrent-change":          {given: givenProject, event: rename},
		"cleanup-wrong-key":                  {given: givenProject},
		"cleanup-concurrent-use":             {}, // Nexus's route: TestProvisioning_CleanupDrives
		"team-created-first": {given: func(e *provEnv) {
			e.policy.p = parsePolicy(e.t, `, {"team": "*", "principals": ["user:person-1"], "capabilities": ["team:manage"]}`)
		}},
		"cleanup-emptied-is-still-used": {}, // other services: TestProvisioning_EmptiedIsStillUsed
		"cleanup-refused-keeps-certificate": {given: func(e *provEnv) {
			givenAgent(e)
			must(e.t, e.store.SetAgentNexusVMID(context.Background(), "agt-1", "vm-1"))
			must(e.t, e.store.SetAgentNexusVMID(context.Background(), "agt-1", ""))
		}, after: func(e *provEnv) {
			if e.enroll.calls != 0 {
				e.t.Error("a refused cleanup revoked the certificate")
			}
		}},
		"cleanup-dev-before-lead": {given: func(e *provEnv) {
			e.agent("k-lead", "agt-lead", nil)
			e.agent("k-dev", "agt-dev", obj{"lead_id": "agt-lead"})
		}},
		"agent-handle-of-new-project": {after: func(e *provEnv) {
			dir, err := e.store.GetTeamDirectory(context.Background())
			must(e.t, err)
			if p := dir.Teams[0].Projects[0]; p.SharkfinHandle != "orbit" || !slices.Equal(p.HandleHolders, []string{"orbit-lead"}) {
				e.t.Errorf("directory project = %+v", p)
			}
		}},
		"agent-runtime-over-policy": {given: givenAgent, after: func(e *provEnv) {
			if len(e.nexus.created()) != 0 {
				e.t.Error("a refused runtime created a drive")
			}
		}},
	}
	leads := map[string]hooks{
		"lead-assigned-with-agent":             {given: givenLeads(1), after: wantLeads("orbit-lead")},
		"lead-assignment-needs-own-right":      {given: func(e *provEnv) { givenLeads(1)(e); e.policy.p = parsePolicy(e.t, devRule) }, after: noLeadAgent},
		"lead-no-self-assignment":              {given: func(e *provEnv) { givenLeads(1)(e); e.policy.p = parsePolicy(e.t, devLeadRule) }, after: wantLeads()},
		"lead-set-stale-revision":              {given: givenLeads(4, "lead-1"), after: wantLeads()},
		"lead-replay-restores-nothing":         {given: givenRemovedLead, after: wantLeads()},
		"lead-ends-with-project-move":          {given: givenLeads(3, "orbit-lead"), event: moveProject, after: wantLeads()},
		"lead-ends-with-team-membership":       {given: givenLeads(3, "orbit-lead"), event: leaveTeam, after: wantLeads()},
		"lead-ends-when-disabled":              {given: givenLeads(3, "orbit-lead"), event: switchLead, after: wantLeads()},
		"lead-set-needs-project-id":            {given: givenLeads(1), event: reuseName, after: wantLeads("lead-1")},
		"lead-clear-needs-clear-all":           {given: givenLeads(4, "lead-1"), after: wantLeads()},
		"lead-revision-advances-on-empty-move": {given: givenLeads(1), event: moveProject, after: wantLeads()},
		"lead-cleanup-same-run":                {given: givenRunWithLead, after: noProjects},
		"lead-cleanup-kept-after-edit":         {given: givenRunWithLead, after: wantLeads()},
		"lead-removed-changes-etag":            {given: givenLeads(3, "orbit-lead"), after: wantLeads()},
	}
	maps.Copy(cases, leads)
	seen := 0
	for _, v := range file.Vectors {
		if !slices.Contains(v.Services, "hive") || strings.HasPrefix(v.ID, "enroll") {
			continue
		}
		seen++
		h, ok := cases[v.ID]
		if !ok {
			t.Errorf("vector %s is not covered", v.ID)
			continue
		}
		t.Run(v.ID, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				enroll := &fakeEnrollments{confirmed: true}
				e := newProvEnv(t, store, func(c *ServerConfig) { c.Enrollments = enroll })
				e.enroll = enroll
				if h.given != nil {
					h.given(e)
				}
				for i, s := range v.Steps {
					if s.Kind == "event" && h.event != nil {
						e.events++
						h.event(e)
					}
					method, path, _ := strings.Cut(s.Route, " ")
					if s.Kind != "call" || !strings.HasPrefix(path, "/v1/provisioning/") && !strings.HasSuffix(path, "/leads") || strings.Contains(path, "/enrollments") {
						continue
					}
					if _, isFlow := s.Request["hive_project_id"]; isFlow {
						continue
					}
					caller, _, _ := strings.Cut(strings.Fields(s.Caller)[0], ",")
					if strings.HasPrefix(caller, "person-") {
						caller = "user:" + caller
					}
					status, got := e.call(caller, method, path, s.Request)
					if s.Expect.HTTPStatus == http.StatusNotFound {
						if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
							t.Errorf("step %d: this Hive answers %d like an older one", i, status)
						}
						continue
					}
					if status != s.Expect.HTTPStatus {
						t.Fatalf("step %d: HTTP %d %v, want %d", i, status, got, s.Expect.HTTPStatus)
					}
					// The wording of a Problem is free, and what the preview says
					// about the runtime depends on this Hive.
					delete(s.Expect.Response, "detail")
					if strings.HasSuffix(path, "/preview") {
						delete(s.Expect.Response, "agents")
						delete(s.Expect.Response, "enrollment_mode")
					}
					if d := contains(map[string]any(s.Expect.Response), got, ""); d != "" {
						t.Fatalf("step %d: %s in %v", i, d, got)
					}
					e.learn(got)
				}
				if h.after != nil {
					h.after(e)
				}
			})
		})
	}
	if seen != len(cases) {
		t.Errorf("ran %d vectors, want %d", seen, len(cases))
	}
}

func noProjects(e *provEnv) {
	list, err := e.store.ListProjects(context.Background(), "")
	must(e.t, err)
	if len(list) != 0 {
		e.t.Errorf("projects left: %v", list)
	}
}

func TestProvisioning_Delegation(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		body := func() obj {
			return obj{"context": execCtx("run-1"), "idempotency_key": "k", "project": obj{"name": "orbit", "team_id": "team-a"}}
		}
		post := func(caller string, b obj) (int, any) {
			status, out := e.call(caller, http.MethodPost, "/v1/provisioning/projects", b)
			return status, out["code"]
		}
		const deniedCode = "PROVISIONING_ERROR_CODE_DELEGATION_DENIED"
		for _, caller := range []string{"service-other", "boot", "user:admin", "user:person-1", "nobody", "user:service-flow"} {
			if status, code := post(caller, body()); status != 403 || code != deniedCode {
				t.Errorf("caller %s: %d %v", caller, status, code)
			}
		}
		for field, value := range map[string]string{"actor_subject": "never-seen", "team_id": "team-none", "actor_issuer": testIssuer + "/"} {
			b := body()
			b["context"].(map[string]any)[field] = value
			if status, code := post("service-flow", b); status != 403 || code != deniedCode {
				t.Errorf("%s=%s: %d %v", field, value, status, code)
			}
		}
		// The caller's grant is for team-a only.
		b := body()
		b["context"].(map[string]any)["team_id"] = "team-b"
		b["project"] = obj{"name": "orbit", "team_id": "team-b"}
		if status, _ := post("service-flow", b); status != 403 {
			t.Errorf("other team: %d", status)
		}
		b = body()
		b["project"] = obj{"name": "orbit", "team_id": "team-b"}
		if status, _ := post("service-flow", b); status != 403 {
			t.Errorf("project of another team: %d", status)
		}
		for _, f := range []string{"actor_issuer", "actor_subject", "team_id", "plan_id", "run_id", "step_id"} {
			b := body()
			delete(b["context"].(map[string]any), f)
			if status, code := post("service-flow", b); status != 400 || code != "PROVISIONING_ERROR_CODE_INVALID_CONTEXT" {
				t.Errorf("without %s: %d %v", f, status, code)
			}
		}
		for key, want := range map[string]int{"": 400, strings.Repeat("é", 128): 201, strings.Repeat("k", 129): 422} {
			b := body()
			b["idempotency_key"] = key
			if status, _ := post("service-flow", b); status != want {
				t.Errorf("key of %d: %d, want %d", len(key), status, want)
			}
		}
	})
}

func TestProvisioning_LiveRights(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		ctx := context.Background()
		body := func() obj {
			return obj{"idempotency_key": "k", "project": obj{"name": "orbit", "team_id": "team-a"}}
		}
		e.ok("projects", body())
		must(t, store.RemoveTeamMember(ctx, "team-a", domain.MemberKindUser, "person-1"))
		e.refused(403, "DELEGATION_DENIED", "projects", body())
		must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: "team-a", Kind: domain.MemberKindUser, Principal: "person-1", Username: "person-one"}))
		e.ok("projects", body())
		p := parsePolicy(t, "")
		p.Hive = p.Hive[:2]
		e.policy.p = p
		e.refused(403, "DELEGATION_DENIED", "projects", body())
	})
}

func TestProvisioning_Agent(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		ctx := context.Background()
		must(t, store.CreateProject(ctx, &domain.Project{ID: "prj-b", Name: "other", TeamID: "team-b"}))
		role := e.ok("roles", obj{"idempotency_key": "k-role", "role": obj{"name": "orbit-dev", "owner_team_id": "team-a"}})
		roleID := role["role"].(map[string]any)["id"].(string)
		if role["revision"] != "1" {
			t.Errorf("role answer = %v", role)
		}
		e.refused(403, "DELEGATION_DENIED", "roles", obj{"idempotency_key": "k-role-b", "role": obj{"name": "x", "owner_team_id": "team-b"}})
		agent := func(more obj) obj {
			b := obj{"idempotency_key": "k", "agent": obj{"id": "dev", "name": "dev", "team_id": "team-a"}}
			for k, v := range more {
				b[k] = v
			}
			return b
		}
		// person-1 is in both teams, and it is still refused.
		e.refused(403, "DELEGATION_DENIED", "agents", agent(obj{"project_id": "prj-b"}))
		e.refused(400, "INVALID_CONTEXT", "agents", agent(obj{"can_hold_project_handle": true}))
		e.refused(400, "INVALID_CONTEXT", "agents", agent(obj{"agent": obj{"id": "dev", "name": "dev", "team_id": "team-a", "nexus_vm_id": "vm-1"}}))
		e.refused(400, "INVALID_CONTEXT", "agents", agent(obj{"roles": []obj{{"role_id": "missing"}}}))
		e.refused(403, "DELEGATION_DENIED", "agents", agent(obj{"agent": obj{"id": "dev", "name": "dev", "team_id": "team-a", "tool_set": "x"}}))
		if _, err := store.GetAgent(ctx, "dev"); err == nil {
			t.Fatal("a refused call left the agent")
		}
		e.project("k-project", "orbit")
		b := agent(obj{"project_id": "prj-1", "roles": []obj{{"role_id": roleID, "priority": 3}}})
		first := e.ok("agents", b)
		if again := e.ok("agents", b); fmt.Sprint(again) != fmt.Sprint(first) {
			t.Errorf("replay = %v, want %v", again, first)
		}
		a, err := store.GetAgent(ctx, "dev")
		must(t, err)
		roles, err := store.GetAgentRoles(ctx, "dev")
		must(t, err)
		if a.Project != "orbit" || a.NexusVMID != "" || len(roles) != 1 || roles[0].Priority != 3 {
			t.Errorf("agent = %+v, roles %v", a, roles)
		}
		e.refused(409, "RESOURCE_NAME_TAKEN", "agents", obj{"idempotency_key": "k2", "agent": obj{"id": "dev", "name": "dev2", "team_id": "team-a"}})
	})
}

func TestProvisioning_Handles(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		ctx := context.Background()
		handle := "crew"
		must(t, store.UpdateTeam(ctx, "team-b", domain.TeamUpdate{SharkfinHandle: &handle}))
		must(t, store.CreateAgent(ctx, &domain.Agent{ID: "old", Name: "old", TeamID: "team-a"}))
		must(t, store.CreateAgent(ctx, &domain.Agent{ID: "foreign", Name: "foreign", TeamID: "team-b"}))
		body := func(key, handle string, holders ...string) obj {
			return obj{"idempotency_key": key, "project": obj{"name": "orbit", "team_id": "team-a"}, "sharkfin_handle": handle, "eligible_holder_agent_ids": holders}
		}
		e.refused(409, "RESOURCE_NAME_TAKEN", "projects", body("k1", "crew"))
		e.refused(403, "DELEGATION_DENIED", "projects", body("k2", "orbit", "old", "foreign"))
		e.refused(400, "INVALID_CONTEXT", "projects", body("k3", "@Orbit"))
		out := e.ok("projects", body("k4", "orbit", "old"))
		if h := out["project"].(map[string]any)["sharkfin_handle"]; h != "orbit" {
			t.Errorf("sharkfin_handle = %v", h)
		}
		handle = "orbit"
		if err := store.UpdateTeam(ctx, "team-b", domain.TeamUpdate{SharkfinHandle: &handle}); err == nil {
			t.Error("a team took the handle of a project")
		}
		_, dir := e.call("user:admin", http.MethodGet, "/v1/directory/teams", nil)
		p := dir["teams"].([]any)[0].(map[string]any)["projects"].([]any)[0].(map[string]any)
		if p["sharkfin_handle"] != "orbit" || fmt.Sprint(p["eligible_holder_agent_ids"]) != "[old]" {
			t.Errorf("directory project = %v", p)
		}
	})
}

func runtimeBody(key string, spec obj, roles ...string) obj {
	drives := []obj{}
	for _, r := range roles {
		drives = append(drives, obj{"role": r, "size": "10G", "mount_path": "/" + r})
	}
	return obj{"idempotency_key": key, "agent_id": "agt-1", "drives": drives, "wake_spec": spec}
}

func TestProvisioning_Runtime(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		e.agent("k-agent", "agt-1", nil)
		const path = "agents/agt-1/runtime"
		for name, spec := range map[string]obj{
			"root": {"allow_root": true, "allow_root_reason": "x"}, "user": {"runs_as": "root"}, "share": {"shares": []string{"secret"}},
			"node": {"node_url": "https://elsewhere.example.test"}, "node id": {"node_id": "node-2"}, "network": {"network_id": "lan"},
			"tag": {"tags": []string{"agent", "admin"}}, "name": {"vm_name": "agt-2"},
		} {
			t.Log(name)
			e.refused(403, "DELEGATION_DENIED", path, runtimeBody("k-"+strings.ReplaceAll(name, " ", ""), spec, "state"))
		}
		e.refused(422, "LIMIT_EXCEEDED", path, runtimeBody("k-big", obj{"cores": 64}, "state"))
		e.refused(400, "INVALID_CONTEXT", path, runtimeBody("k-dup", obj{}, "state", "state"))
		e.refused(400, "INVALID_CONTEXT", path, runtimeBody("k-named", obj{"state_drive": "drv-9"}, "state"))
		if len(e.nexus.created()) != 0 {
			t.Fatalf("refused calls created %v", e.nexus.created())
		}
		// A refusal by Nexus creates nothing and keeps the key free.
		e.nexus.set(func(n *keyedNexus) { n.refuse = "LIMIT_EXCEEDED" })
		e.refused(422, "LIMIT_EXCEEDED", path, runtimeBody("k-rt", obj{}, "state", "secrets", "cache"))
		e.nexus.set(func(n *keyedNexus) { n.refuse = "" })
		b := runtimeBody("k-rt", obj{"shares": []string{"tools"}}, "state", "secrets", "cache")
		first := e.ok(path, b)
		if again := e.ok(path, b); fmt.Sprint(again) != fmt.Sprint(first) || len(e.nexus.created()) != 3 {
			t.Errorf("replay = %v, drives %v", again, e.nexus.created())
		}
		if e.nexus.created()["k-rt:drive:state"] == "" || first["revision"] != "1" {
			t.Errorf("drives %v, answer %v", e.nexus.created(), first)
		}
		w, err := store.GetAgentWakeSpec(context.Background(), "agt-1")
		must(t, err)
		if w.StateDrive != e.nexus.created()["k-rt:drive:state"] || w.SecretsDrive == "" || len(w.Drives) != 1 || w.NodeID != "node-1" ||
			w.NodeURL != e.nodeURL || w.UpdatedBy != "person-one" || w.Cores != defaultProvisionedCores {
			t.Errorf("wake spec = %+v", w)
		}
		e.refused(409, "RESOURCE_CHANGED", path, runtimeBody("k-second", obj{}, "state"))
		// The run's own runtime is neither a change nor a use of the agent.
		out := e.ok("agents/agt-1/conditional-delete", e.cleanAgent("k-clean", "agt-1", "k-agent"))
		if out["state"] != "PROVISIONING_STEP_STATE_SUCCEEDED" || out["retained"] != nil || len(e.nexus.removed()) != 3 {
			t.Errorf("cleanup = %v, deleted %v", out, e.nexus.removed())
		}
	})
}

func TestProvisioning_CleanupDrives(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(*keyedNexus)
		reason string
	}{
		"in use":      {func(n *keyedNexus) { n.inUse = true }, "RETENTION_REASON_IN_USE"},
		"changed":     {func(n *keyedNexus) { clear(n.drives) }, "RETENTION_REASON_CHANGED"},
		"older nexus": {func(n *keyedNexus) { n.old = true }, "RETENTION_REASON_CLEANUP_UNSUPPORTED"},
	} {
		t.Run(name, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				e := newProvEnv(t, store)
				e.agent("k-agent", "agt-1", nil)
				e.ok("agents/agt-1/runtime", runtimeBody("k-rt", obj{}, "state"))
				e.nexus.set(c.set)
				b := e.cleanAgent("k-clean", "agt-1", "k-agent")
				out := e.ok("agents/agt-1/conditional-delete", b)
				kept, _ := out["retained"].([]any)
				if len(kept) != 1 || kept[0].(map[string]any)["reason"] != c.reason || kept[0].(map[string]any)["id"] != "drv-1" {
					t.Fatalf("retained = %v", out)
				}
				if again := e.ok("agents/agt-1/conditional-delete", b); fmt.Sprint(again) != fmt.Sprint(out) {
					t.Errorf("replay = %v", again)
				}
				if other := e.ok("agents/agt-1/conditional-delete", e.cleanAgent("k-clean-2", "agt-1", "k-agent")); other["already_removed"] != true {
					t.Errorf("another key = %v", other)
				}
			})
		})
	}
}

func TestProvisioning_CleanupWaitsForRevocation(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		enroll := &fakeEnrollments{}
		e := newProvEnv(t, store, func(c *ServerConfig) { c.Enrollments = enroll })
		ctx := context.Background()
		e.agent("k-agent", "agt-1", nil)
		e.ok("agents/agt-1/runtime", runtimeBody("k-rt", obj{}, "state"))
		b := e.cleanAgent("k-clean", "agt-1", "k-agent")
		for range 2 {
			if out := e.ok("agents/agt-1/conditional-delete", b); out["state"] != "PROVISIONING_STEP_STATE_RUNNING" {
				t.Fatalf("cleanup = %v", out)
			}
		}
		if len(e.nexus.removed()) != 0 {
			t.Error("drives were removed before the revocation was confirmed")
		}
		e.refused(409, "OPERATION_IN_PROGRESS", "agents/agt-1/conditional-delete", e.cleanAgent("k-other", "agt-1", "k-agent"))
		// The fence refuses every new use.
		if err := store.MarkAgentUsed(ctx, "agt-1"); err == nil {
			t.Error("the fenced agent could be woken")
		}
		if _, err := store.ClaimAgent(ctx, "dev", "p", "wf", time.Now().Add(time.Hour)); err == nil {
			t.Error("the fenced agent was leased")
		}
		if err := store.SetAgentNexusVMID(ctx, "agt-1", "vm-1"); err == nil {
			t.Error("the fenced agent got a VM")
		}
		status, out := e.call("user:admin", http.MethodPost, "/v1/agents/agt-1/memory", obj{"title": "t", "content": "c"})
		if status != http.StatusConflict {
			t.Errorf("memory of the fenced agent: %d %v", status, out)
		}
		enroll.confirmed = true
		if out := e.ok("agents/agt-1/conditional-delete", b); out["state"] != "PROVISIONING_STEP_STATE_SUCCEEDED" || len(e.nexus.removed()) != 1 {
			t.Errorf("cleanup = %v", out)
		}
	})
}

// Emptying a resource never makes it unused again.
func TestProvisioning_EmptiedIsStillUsed(t *testing.T) {
	ctx := context.Background()
	memory := func(e *provEnv, d *domain.Document) {
		d.ID, d.Title, d.Content = "doc-1", "t", "c"
		must(e.t, e.store.CreateDocument(ctx, d, domain.Actor{}))
		must(e.t, e.store.DeleteDocument(ctx, d.ID, nil, domain.Actor{}))
	}
	cases := map[string]struct {
		use     func(e *provEnv)
		project bool
	}{
		"agent memory": {use: func(e *provEnv) { memory(e, &domain.Document{Kind: domain.DocumentKindMemory, AgentID: "agt-1"}) }},
		"project memory": {use: func(e *provEnv) {
			memory(e, &domain.Document{Kind: domain.DocumentKindProjectMemory, ProjectID: e.ids["prj-1"]})
		}, project: true},
		"lease": {use: func(e *provEnv) {
			a, err := e.store.ClaimAgent(ctx, "dev", "p", "wf", time.Now().Add(time.Hour))
			must(e.t, err)
			must(e.t, e.store.ReleaseAgent(ctx, a.ID, "wf"))
		}},
		"applied profile": {use: func(e *provEnv) {
			must(e.t, e.store.RecordAppliedProfile(ctx, &domain.AppliedProfile{AgentID: "agt-1", Revision: 1, AppliedAt: time.Now()}))
		}},
		"wake": {use: func(e *provEnv) { must(e.t, e.store.MarkAgentUsed(ctx, "agt-1")) }},
		"led an agent of another run": {use: func(e *provEnv) {
			must(e.t, e.store.CreateAgent(ctx, &domain.Agent{ID: "x", Name: "x", TeamID: "team-a", LeadID: "agt-1"}))
			must(e.t, e.store.DeleteAgent(ctx, "x", domain.Actor{}))
		}},
		"project had an agent": {use: func(e *provEnv) {
			must(e.t, e.store.CreateAgent(ctx, &domain.Agent{ID: "x", Name: "x", TeamID: "team-a", Project: "orbit"}))
			must(e.t, e.store.DeleteAgent(ctx, "x", domain.Actor{}))
		}, project: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				e := newProvEnv(t, store)
				e.project("k-project", "orbit")
				e.agent("k-agent", "agt-1", nil)
				c.use(e)
				if c.project {
					e.refused(409, "RESOURCE_IN_USE", "projects/prj-1/conditional-delete",
						obj{"idempotency_key": "c", "project_id": "prj-1", "expected_idempotency_key": "k-project", "expected_revision": "1"})
				} else {
					e.refused(409, "RESOURCE_IN_USE", "agents/agt-1/conditional-delete", e.cleanAgent("c", "agt-1", "k-agent"))
					// The refusal left no fence.
					must(t, store.MarkAgentUsed(ctx, "agt-1"))
				}
			})
		})
	}
}

// What a run made in its project and removed again is no use of the project.
func TestProvisioning_CleanupWholeRun(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		e.project("k-project", "orbit")
		e.agent("k-agent", "agt-1", obj{"project_id": "prj-1", "can_hold_project_handle": true})
		clean := func(key string) obj {
			return obj{"idempotency_key": key, "project_id": "prj-1", "expected_idempotency_key": "k-project", "expected_revision": "1"}
		}
		e.refused(409, "RESOURCE_IN_USE", "projects/prj-1/conditional-delete", clean("c1"))
		e.ok("agents/agt-1/conditional-delete", e.cleanAgent("c2", "agt-1", "k-agent"))
		e.ok("projects/prj-1/conditional-delete", clean("c1"))
		if out := e.ok("projects/prj-1/conditional-delete", clean("c3")); out["already_removed"] != true {
			t.Errorf("another key = %v", out)
		}
		noProjects(e)
	})
}

func TestProvisioning_ConcurrentCreate(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		var wg sync.WaitGroup
		answers := make([]string, 8)
		for i := range answers {
			wg.Go(func() {
				raw, _ := json.Marshal(obj{"context": execCtx("run-1"), "idempotency_key": "k", "project": obj{"name": "orbit", "team_id": "team-a"}})
				req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/v1/provisioning/projects", bytes.NewReader(raw))
				req.Header.Set("X-Caller", "service-flow")
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					answers[i] = err.Error()
					return
				}
				defer resp.Body.Close()
				b, _ := io.ReadAll(resp.Body)
				answers[i] = fmt.Sprint(resp.StatusCode, string(b))
			})
		}
		wg.Wait()
		for _, a := range answers {
			if a != answers[0] || !strings.HasPrefix(a, "201") {
				t.Errorf("answer %q, want %q", a, answers[0])
			}
		}
	})
}

func TestProvisioning_Preview(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		must(t, store.CreateProject(context.Background(), &domain.Project{ID: "prj-b", Name: "taken", TeamID: "team-b", SharkfinHandle: "crew"}))
		prevCtx := func() obj {
			return obj{"actor_issuer": testIssuer, "actor_subject": "person-1", "team_id": "team-a"}
		}
		body := func(name, scope string) obj {
			return obj{"context": prevCtx(), "project_name": name, "sharkfin_handle": "crew", "requested_audience": "AUDIENCE_SCOPE_" + scope,
				"agents": []obj{{"agent_id": "orbit-lead", "name": "orbit-lead"}}}
		}
		out := e.ok("preview", body("taken", "MEMBERS"))
		text := fmt.Sprint(out)
		if out["enrollment_mode"] != "ENROLLMENT_MODE_MANUAL" || len(out["conflicts"].([]any)) != 2 || strings.Contains(text, "team-b") ||
			!strings.Contains(text, "isolation_unsupported") || out["agents"].([]any)[0].(map[string]any)["ready"] == true {
			t.Errorf("preview = %v", out)
		}
		out = e.ok("preview", body("orbit", "TEAM"))
		audience := out["audience"].(map[string]any)
		if fmt.Sprint(audience["human_count"], audience["agent_count"]) != "1 1" || out["blocked_reasons"] != nil {
			t.Errorf("preview = %v", out)
		}
		// The plan's own agent doesn't move the digest; another one does.
		e.agent("k-lead", "orbit-lead", nil)
		if again := e.ok("preview", body("orbit", "TEAM"))["audience"].(map[string]any); again["digest"] != audience["digest"] {
			t.Error("the digest moved with the planned agent")
		}
		e.agent("k-x", "stranger", nil)
		if again := e.ok("preview", body("orbit", "TEAM"))["audience"].(map[string]any); again["digest"] == audience["digest"] {
			t.Error("the digest missed another agent")
		}
		e.refused(422, "AUDIENCE_UNSUPPORTED", "preview", obj{"context": prevCtx(), "project_name": "orbit"})
		b := body("orbit", "TEAM")
		b["context"] = execCtx("run-1")
		e.refused(400, "INVALID_CONTEXT", "preview", b)
		p := parsePolicy(t, "")
		p.Hive = p.Hive[:2]
		e.policy.p = p
		if text := fmt.Sprint(e.ok("preview", body("orbit", "TEAM"))); !strings.Contains(text, "missing_right") {
			t.Errorf("preview without rights = %s", text)
		}
	})
}

func TestProvisioning_TeamIsForPeople(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	e := newProvEnv(t, store)
	body := obj{"idempotency_key": "k", "team": obj{"name": "Orbit"}}
	for _, caller := range []string{"service-other", "service-flow", "user:person-1"} {
		if status, out := e.call(caller, http.MethodPost, "/v1/provisioning/teams", body); status != 403 {
			t.Errorf("%s: %d %v", caller, status, out)
		}
	}
}
