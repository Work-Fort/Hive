// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/client"
	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/policy"
)

// The vectors are a copy of Proto's contract-tests/hive_team_org_memory.json.

type vecGrant struct{ Capability, Team string }

type vecCaller struct {
	Kind        string
	AccessState string `json:"access_state"`
	Primary     string
	Secondary   []string
	Grants      []vecGrant
	KeyScopes   []string `json:"key_scopes"`
}

type vecAgent struct {
	Name    string `json:"name"`
	TeamID  string `json:"team_id"`
	Model   string `json:"model"`
	Runtime string `json:"runtime"`
}

type orgVectors struct {
	Values []struct {
		ID    string
		Value json.RawMessage
		Valid bool
	}
	Readbacks []struct {
		ID        string
		Body      json.RawMessage
		Provision bool
	}
	Creates []struct {
		ID, Route, Authority string
		Body                 map[string]any
		Status               int
		OrgMemory            string `json:"org_memory"`
	}
	Patches []struct {
		ID, Authority string
		Before, After struct {
			Name, Memory string
			OrgMemory    string `json:"org_memory"`
		}
		Body   map[string]any
		Status int
	}
	Moves []struct {
		ID          string
		Policy      bool
		Teams       map[string]string
		Authority   map[string][]string
		AgentGrants []vecGrant `json:"agent_grants"`
		ReadBefore  *struct {
			TeamID string `json:"team_id"`
			Teams  map[string]string
		} `json:"read_before"`
		Before, Body, After vecAgent
		Status              int
	}
	Reads []struct {
		ID      string
		Caller  vecCaller
		Allowed bool
	}
	Sequences []struct {
		ID     string
		Caller vecCaller
		Steps  []struct {
			Change  json.RawMessage
			Allowed bool
		}
	}
	Surfaces []struct {
		Call             string
		Allowed, Refused struct{ Status int }
	}
	ByID []struct {
		ID      string
		Caller  vecCaller
		Policy  bool
		Answers map[string]int
	} `json:"by_id"`
	Loaded []struct {
		ID        string
		Caller    vecCaller
		Documents []struct {
			DocumentID   string `json:"document_id"`
			Number       int
			Kind, Title  string
			Purged, Gone bool
			Readable     bool
		}
		Response struct {
			Documents []struct {
				DocumentID  string `json:"document_id"`
				Number      int
				Kind, Title string
				HasContent  bool `json:"has_content"`
			}
			Hidden int
		}
	}
	Tools []struct {
		Tool      string
		Arguments map[string]any
		Refused   string
	}
	Provisioning []struct {
		ID        string
		Caller    vecCaller
		Memory    string
		Documents []struct {
			ID, Level, Load string
			Tokens          int
		}
		Response struct {
			Tier            string
			OrgMemory       []struct{ ID string }                    `json:"org_memory"`
			TeamMemory      []struct{ ID string }                    `json:"team_memory"`
			ProjectMemory   []struct{ ID string }                    `json:"project_memory"`
			Memory          []struct{ ID string }                    `json:"memory"`
			ReferenceCounts struct{ Org, Team, Project, Memory int } `json:"reference_counts"`
			MemoryTokens    json.Number                              `json:"memory_tokens"`
			MemoryBudget    json.Number                              `json:"memory_budget_tokens"`
			ScaffoldDropped []string                                 `json:"scaffold_dropped"`
		}
	}
}

func loadOrgVectors(t *testing.T) *orgVectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/hive_team_org_memory.json")
	must(t, err)
	var v orgVectors
	must(t, json.Unmarshal(raw, &v))
	for name, n := range map[string]int{
		"values": len(v.Values), "readbacks": len(v.Readbacks), "creates": len(v.Creates), "patches": len(v.Patches), "moves": len(v.Moves),
		"reads": len(v.Reads), "sequences": len(v.Sequences), "surfaces": len(v.Surfaces), "by_id": len(v.ByID), "loaded": len(v.Loaded),
		"tools": len(v.Tools), "provisioning": len(v.Provisioning),
	} {
		if n == 0 {
			t.Fatalf("no vectors in %s", name)
		}
	}
	return &v
}

// orgEnv is a Hive whose policy and database a test sets directly.
type orgEnv struct {
	t     *testing.T
	store *orgStore
	db    *sql.DB
	// unchecked and checked turn foreign keys of db off and on.
	unchecked, checked string
	policy             *fixedPolicy // nil policy inside: no policy at all
	who                hiveauth.Identity
}

// orgStore can answer an agent with an access state that the database refuses
// to store.
type orgStore struct {
	*lateChangeStore
	access *domain.AgentAccessState
}

func (s *orgStore) GetAgent(ctx context.Context, id string) (*domain.Agent, error) {
	a, err := s.lateChangeStore.GetAgent(ctx, id)
	if err == nil && s.access != nil {
		a.Access.State = *s.access
	}
	return a, err
}

func forEachOrgEnv(t *testing.T, fn func(t *testing.T, e *orgEnv)) {
	t.Run("sqlite", func(t *testing.T) {
		path := sqlitetest.Path(t)
		store, err := sqlite.Open(path)
		must(t, err)
		t.Cleanup(func() { store.Close() })
		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
		must(t, err)
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		fn(t, &orgEnv{t: t, store: &orgStore{lateChangeStore: &lateChangeStore{Store: store}}, db: db,
			unchecked: "PRAGMA foreign_keys = OFF", checked: "PRAGMA foreign_keys = ON"})
	})
	if os.Getenv("HIVE_TEST_POSTGRES_DSN") == "" {
		return
	}
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		if strings.HasSuffix(t.Name(), "/sqlite") || strings.Contains(t.Name(), "/sqlite#") {
			return
		}
		db, err := sql.Open("pgx", os.Getenv("HIVE_TEST_POSTGRES_DSN"))
		must(t, err)
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		fn(t, &orgEnv{t: t, store: &orgStore{lateChangeStore: &lateChangeStore{Store: store}}, db: db,
			unchecked: "SET session_replication_role = replica", checked: "SET session_replication_role = origin"})
	})
}

// run runs fn as a subtest on an empty database.
func (e *orgEnv) run(name string, fn func(e *orgEnv)) {
	e.t.Run(name, func(t *testing.T) {
		c := *e
		c.t = t
		c.policy, c.who, c.store.access = nil, hiveauth.Identity{}, nil
		c.reset()
		fn(&c)
	})
}

func (e *orgEnv) exec(query string) {
	e.t.Helper()
	if _, err := e.db.Exec(query); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

func (e *orgEnv) reset() {
	e.t.Helper()
	for _, table := range []string{"agent_loaded_documents", "agent_loaded_sets", "document_revisions", "documents", "provisioning_operations", "agents", "projects", "team_members", "teams", "restricted_agent_ids"} {
		e.exec("DELETE FROM " + table)
	}
}

// team makes the team id, named like it without "tm_". mode is a stored
// org_memory, or "error" for a team that is no longer there.
func (e *orgEnv) team(id, mode string) {
	e.t.Helper()
	must(e.t, e.store.CreateTeam(context.Background(), &domain.Team{ID: id, Name: strings.TrimPrefix(id, "tm_")}))
	e.setMode(id, mode)
}

func (e *orgEnv) setMode(id, mode string) {
	e.t.Helper()
	if mode == "error" {
		e.exec("UPDATE teams SET deleted_at = CURRENT_TIMESTAMP WHERE id = '" + id + "'")
		return
	}
	e.exec("UPDATE teams SET org_memory = '" + mode + "' WHERE id = '" + id + "'")
}

func (e *orgEnv) agent(a *domain.Agent) {
	e.t.Helper()
	// The team may be deleted already, or missing in an old database.
	team := a.TeamID
	if _, err := e.store.GetTeam(context.Background(), "tm_start"); err != nil {
		e.team("tm_start", "none")
	}
	a.TeamID = "tm_start"
	must(e.t, e.store.CreateAgent(context.Background(), a))
	a.TeamID = team
	e.exec(e.unchecked)
	e.exec("UPDATE agents SET team_id = '" + team + "' WHERE id = '" + a.ID + "'")
	e.exec(e.checked)
}

type hiveRule struct {
	Team         string   `json:"team"`
	Principals   []string `json:"principals"`
	Capabilities []string `json:"capabilities"`
}

// rules sets the policy. The admin of the tests keeps all rights.
func (e *orgEnv) rules(rules ...hiveRule) {
	e.t.Helper()
	raw, err := json.Marshal(map[string]any{"hive": append([]hiveRule{{"*", []string{"user:root"}, []string{"*"}}}, rules...)})
	must(e.t, err)
	p, err := policy.Parse(raw)
	must(e.t, err)
	e.policy = &fixedPolicy{p}
}

func grantRules(principal string, grants []vecGrant) (out []hiveRule) {
	for _, g := range grants {
		out = append(out, hiveRule{cmp.Or(g.Team, "*"), []string{principal}, []string{g.Capability}})
	}
	return out
}

func personID(name string) hiveauth.Identity {
	return hiveauth.Identity{Subject: name, Username: name, AuthMethod: "oidc"}
}

func agentIdentity(id string, scopes ...string) hiveauth.Identity {
	who := hiveauth.Identity{Subject: id, Username: id, AuthMethod: "mtls"}
	if len(scopes) > 0 {
		who.AuthMethod, who.Scopes = "api_key", scopes
	}
	return who
}

// caller makes the vector's caller with the ID "agt_1", in "tm_testers".
func (e *orgEnv) caller(c vecCaller, withPolicy bool, more ...hiveRule) {
	e.t.Helper()
	for i, mode := range c.Secondary {
		e.team(fmt.Sprintf("tm_second%d", i), mode)
	}
	principal := "agent:agt_1"
	if c.Kind == "person" {
		principal = "user:agt_1"
		e.who = personID("agt_1")
	} else {
		a := &domain.Agent{ID: "agt_1", Name: "agent-one"}
		if c.Primary != "" {
			e.team("tm_testers", c.Primary)
			a.TeamID = "tm_testers"
		}
		e.agent(a)
		for i := range c.Secondary {
			must(e.t, e.store.UpsertTeamMember(context.Background(), &domain.TeamMember{TeamID: fmt.Sprintf("tm_second%d", i), Kind: domain.MemberKindAgent, Principal: a.ID}))
		}
		e.who = agentIdentity(a.ID, c.KeyScopes...)
		e.setAccess(c.AccessState)
	}
	if withPolicy {
		e.rules(append(grantRules(principal, c.Grants), more...)...)
	}
}

func (e *orgEnv) setAccess(state string) {
	e.t.Helper()
	switch state {
	case "AGENT_ACCESS_STATE_UNSPECIFIED":
		var none domain.AgentAccessState
		e.store.access = &none
	case "AGENT_ACCESS_STATE_DISABLED":
		must(e.t, e.store.SetAgentAccess(context.Background(), "agt_1", domain.AgentAccess{State: domain.AgentAccessDisabled, ChangedBy: "root"}))
	}
}

func (e *orgEnv) ctx(who hiveauth.Identity) context.Context {
	ctx := hiveauth.ContextWithIdentity(context.Background(), who)
	if who.AuthMethod != "oidc" {
		ctx = contextWithAgentID(ctx, who.Username)
	}
	return ctx
}

func (e *orgEnv) authz() *AuthzService {
	if e.policy == nil {
		return NewAuthzService(e.store)
	}
	return NewAuthzServiceWithOptions(e.store, AuthzOptions{Provider: e.policy})
}

// request sends one request as who. body is JSON, or a file for an
// attachment upload.
func (e *orgEnv) request(who hiveauth.Identity, call string, body any) (int, string) {
	e.t.Helper()
	method, path, _ := strings.Cut(call, " ")
	var payload bytes.Buffer
	contentType := "application/json"
	switch b := body.(type) {
	case nil:
	case uploadFile:
		form := multipart.NewWriter(&payload)
		w, err := form.CreateFormFile("file", string(b))
		must(e.t, err)
		_, _ = io.WriteString(w, "attached")
		must(e.t, form.Close())
		contentType = form.FormDataContentType()
	default:
		must(e.t, json.NewEncoder(&payload).Encode(b))
	}
	cfg := ServerConfig{Health: NewHealthService(), Store: e.store, OIDCIssuer: testIssuer, Provisioning: NewProvisioningService(e.store, NewHealthService(), 10)}
	if e.policy != nil {
		cfg.Policy = e.policy
	}
	r := httptest.NewRequest(method, path, &payload)
	r.Header.Set("Content-Type", contentType)
	rr := httptest.NewRecorder()
	buildMux(cfg).ServeHTTP(rr, r.WithContext(e.ctx(who)))
	return rr.Code, rr.Body.String()
}

type uploadFile string

func (e *orgEnv) expect(want int, who hiveauth.Identity, call string, body any) string {
	e.t.Helper()
	status, out := e.request(who, call, body)
	if status != want {
		e.t.Errorf("%s = %d, want %d: %s", call, status, want, out)
	}
	return out
}

func (e *orgEnv) document(d *domain.Document) *domain.Document {
	e.t.Helper()
	must(e.t, e.store.CreateDocument(context.Background(), d, domain.ActorNamed("alice")))
	return d
}

// attach adds an attachment to the document and returns its ID.
func (e *orgEnv) attach(docID string) string {
	e.t.Helper()
	policy := e.policy
	e.rules()
	out := e.expect(http.StatusCreated, personID("root"), "POST /v1/documents/"+docID+"/attachments", uploadFile("rule.txt"))
	e.policy = policy
	var att struct{ ID string }
	must(e.t, json.Unmarshal([]byte(out), &att))
	return att.ID
}

func TestOrgMemory_Values(t *testing.T) {
	for _, v := range loadOrgVectors(t).Values {
		for _, call := range []string{"POST /v1/teams", "PATCH /v1/teams/tm_testers"} {
			t.Run(v.ID+" "+call[:5], func(t *testing.T) {
				store, err := openTestStore(t)
				must(t, err)
				t.Cleanup(func() { store.Close() })
				e := &orgEnv{t: t, store: &orgStore{lateChangeStore: &lateChangeStore{Store: store}}}
				must(t, store.CreateTeam(context.Background(), &domain.Team{ID: "tm_testers", Name: "testers"}))
				e.rules()
				body := map[string]any{"org_memory": v.Value}
				if strings.HasPrefix(call, "POST") {
					body["name"] = "other"
				}
				status, out := e.request(personID("root"), call, body)
				if ok := status == http.StatusOK || status == http.StatusCreated; ok != v.Valid || !ok && status != http.StatusUnprocessableEntity {
					t.Errorf("%s = %d, valid %v: %s", v.Value, status, v.Valid, out)
				}
			})
		}
	}
}

func TestOrgMemory_Readbacks(t *testing.T) {
	for _, v := range loadOrgVectors(t).Readbacks {
		var team client.Team
		must(t, json.Unmarshal(v.Body, &team))
		if got := team.ID == "tm_testers" && team.WithoutOrgMemory(); got != v.Provision {
			t.Errorf("%s: may provision testers = %v", v.ID, got)
		}
	}
}

// authority sets the rights of the caller "boss" over the team "testers".
func (e *orgEnv) authority(kind string) {
	e.t.Helper()
	boss := []string{"user:boss"}
	manage := []string{"team:manage", "team:read"}
	switch kind {
	case "fort":
		e.rules(hiveRule{"*", boss, manage})
	case "team":
		e.rules(hiveRule{"testers", boss, manage}, hiveRule{"qa", boss, manage})
	case "other_team":
		e.rules(hiveRule{"dev", boss, manage})
	case "none":
		e.rules()
	case "no_policy":
		e.policy = nil
	default:
		e.t.Fatalf("authority %q", kind)
	}
}

func TestOrgMemory_Creates(t *testing.T) {
	vectors := loadOrgVectors(t).Creates
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, v := range vectors {
			e.run(v.ID, func(e *orgEnv) {
				e.team("tm_old", "full")
				e.authority(v.Authority)
				if v.Authority == "team" {
					e.rules(hiveRule{"old", []string{"user:boss"}, []string{"team:manage", "team:read"}})
				}
				e.expect(v.Status, personID("boss"), "POST "+v.Route, v.Body)
				team, err := e.store.LookupTeamByName(context.Background(), "testers")
				if v.OrgMemory == "" {
					if err == nil {
						e.t.Errorf("a refused create made %+v", team)
					}
					return
				}
				must(e.t, err)
				if string(team.OrgMemory) != v.OrgMemory {
					e.t.Errorf("stored org_memory = %q, want %q", team.OrgMemory, v.OrgMemory)
				}
				for _, call := range []string{"GET /v1/teams/" + team.ID, "GET /v1/teams"} {
					if out := e.expect(http.StatusOK, personID("boss"), call, nil); !strings.Contains(out, `"org_memory":"`+v.OrgMemory+`"`) {
						e.t.Errorf("%s = %s", call, out)
					}
				}
			})
		}
		// A field that Hive doesn't know isn't dropped on the way.
		e.run("misspelled", func(e *orgEnv) {
			e.authority("fort")
			e.expect(http.StatusUnprocessableEntity, personID("boss"), "POST /v1/teams", obj{"name": "testers", "org_memry": "none"})
			if status, out := e.request(personID("boss"), "POST /v1/provisioning/teams", obj{"idempotency_key": "k", "team": obj{"name": "testers", "org_memry": "none"}}); status < 400 || status >= 500 {
				e.t.Errorf("provisioning = %d %s", status, out)
			}
			if teams, err := e.store.ListTeams(context.Background()); err != nil || len(teams) != 0 {
				e.t.Errorf("teams = %v, %v", teams, err)
			}
		})
	})
}

func TestOrgMemory_Patches(t *testing.T) {
	vectors := loadOrgVectors(t).Patches
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, v := range vectors {
			e.run(v.ID, func(e *orgEnv) {
				ctx := context.Background()
				e.team("tm_testers", v.Before.OrgMemory)
				e.exec("UPDATE teams SET memory = '" + v.Before.Memory + "'")
				e.authority(v.Authority)
				before, err := e.store.GetTeam(ctx, "tm_testers")
				must(e.t, err)
				out := e.expect(v.Status, personID("boss"), "PATCH /v1/teams/tm_testers", v.Body)
				after, err := e.store.GetTeam(ctx, "tm_testers")
				must(e.t, err)
				if after.Name != v.After.Name || string(after.Memory) != v.After.Memory || string(after.OrgMemory) != v.After.OrgMemory {
					e.t.Errorf("stored %+v, want %+v", after, v.After)
				}
				if v.Status != http.StatusOK && !reflect.DeepEqual(after, before) {
					e.t.Errorf("a refused patch changed %+v to %+v", before, after)
				}
				if v.Status == http.StatusOK && !strings.Contains(out, `"org_memory":"`+v.After.OrgMemory+`"`) {
					e.t.Errorf("answer = %s", out)
				}
			})
		}
		// The rights and the mode are those of the transaction.
		e.run("restricted meanwhile", func(e *orgEnv) {
			e.team("tm_testers", "full")
			e.authority("team")
			e.store.late(e.t, func() { e.setMode("tm_testers", "none") }, func() {
				e.expect(http.StatusForbidden, personID("boss"), "PATCH /v1/teams/tm_testers", obj{"org_memory": "full"})
			})
		})
	})
}

func TestOrgMemory_Moves(t *testing.T) {
	vectors := loadOrgVectors(t).Moves
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, v := range vectors {
			e.run(v.ID, func(e *orgEnv) {
				ctx := context.Background()
				teams, start := v.Teams, v.Before.TeamID
				if v.ReadBefore != nil {
					teams, start = v.ReadBefore.Teams, v.ReadBefore.TeamID
				}
				for _, id := range slices.Sorted(maps.Keys(teams)) {
					e.team(id, teams[id])
				}
				e.agent(&domain.Agent{ID: "agt_1", Name: v.Before.Name, TeamID: start, Model: v.Before.Model, Runtime: v.Before.Runtime})
				if v.Policy {
					rules := grantRules("agent:agt_1", v.AgentGrants)
					for capability, on := range v.Authority {
						for _, team := range on {
							rules = append(rules, hiveRule{strings.TrimPrefix(team, "tm_"), []string{"user:boss"}, []string{capability}})
						}
					}
					e.rules(rules...)
				}
				before, err := e.store.GetAgent(ctx, "agt_1")
				must(e.t, err)
				move := func() { e.expect(v.Status, personID("boss"), "PUT /v1/agents/agt_1", v.Body) }
				if v.ReadBefore == nil {
					move()
				} else {
					e.store.late(e.t, func() {
						for id, mode := range v.Teams {
							e.setMode(id, mode)
						}
						e.exec("UPDATE agents SET team_id = '" + v.Before.TeamID + "' WHERE id = 'agt_1'")
						before, err = e.store.GetAgent(ctx, "agt_1")
						must(e.t, err)
					}, move)
				}
				after, err := e.store.GetAgent(ctx, "agt_1")
				must(e.t, err)
				if got := (vecAgent{after.Name, after.TeamID, after.Model, after.Runtime}); got != v.After {
					e.t.Errorf("stored %+v, want %+v", got, v.After)
				}
				if v.Status != http.StatusOK && !reflect.DeepEqual(after, before) {
					e.t.Errorf("a refused move changed %+v to %+v", before, after)
				}
			})
		}
		for name, c := range map[string]struct {
			rules []hiveRule
			want  int
		}{
			"unreadable destination, manager": {[]hiveRule{{"testers", []string{"user:boss"}, []string{"agent:manage", "team:manage"}}, {"dev", []string{"user:boss"}, []string{"agent:manage", "team:manage"}}}, http.StatusForbidden},
			"unknown destination, Fort-wide":  {[]hiveRule{{"*", []string{"user:boss"}, []string{"agent:manage", "team:manage"}}}, http.StatusOK},
		} {
			e.run(name, func(e *orgEnv) {
				e.team("tm_testers", "none")
				if c.want == http.StatusOK {
					e.team("tm_dev", "partial")
				} else {
					e.team("tm_dev", "error")
				}
				e.agent(&domain.Agent{ID: "agt_1", Name: "Tess", TeamID: "tm_testers"})
				e.rules(c.rules...)
				e.expect(c.want, personID("boss"), "PUT /v1/agents/agt_1", obj{"name": "Tess", "team_id": "tm_dev"})
			})
		}
	})
}

// A deleted restricted agent may still have credentials, so its ID comes back
// into a team with organization memory only with Fort-wide team:manage.
func TestOrgMemory_RecreateAgentID(t *testing.T) {
	both := []hiveRule{
		{"testers", []string{"user:boss"}, []string{"agent:manage", "team:manage"}},
		{"dev", []string{"user:boss"}, []string{"agent:manage", "team:manage"}},
	}
	fort := []hiveRule{{"*", []string{"user:boss"}, []string{"agent:manage", "team:manage"}}}
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, c := range []struct {
			name, from, to string
			rules          []hiveRule // nil: no policy
			want           int
		}{
			{"manager of both", "none", "full", both, http.StatusForbidden},
			{"no policy", "none", "full", nil, http.StatusForbidden},
			{"Fort-wide", "none", "full", fort, http.StatusCreated},
			{"into none", "none", "none", both, http.StatusCreated},
			{"into none without a policy", "none", "none", nil, http.StatusCreated},
			{"from an unknown mode", "partial", "full", both, http.StatusForbidden},
			{"into an unknown mode", "none", "partial", both, http.StatusForbidden},
			{"never restricted", "full", "full", both, http.StatusCreated},
			{"never restricted, no policy", "full", "full", nil, http.StatusCreated},
		} {
			e.run(c.name, func(e *orgEnv) {
				ctx := context.Background()
				e.team("tm_testers", c.from)
				e.team("tm_dev", c.to)
				e.agent(&domain.Agent{ID: "agt_1", Name: "Tess", TeamID: "tm_testers"})
				if c.rules != nil {
					e.rules(c.rules...)
				}
				boss := personID("boss")
				e.expect(http.StatusNoContent, boss, "DELETE /v1/agents/agt_1", nil)
				if got, err := e.store.IsRestrictedAgentID(ctx, "agt_1"); err != nil || got != (c.from != "full") {
					e.t.Errorf("restricted = %v, %v", got, err)
				}
				e.expect(c.want, boss, "POST /v1/agents", obj{"id": "agt_1", "name": "Tess", "team_id": "tm_dev"})
				_, err := e.store.GetAgent(ctx, "agt_1")
				if (err == nil) != (c.want == http.StatusCreated) {
					e.t.Errorf("agent after the create: %v", err)
				}
				if c.want == http.StatusCreated {
					return
				}
				if got, err := e.store.IsRestrictedAgentID(ctx, "agt_1"); err != nil || !got {
					e.t.Errorf("a refused create forgot the ID: %v, %v", got, err)
				}
				// Another ID is an ordinary create.
				e.expect(http.StatusCreated, boss, "POST /v1/agents", obj{"id": "agt_2", "name": "Tim", "team_id": "tm_dev"})
			})
		}
		// The credential of the deleted agent opens nothing either.
		e.run("deleted agent without a policy", func(e *orgEnv) {
			e.team("tm_testers", "none")
			e.agent(&domain.Agent{ID: "agt_1", Name: "Tess", TeamID: "tm_testers"})
			must(e.t, e.store.DeleteAgent(context.Background(), "agt_1", domain.ActorNamed("root")))
			e.expect(http.StatusForbidden, agentIdentity("agt_1"), "GET /v1/org/memory", nil)
		})
	})
}

func (e *orgEnv) checkRead(want bool, what string) {
	e.t.Helper()
	err := e.authz().AuthorizeOrgMemoryRead(e.ctx(e.who))
	if (err == nil) != want {
		e.t.Errorf("%s: AuthorizeOrgMemoryRead = %v, want allowed %v", what, err, want)
	}
	status := http.StatusForbidden
	if want {
		status = http.StatusOK
	}
	e.expect(status, e.who, "GET /v1/org/memory", nil)
}

func TestOrgMemory_Reads(t *testing.T) {
	vectors := loadOrgVectors(t)
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, v := range vectors.Reads {
			e.run(v.ID, func(e *orgEnv) {
				e.caller(v.Caller, true)
				e.checkRead(v.Allowed, v.ID)
			})
		}
		for _, v := range vectors.Sequences {
			e.run(v.ID, func(e *orgEnv) {
				e.caller(v.Caller, true)
				for i, step := range v.Steps {
					if len(step.Change) > 0 {
						var change struct {
							Primary, AccessState string
							Grants               *[]vecGrant
						}
						must(e.t, json.Unmarshal(bytes.Replace(step.Change, []byte("access_state"), []byte("AccessState"), 1), &change))
						if change.Primary != "" {
							e.setMode("tm_testers", change.Primary)
						}
						if change.Grants != nil {
							e.rules(grantRules("agent:agt_1", *change.Grants)...)
						}
						e.setAccess(change.AccessState)
					}
					e.checkRead(step.Allowed, fmt.Sprint("step ", i))
				}
			})
		}
		// Without a policy only the team decides.
		for mode, want := range map[string]bool{"full": true, "none": false, "partial": false, "error": false, "": false} {
			e.run("no policy, "+cmp.Or(mode, "no team"), func(e *orgEnv) {
				e.caller(vecCaller{Kind: "agent", Primary: mode}, false)
				e.checkRead(want, mode)
			})
		}
	})
}

// orgDocs has a document of organization memory, one of the caller's team and
// a deleted one of each, all with the word "rule".
func (e *orgEnv) orgDocs() {
	e.t.Helper()
	ctx := context.Background()
	for _, id := range []string{"doc_org", "doc_org2"} {
		e.document(&domain.Document{ID: id, Kind: domain.DocumentKindOrgMemory, Title: "Fort rule", Content: "Secret rule."})
	}
	for _, id := range []string{"doc_team", "doc_team2"} {
		e.document(&domain.Document{ID: id, Kind: domain.DocumentKindTeamMemory, TeamID: "tm_testers", Title: "Team rule", Content: "A rule."})
	}
	for _, id := range []string{"doc_org2", "doc_team2"} {
		must(e.t, e.store.DeleteDocument(ctx, id, domain.ActorNamed("alice")))
	}
}

func TestOrgMemory_Surfaces(t *testing.T) {
	vectors := loadOrgVectors(t).Surfaces
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, mode := range []string{"full", "none"} {
			e.run(mode, func(e *orgEnv) {
				e.caller(vecCaller{Kind: "agent", Primary: mode}, true,
					hiveRule{"self", []string{"agent:agt_1"}, []string{"memory:read", "role:read"}})
				e.orgDocs()
				att := e.attach("doc_org")
				_, err := e.store.RecordLoadedDocuments(context.Background(), "agt_1", []string{"doc_org", "doc_team"}, time.Now().Add(-time.Minute))
				must(e.t, err)
				for _, v := range vectors {
					want := v.Allowed.Status
					if mode == "none" {
						want = v.Refused.Status
					}
					out := e.expect(want, e.who, strings.ReplaceAll(v.Call, "att_1", att), nil)
					if want != http.StatusOK || strings.Contains(v.Call, "/attachments/") {
						continue
					}
					if strings.Contains(v.Call, "/counts") {
						var counts struct {
							Levels []map[string]any
						}
						must(e.t, json.Unmarshal([]byte(out), &counts))
						i := slices.IndexFunc(counts.Levels, func(l map[string]any) bool { return l["level"] == "org" })
						if i < 0 || (counts.Levels[i]["access"] == "none") != (mode == "none") {
							e.t.Errorf("%s = %s", v.Call, out)
						} else if mode == "none" {
							for k, n := range counts.Levels[i] {
								if f, ok := n.(float64); ok && f != 0 {
									e.t.Errorf("%s tells %s = %v", v.Call, k, n)
								}
							}
						}
						continue
					}
					if got := strings.Contains(out, "doc_org"); got != (mode == "full") {
						e.t.Errorf("%s as %s = %s", v.Call, mode, out)
					}
					if mode == "none" && !strings.Contains(out, "doc_team") {
						e.t.Errorf("%s lost the team's memory: %s", v.Call, out)
					}
				}
			})
		}
	})
}

// sameAsMissing sends call for the organization memory doc and for an ID that
// doesn't exist, and fails unless the answers are the same but for the ID.
func (e *orgEnv) sameAsMissing(call string, body func(id string) any) (int, string) {
	e.t.Helper()
	ask := func(id string) (int, string) {
		var b any
		if body != nil {
			b = body(id)
		}
		status, out := e.request(e.who, strings.ReplaceAll(call, "{id}", id), b)
		return status, strings.ReplaceAll(out, id, "{id}")
	}
	status, out := ask("doc_org")
	if missing, outMissing := ask("doc_xyz"); status != missing || out != outMissing {
		e.t.Errorf("%s: %d %s\nbut a missing ID: %d %s", call, status, out, missing, outMissing)
	}
	return status, out
}

func (e *orgEnv) orgDocUntouched() {
	e.t.Helper()
	ctx := context.Background()
	d, err := e.store.GetDocument(ctx, "doc_org")
	if err != nil || d.Content != "Secret rule." || d.GivenBy != "" {
		e.t.Errorf("organization memory = %+v, %v", d, err)
	}
	if got := revisionLines(e.t, e.store, "doc_org"); len(got) != 1 {
		e.t.Errorf("revisions = %v", got)
	}
	r, err := e.store.GetDocumentRevision(ctx, "doc_org", 1)
	if err != nil || r.Content != "Secret rule." {
		e.t.Errorf("revision = %+v, %v", r, err)
	}
}

func TestOrgMemory_ByID(t *testing.T) {
	vectors := loadOrgVectors(t).ByID
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, v := range vectors {
			e.run(v.ID, func(e *orgEnv) {
				e.caller(v.Caller, v.Policy)
				e.document(&domain.Document{ID: "doc_org", Kind: domain.DocumentKindOrgMemory, Title: "Fort rule", Content: "Secret rule."})
				att := e.attach("doc_org")
				for call, want := range v.Answers {
					var body func(string) any
					switch {
					case strings.HasPrefix(call, "PUT"):
						body = func(string) any { return obj{"title": "T", "content": "changed"} }
					case strings.HasPrefix(call, "PATCH"):
						body = func(string) any { return obj{"given_by": "mallory"} }
					case strings.HasPrefix(call, "POST") && strings.HasSuffix(call, "attachments"):
						body = func(string) any { return uploadFile("x.txt") }
					}
					if status, out := e.sameAsMissing(strings.ReplaceAll(call, "att_1", att), body); status != want {
						e.t.Errorf("%s = %d, want %d: %s", call, status, want, out)
					}
				}
				if atts, err := e.store.ListDocumentAttachments(context.Background(), "doc_org"); err != nil || len(atts) != 1 {
					e.t.Errorf("attachments = %v, %v", atts, err)
				}
				e.orgDocUntouched()
			})
		}
	})
}

// history:purge is no right to read, with and without role:read for all teams.
func TestOrgMemory_Purge(t *testing.T) {
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, roleRead := range []bool{false, true} {
			e.run(fmt.Sprint("role:read ", roleRead), func(e *orgEnv) {
				grants := []vecGrant{{"history:purge", "*"}, {"memory:read", "self"}}
				if roleRead {
					grants = append(grants, vecGrant{"role:read", "*"})
				}
				e.caller(vecCaller{Kind: "agent", Primary: "none", Grants: grants}, true)
				e.document(&domain.Document{ID: "doc_org", Kind: domain.DocumentKindOrgMemory, Title: "Fort rule", Content: "Secret rule."})
				tool := makePurgeMemoryRevisions(e.mcp())
				// A deleted document is as unknown as one that never was.
				e.document(&domain.Document{ID: "doc_old", Kind: domain.DocumentKindOrgMemory, Title: "Old rule", Content: "Secret."})
				must(e.t, e.store.DeleteDocument(context.Background(), "doc_old", domain.ActorNamed("alice")))
				for _, call := range []string{"GET /v1/documents/%s/revisions", "GET /v1/documents/%s/revisions/1", "POST /v1/documents/%s/revisions/1/restore"} {
					old := e.expect(http.StatusNotFound, e.who, fmt.Sprintf(call, "doc_old"), nil)
					if missing := e.expect(http.StatusNotFound, e.who, fmt.Sprintf(call, "doc_xyz"), nil); strings.ReplaceAll(old, "doc_old", "doc_xyz") != missing {
						e.t.Errorf(call+": %s, but a missing ID: %s", "deleted", old, missing)
					}
				}
				for _, rule := range []obj{{"keep_last": 1, "dry_run": true}, {"revisions": []any{1}}} {
					ask := func(id string) string {
						b := maps.Clone(rule)
						b["target"] = obj{"document": id}
						return strings.ReplaceAll(e.expect(http.StatusNotFound, e.who, "POST /v1/document-revisions/purge", b), id, "{id}")
					}
					if old, missing := ask("doc_old"), ask("doc_xyz"); old != missing {
						e.t.Errorf("purge of a deleted document %v: %s, but a missing ID: %s", rule, old, missing)
					}
				}
				rules := []obj{{"keep_last": 1}, {"keep_last": 1, "dry_run": true}, {"revisions": []any{1}}, {"revisions": []any{1}, "dry_run": true}, {"revisions": []any{7}}}
				for _, rule := range rules {
					status, out := e.sameAsMissing("POST /v1/document-revisions/purge", func(id string) any {
						b := maps.Clone(rule)
						b["target"] = obj{"document": id}
						return b
					})
					if status != http.StatusNotFound {
						e.t.Errorf("purge %v = %d %s", rule, status, out)
					}
					ask := func(id string) string {
						args := maps.Clone(rule)
						args["document"] = id
						if n, ok := args["keep_last"].(int); ok {
							args["keep_last"] = float64(n)
						}
						res := callTool(e.t, tool, e.ctx(e.who), args)
						if !res.IsError {
							e.t.Errorf("MCP purge %v of %s = %s", rule, id, resultText(e.t, res))
						}
						return strings.ReplaceAll(resultText(e.t, res), id, "{id}")
					}
					if org, missing := ask("doc_org"), ask("doc_xyz"); org != missing {
						e.t.Errorf("MCP purge %v: %q, but a missing ID: %q", rule, org, missing)
					}
				}
				for _, dry := range []bool{true, false} {
					if out := e.expect(http.StatusForbidden, e.who, "POST /v1/document-revisions/purge", obj{"target": obj{"org": true}, "keep_last": 1, "dry_run": dry}); strings.Contains(out, `"Documents"`) || strings.Contains(out, `"Revisions"`) {
						e.t.Errorf("org purge = %s", out)
					}
					if res := callTool(e.t, tool, e.ctx(e.who), obj{"org": true, "keep_last": float64(1), "dry_run": dry}); !res.IsError || strings.Contains(resultText(e.t, res), `"Documents"`) {
						e.t.Errorf("MCP org purge = %s", resultText(e.t, res))
					}
				}
				e.orgDocUntouched()
			})
		}
		e.run("with a grant to read", func(e *orgEnv) {
			e.caller(vecCaller{Kind: "agent", Primary: "none", Grants: []vecGrant{{"history:purge", "*"}, {"memory:read", "*"}}}, true)
			e.document(&domain.Document{ID: "doc_org", Kind: domain.DocumentKindOrgMemory, Title: "Fort rule", Content: "Secret rule."})
			e.expect(http.StatusOK, e.who, "POST /v1/document-revisions/purge", obj{"target": obj{"org": true}, "keep_last": 1, "dry_run": true})
			e.expect(http.StatusOK, e.who, "POST /v1/document-revisions/purge", obj{"target": obj{"document": "doc_org"}, "keep_last": 1, "dry_run": true})
		})
	})
}

func (e *orgEnv) mcp() MCPDeps {
	return MCPDeps{Store: e.store, Provisioning: NewProvisioningService(e.store, NewHealthService(), 10), Authz: e.authz()}
}

func TestOrgMemory_Tools(t *testing.T) {
	vectors := loadOrgVectors(t).Tools
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, c := range []struct {
			name    string
			grants  []vecGrant
			allowed bool
		}{
			{"restricted", []vecGrant{{"memory:read", "self"}}, false},
			{"restricted with role:read", []vecGrant{{"memory:read", "self"}, {"role:read", "*"}}, false},
			{"explicit grant", []vecGrant{{"memory:read", "*"}}, true},
		} {
			e.run(c.name, func(e *orgEnv) {
				e.caller(vecCaller{Kind: "agent", Primary: "none", Grants: c.grants}, true)
				e.orgDocs()
				att := e.attach("doc_org")
				deps := e.mcp()
				tools := map[string]server.ToolHandlerFunc{
					"list_memory": makeListMemory(deps), "get_memory": makeGetMemory(deps), "search_memory": makeSearchMemory(deps), "review_memory": makeReviewMemory(deps),
					"list_memory_revisions": makeListMemoryRevisions(deps), "get_memory_revision": makeGetMemoryRevision(deps),
					"list_document_attachments": attachmentTool(deps, false, listAttachmentsTool), "get_document_attachment": attachmentTool(deps, false, getAttachmentTool),
				}
				for _, v := range vectors {
					handler := tools[v.Tool]
					if handler == nil {
						e.t.Fatalf("no tool %s", v.Tool)
					}
					ask := func(doc string) (bool, string) {
						args := maps.Clone(v.Arguments)
						for k, a := range args {
							switch a {
							case "doc_org":
								args[k] = doc
							case "att_1":
								args[k] = att
							}
						}
						res := callTool(e.t, handler, e.ctx(e.who), args)
						return res.IsError, strings.ReplaceAll(resultText(e.t, res), doc, "{id}")
					}
					failed, out := ask("doc_org")
					switch {
					case c.allowed || v.Refused == "left_out":
						if failed || strings.Contains(out, "Fort rule") != c.allowed && v.Tool != "get_document_attachment" && v.Tool != "list_document_attachments" {
							e.t.Errorf("%s = %v %s", v.Tool, failed, out)
						}
					case !failed:
						e.t.Errorf("%s is not refused: %s", v.Tool, out)
					case v.Refused == "not_found":
						if _, missing := ask("doc_xyz"); out != missing || !strings.Contains(out, "not found") {
							e.t.Errorf("%s = %q, but a missing ID: %q", v.Tool, out, missing)
						}
					}
				}
			})
		}
	})
}

func TestOrgMemory_LoadedDocuments(t *testing.T) {
	vectors := loadOrgVectors(t).Loaded
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		for _, v := range vectors {
			e.run(v.ID, func(e *orgEnv) {
				ctx := context.Background()
				principal := "agent:agt_1"
				if v.Caller.Kind == "person" {
					principal = "user:agt_1"
				}
				// Enough to see what the agent of another team had loaded.
				e.caller(v.Caller, true, hiveRule{"subject", []string{principal}, []string{"role:read", "memory:read", "agent:manage", "agent:read", "team:read"}})
				e.team("tm_subject", "full")
				e.team("tm_foreign", "full")
				e.agent(&domain.Agent{ID: "agt_2", Name: "subject", TeamID: "tm_subject"})
				must(e.t, e.store.CreateProject(ctx, &domain.Project{ID: "prj_foreign", Name: "foreign", TeamID: "tm_foreign"}))
				var ids []string
				for _, d := range v.Documents {
					ids = append(ids, d.DocumentID)
					doc := &domain.Document{ID: d.DocumentID, Kind: domain.DocumentKind(d.Kind), Title: d.Title, Content: "c"}
					switch doc.Kind {
					case domain.DocumentKindTeamMemory:
						doc.TeamID = "tm_subject"
					case domain.DocumentKindProjectMemory:
						doc.ProjectID = "prj_foreign"
					case "":
						doc.Kind = domain.DocumentKindOrgMemory
					}
					e.document(doc)
					for n := range d.Number - 1 {
						content := fmt.Sprint("version ", n+2)
						must(e.t, e.store.UpdateDocument(ctx, doc.ID, domain.DocumentUpdate{Title: doc.Title, Content: content}, domain.ActorNamed("alice")))
					}
				}
				_, err := e.store.RecordLoadedDocuments(ctx, "agt_2", ids, time.Now().Add(-time.Minute))
				must(e.t, err)
				for _, d := range v.Documents {
					where := fmt.Sprintf(" WHERE document_id = '%s' AND number = %d", d.DocumentID, d.Number)
					if d.Purged {
						e.exec("UPDATE document_revisions SET purged_at = CURRENT_TIMESTAMP, title = '', content = ''" + where)
					}
					if d.Gone {
						e.exec("DELETE FROM document_revisions" + where)
					}
				}
				got := decode[loadedDocumentsResponse](e.t, []byte(e.expect(http.StatusOK, e.who, "GET /v1/agents/agt_2/loaded-documents", nil)))
				var have, want []string
				for _, d := range got.Documents {
					have = append(have, fmt.Sprint(d.DocumentID, d.Number, d.Kind, d.Title, d.HasContent))
				}
				for _, d := range v.Response.Documents {
					want = append(want, fmt.Sprint(d.DocumentID, d.Number, d.Kind, d.Title, d.HasContent))
				}
				slices.Sort(have)
				slices.Sort(want)
				if !slices.Equal(have, want) || got.Hidden != v.Response.Hidden {
					e.t.Errorf("got %v, hidden %d, want %v, hidden %d", have, got.Hidden, want, v.Response.Hidden)
				}
			})
		}
	})
}

func TestOrgMemory_Provisioning(t *testing.T) {
	vectors := loadOrgVectors(t).Provisioning
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		_ = e.store.CreateModelPreset(context.Background(), &domain.ModelPreset{Name: "frontier", ProviderPattern: "*", ModelPattern: "*frontier*", Priority: 10, Tier: domain.ModelTierFrontier})
		for _, v := range vectors {
			e.run(v.ID, func(e *orgEnv) {
				ctx := context.Background()
				e.caller(v.Caller, true)
				// A team without the setting, for a caller without one.
				if v.Caller.Primary == "" {
					e.team("tm_testers", "none")
				}
				must(e.t, e.store.CreateProject(ctx, &domain.Project{ID: "prj_1", Name: "orbit", TeamID: "tm_testers"}))
				e.exec("UPDATE agents SET project = 'orbit'")
				e.exec("UPDATE teams SET memory = '" + v.Memory + "' WHERE id = 'tm_testers'")
				if v.Memory == "disabled" { // fill the levels all the same
					e.exec("UPDATE teams SET memory = 'enabled'")
				}
				levels := map[string]bool{}
				for i, d := range v.Documents {
					// The most recent of a level comes first.
					doc := &domain.Document{ID: d.ID, UpdatedAt: time.Now().Add(-time.Duration(i) * time.Minute), Load: domain.DocumentLoad(d.Load), Content: strings.Repeat("x", 4*d.Tokens)}
					switch d.Level {
					case "org":
						doc.Kind = domain.DocumentKindOrgMemory
					case "team":
						if v.Caller.Primary == "" {
							continue // it has no team
						}
						doc.Kind, doc.TeamID = domain.DocumentKindTeamMemory, "tm_testers"
					case "project":
						doc.Kind, doc.ProjectID = domain.DocumentKindProjectMemory, "prj_1"
					case "agent":
						doc.Kind, doc.AgentID = domain.DocumentKindMemory, "agt_1"
					}
					levels[d.Level] = true
					e.document(doc)
				}
				e.exec("UPDATE teams SET memory = '" + v.Memory + "' WHERE id = 'tm_testers'")
				budget, _ := v.Response.MemoryBudget.Int64()
				opts := ProvisioningOptions{Model: "plain", ContextWindow: budget * 4}
				if v.Response.Tier == "frontier" {
					opts.Model = "big-frontier"
				}
				got, err := e.mcp().Provisioning.Resolve(e.ctx(e.who), "agt_1", opts)
				must(e.t, err)
				check := func(level string, docs []domain.Document, want []struct{ ID string }) {
					var have, ids []string
					for _, d := range docs {
						if !strings.HasPrefix(d.ID, "synthetic:") {
							have = append(have, d.ID)
						}
					}
					for _, d := range want {
						ids = append(ids, d.ID)
					}
					if !slices.Equal(have, ids) {
						e.t.Errorf("%s memory = %v, want %v", level, have, ids)
					}
				}
				want := v.Response
				counts := domain.ProvisioningReferenceCounts{Org: want.ReferenceCounts.Org, Team: want.ReferenceCounts.Team, Project: want.ReferenceCounts.Project, Memory: want.ReferenceCounts.Memory}
				tokens, _ := want.MemoryTokens.Int64()
				if !levels["team"] && v.Memory == "enabled" { // 20 always + 25 scaffold + a reference
					want.TeamMemory, counts.Team, tokens = nil, 0, tokens-45
				}
				check("org", got.OrgMemory, want.OrgMemory)
				check("team", got.TeamMemory, want.TeamMemory)
				check("project", got.ProjectMemory, want.ProjectMemory)
				check("agent", got.Memory, want.Memory)
				if got.ReferenceCounts != counts || int64(got.MemoryTokens) != tokens || int64(got.MemoryBudgetTokens) != budget || !slices.Equal(got.ScaffoldDropped, want.ScaffoldDropped) {
					e.t.Errorf("counts %+v tokens %d budget %d dropped %v, want %+v %d %d %v", got.ReferenceCounts, got.MemoryTokens, got.MemoryBudgetTokens, got.ScaffoldDropped,
						counts, tokens, budget, want.ScaffoldDropped)
				}
				if raw, err := json.Marshal(got); err != nil || v.Caller.Primary != "full" && strings.Contains(string(raw), "doc_o") {
					e.t.Errorf("provisioning tells of organization memory: %s, %v", raw, err)
				}
			})
		}
	})
}

// What the deployment of testers relies on, with one policy: the agent of a
// restricted team reads its own memory, but no organization memory and none of
// other teams and projects.
func TestOrgMemory_TesterIsolation(t *testing.T) {
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		e.run("tester", func(e *orgEnv) {
			ctx := context.Background()
			self := []string{"memory:read", "memory:write", "role:read", "team:read"}
			e.caller(vecCaller{Kind: "agent", Primary: "none"}, true,
				hiveRule{"self", []string{"agent:agt_1", "agent:agt_dev"}, self})
			e.team("tm_dev", "full")
			e.agent(&domain.Agent{ID: "agt_dev", Name: "dev", TeamID: "tm_dev"})
			for id, team := range map[string]string{"prj-own": "tm_testers", "prj-dev": "tm_dev"} {
				must(e.t, e.store.CreateProject(ctx, &domain.Project{ID: id, Name: id, TeamID: team}))
			}
			e.document(&domain.Document{ID: "doc_org", Kind: domain.DocumentKindOrgMemory, Title: "Org rule", Content: "rule"})
			e.document(&domain.Document{ID: "doc_dev", Kind: domain.DocumentKindTeamMemory, TeamID: "tm_dev", Title: "Dev rule", Content: "rule"})
			e.document(&domain.Document{ID: "doc_prj", Kind: domain.DocumentKindProjectMemory, ProjectID: "prj-dev", Title: "Project rule", Content: "rule"})
			e.document(&domain.Document{ID: "doc_agent", Kind: domain.DocumentKindMemory, AgentID: "agt_dev", Title: "Agent rule", Content: "rule"})
			e.document(&domain.Document{ID: "doc_own", Kind: domain.DocumentKindTeamMemory, TeamID: "tm_testers", Title: "Own rule", Content: "rule"})
			foreign := []string{"doc_org", "doc_dev", "doc_prj", "doc_agent"}
			clean := func(call, out string) {
				e.t.Helper()
				for _, id := range foreign {
					if strings.Contains(out, id) {
						e.t.Errorf("%s shows %s: %s", call, id, out)
					}
				}
			}
			for _, call := range []string{"GET /v1/org/memory", "GET /v1/teams/tm_dev/memory", "GET /v1/projects/prj-dev/memory", "GET /v1/agents/agt_dev/memory", "GET /v1/memory/review?level=org"} {
				status, out := e.request(e.who, call, nil)
				if status != http.StatusForbidden && status != http.StatusNotFound {
					e.t.Errorf("%s = %d %s", call, status, out)
				}
				clean(call, out)
			}
			for _, id := range foreign {
				if status, out := e.request(e.who, "GET /v1/documents/"+id, nil); status != http.StatusForbidden && status != http.StatusNotFound {
					e.t.Errorf("document %s = %d %s", id, status, out)
				}
			}
			for _, call := range []string{"GET /v1/memory/search?q=rule", "GET /v1/documents?q=rule", "GET /v1/agents/me/provisioning", "GET /v1/teams/tm_testers/memory"} {
				out := e.expect(http.StatusOK, e.who, call, nil)
				clean(call, out)
				if !strings.Contains(out, "doc_own") {
					e.t.Errorf("%s lost the own team's memory: %s", call, out)
				}
			}
			// An agent of a full team goes on as before.
			dev := agentIdentity("agt_dev")
			for call, id := range map[string]string{"GET /v1/org/memory": "doc_org", "GET /v1/documents/doc_org": "doc_org", "GET /v1/agents/me/provisioning": "doc_org", "GET /v1/teams/tm_dev/memory": "doc_dev"} {
				if out := e.expect(http.StatusOK, dev, call, nil); !strings.Contains(out, id) {
					e.t.Errorf("%s as dev = %s", call, out)
				}
			}
		})
	})
}

// brokenTeams can't read the team "tm_testers", in a transaction or not. A
// deleted team, the "error" of the vectors, is only not found.
type brokenTeams struct{ domain.Store }

type brokenTeamsTx struct{ domain.GuardedTx }

var errBrokenTeam = errors.New("database is down")

func (s brokenTeams) GetTeam(ctx context.Context, id string) (*domain.Team, error) {
	if id == "tm_testers" {
		return nil, errBrokenTeam
	}
	return s.Store.GetTeam(ctx, id)
}

func (s brokenTeams) GuardedWrite(ctx context.Context, fn func(domain.GuardedTx) error) error {
	return s.Store.GuardedWrite(ctx, func(tx domain.GuardedTx) error { return fn(brokenTeamsTx{tx}) })
}

func (s brokenTeamsTx) GetTeam(ctx context.Context, id string) (*domain.Team, error) {
	if id == "tm_testers" {
		return nil, errBrokenTeam
	}
	return s.GuardedTx.GetTeam(ctx, id)
}

// A team that can't be read restricts: 403, not an error of the server.
func TestOrgMemory_UnreadableTeam(t *testing.T) {
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		setup := func(e *orgEnv, rules ...hiveRule) {
			e.team("tm_testers", "full")
			e.team("tm_dev", "full")
			e.agent(&domain.Agent{ID: "agt_1", Name: "Tess", TeamID: "tm_testers"})
			e.document(&domain.Document{ID: "doc_org", Kind: domain.DocumentKindOrgMemory, Title: "Fort rule", Content: "Secret rule."})
			e.rules(rules...)
			e.store.lateChangeStore.Store = brokenTeams{e.store.lateChangeStore.Store}
			e.t.Cleanup(func() { e.store.lateChangeStore.Store = e.store.lateChangeStore.Store.(brokenTeams).Store })
		}
		e.run("reads", func(e *orgEnv) {
			setup(e)
			for _, call := range []string{"GET /v1/org/memory", "GET /v1/documents/doc_org", "GET /v1/documents/doc_xyz", "GET /v1/memory/doc_org", "DELETE /v1/documents/doc_org", "DELETE /v1/documents/doc_xyz"} {
				e.expect(http.StatusForbidden, agentIdentity("agt_1"), call, nil)
			}
		})
		e.run("move", func(e *orgEnv) {
			manage := []string{"agent:manage", "team:manage"}
			setup(e, hiveRule{"testers", []string{"user:boss"}, manage}, hiveRule{"dev", []string{"user:boss"}, manage})
			if status, out := e.request(personID("boss"), "PUT /v1/agents/agt_1", obj{"name": "Tess", "team_id": "tm_dev"}); status == http.StatusOK {
				e.t.Errorf("moved: %s", out)
			}
			if a, err := e.store.GetAgent(context.Background(), "agt_1"); err != nil || a.TeamID != "tm_testers" {
				e.t.Errorf("agent = %+v, %v", a, err)
			}
		})
	})
}

// A person who may purge but not read organization memory learns nothing of it
// either.
func TestOrgMemory_PurgeByPerson(t *testing.T) {
	forEachOrgEnv(t, func(t *testing.T, e *orgEnv) {
		e.run("person", func(e *orgEnv) {
			e.caller(vecCaller{Kind: "person", Grants: []vecGrant{{"history:purge", "*"}}}, true)
			e.document(&domain.Document{ID: "doc_org", Kind: domain.DocumentKindOrgMemory, Title: "Fort rule", Content: "Secret rule."})
			for _, rule := range []obj{{"keep_last": 1}, {"keep_last": 1, "dry_run": true}, {"revisions": []any{1}}} {
				status, out := e.sameAsMissing("POST /v1/document-revisions/purge", func(id string) any {
					b := maps.Clone(rule)
					b["target"] = obj{"document": id}
					return b
				})
				if status != http.StatusNotFound {
					e.t.Errorf("purge %v = %d %s", rule, status, out)
				}
			}
			e.expect(http.StatusForbidden, e.who, "POST /v1/document-revisions/purge", obj{"target": obj{"org": true}, "keep_last": 1, "dry_run": true})
			e.orgDocUntouched()
		})
	})
}
