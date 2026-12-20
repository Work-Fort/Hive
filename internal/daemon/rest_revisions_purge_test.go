// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"github.com/mark3labs/mcp-go/server"
	"net/http"
	"slices"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

func TestREST_RestoreDocumentRevision(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		ctx := context.Background()
		for _, err := range []error{
			store.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
			store.CreateAgent(ctx, &domain.Agent{ID: "temp", Name: "temp", TeamID: e.teamA.ID}),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
		e.grant("carol", "team-a", "memory:read", "team:read")
		e.tokens["scoped-tok"] = hiveauth.Identity{Subject: "sub-root", Username: "root-admin", AuthMethod: "api_key", Scopes: []string{"memory:read"}}

		for _, path := range []string{"/v1/roles/r1/documents", "/v1/agents/temp/memory", "/v1/teams/" + e.teamA.ID + "/memory", "/v1/org/memory"} {
			id := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, path, "root-tok", map[string]any{"title": "T1", "content": "v1"})).ID
			e.expect(http.StatusOK, http.MethodPut, "/v1/documents/"+id, "root-tok", map[string]any{"title": "T2", "content": "v2"})
			restore := func(code int, number int, tok string) []byte {
				return e.expect(code, http.MethodPost, fmt.Sprintf("/v1/documents/%s/revisions/%d/restore", id, number), tok, nil)
			}
			// Callers who cannot write are refused (403), or told 404 when they cannot read.
			for _, tok := range []string{"reader-tok", "carol-tok", "scoped-tok"} {
				if code, _ := e.do(http.MethodPost, fmt.Sprintf("/v1/documents/%s/revisions/1/restore", id), tok, nil); code != http.StatusForbidden && code != http.StatusNotFound {
					t.Errorf("%s: restore as %s = %d", path, tok, code)
				}
			}
			restore(http.StatusNotFound, 9, "root-tok")

			d := decode[documentResponse](t, restore(http.StatusOK, 1, "root-tok"))
			if d.Title != "T1" || d.Content != "v1" {
				t.Errorf("%s: restored = %+v", path, d)
			}
			if got := revisionLines(t, store, id); !slices.Equal(got, []string{"3 restore root-admin", "2 update root-admin", "1 create root-admin"}) {
				t.Errorf("%s: revisions = %v", path, got)
			}

			// A deleted document comes back under its ID.
			e.expect(http.StatusNoContent, http.MethodDelete, "/v1/documents/"+id, "root-tok", nil)
			d = decode[documentResponse](t, restore(http.StatusOK, 2, "root-tok"))
			if d.ID != id || d.Title != "T2" || d.Content != "v2" {
				t.Errorf("%s: recreated = %+v", path, d)
			}
			e.expect(http.StatusOK, http.MethodGet, "/v1/documents/"+id, "root-tok", nil)

			// A purged version cannot be restored.
			e.expect(http.StatusOK, http.MethodPost, "/v1/document-revisions/purge", "root-tok",
				map[string]any{"target": map[string]any{"document": id}, "revisions": []int{1}})
			restore(http.StatusConflict, 1, "root-tok")
		}

		// Without its owner, a deleted document stays deleted.
		id := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/agents/temp/memory", "root-tok", map[string]any{"title": "T", "content": "x"})).ID
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/agents/temp", "root-tok", nil)
		e.expect(http.StatusConflict, http.MethodPost, "/v1/documents/"+id+"/revisions/1/restore", "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodGet, "/v1/documents/"+id, "root-tok", nil)
	})
}

func TestREST_PurgeDocumentRevisions(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		ctx := context.Background()
		if err := store.CreateAgent(ctx, &domain.Agent{ID: "temp", Name: "temp", TeamID: e.teamA.ID}); err != nil {
			t.Fatal(err)
		}
		e.grant("carol", "team-a", "memory:read", "team:read", "team:memory:write")
		e.grant("dave", "team-a", "history:purge")
		e.tokens["dave-tok"] = hiveauth.Identity{Subject: "sub-dave", Username: "dave", AuthMethod: "oidc"}
		e.tokens["scoped-tok"] = hiveauth.Identity{Subject: "sub-root", Username: "root-admin", AuthMethod: "api_key", Scopes: []string{"memory:read"}}

		many := func(path string, n int) string {
			id := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, path, "root-tok", map[string]any{"title": "T", "content": "1"})).ID
			for i := 2; i <= n; i++ {
				e.expect(http.StatusOK, http.MethodPut, "/v1/documents/"+id, "root-tok", map[string]any{"title": "T", "content": fmt.Sprint(i)})
			}
			return id
		}
		teamDoc := many("/v1/teams/"+e.teamA.ID+"/memory", 4)
		agentDoc := many("/v1/agents/temp/memory", 3)
		orgDoc := many("/v1/org/memory", 3)

		purge := func(code int, tok string, body map[string]any) purgeResponse {
			t.Helper()
			raw := e.expect(code, http.MethodPost, "/v1/document-revisions/purge", tok, body)
			if code != http.StatusOK {
				return purgeResponse{}
			}
			return decode[purgeResponse](t, raw)
		}
		purged := func(id string) []int {
			t.Helper()
			var out []int
			page := decode[revisionListResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/documents/"+id+"/revisions", "root-tok", nil))
			for _, r := range page.Revisions {
				if r.Purged {
					if r.Title != "" || r.PurgedAt == nil || r.PurgedBy == "" {
						t.Errorf("purged revision = %+v", r)
					}
					out = append(out, r.Number)
				}
			}
			slices.Sort(out)
			return out
		}
		target := func(k string, v any) map[string]any { return map[string]any{k: v} }

		// Needs history:purge, on the team of the target. Reading and writing
		// the document is not enough.
		keep := map[string]any{"keep_last": 1}
		withTarget := func(tg map[string]any) map[string]any { return map[string]any{"target": tg, "keep_last": 1} }
		purge(http.StatusForbidden, "carol-tok", withTarget(target("team", e.teamA.ID)))
		purge(http.StatusForbidden, "reader-tok", withTarget(target("document", teamDoc)))
		purge(http.StatusForbidden, "scoped-tok", withTarget(target("document", teamDoc)))
		_ = keep

		// A grant for team-a covers the team's documents, not the organization's.
		purge(http.StatusForbidden, "dave-tok", withTarget(target("org", true)))
		purge(http.StatusForbidden, "dave-tok", withTarget(target("document", orgDoc)))
		purge(http.StatusForbidden, "dave-tok", withTarget(target("role", "r1")))
		if got := purged(orgDoc); len(got) != 0 {
			t.Errorf("org purged %v", got)
		}
		dry := purge(http.StatusOK, "dave-tok", map[string]any{"target": target("team", e.teamA.ID), "keep_last": 2, "dry_run": true})
		if !dry.DryRun || dry.Documents != 1 || dry.Revisions != 2 || len(purged(teamDoc)) != 0 {
			t.Errorf("dry run = %+v, purged %v", dry, purged(teamDoc))
		}
		res := purge(http.StatusOK, "dave-tok", map[string]any{"target": target("team", e.teamA.ID), "keep_last": 2, "reason": "tidy"})
		if res.DryRun || res.Documents != 1 || res.Revisions != 2 || !slices.Equal(purged(teamDoc), []int{1, 2}) {
			t.Errorf("purge = %+v, purged %v", res, purged(teamDoc))
		}
		purge(http.StatusOK, "dave-tok", withTarget(target("agent", "temp")))
		if got := purged(agentDoc); !slices.Equal(got, []int{1, 2}) {
			t.Errorf("agent purged %v", got)
		}

		// Organization memory needs a grant on all teams.
		e.grant("dave", "*", "history:purge")
		purge(http.StatusOK, "dave-tok", withTarget(target("org", true)))
		if got := purged(orgDoc); !slices.Equal(got, []int{1, 2}) {
			t.Errorf("org purged %v", got)
		}

		// before purges by date: nothing is older than a minute, and the
		// current version stays even for a date in the future.
		many2 := many("/v1/org/memory", 3)
		purge(http.StatusOK, "root-tok", map[string]any{"target": target("document", many2), "before": "2000-01-01T00:00:00Z"})
		if got := purged(many2); len(got) != 0 {
			t.Errorf("old date purged %v", got)
		}
		purge(http.StatusOK, "root-tok", map[string]any{"target": target("document", many2), "before": "2999-01-01T00:00:00Z"})
		if got := purged(many2); !slices.Equal(got, []int{1, 2}) {
			t.Errorf("future date purged %v", got)
		}

		// revisions: the current version is refused.
		sec := many("/v1/org/memory", 3)
		e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/document-revisions/purge", "root-tok",
			map[string]any{"target": target("document", sec), "revisions": []int{2, 3}})
		if got := purged(sec); len(got) != 0 {
			t.Errorf("refused purge changed %v", got)
		}
		purge(http.StatusOK, "root-tok", map[string]any{"target": target("document", sec), "revisions": []int{2}})
		if got := purged(sec); !slices.Equal(got, []int{2}) {
			t.Errorf("revisions purged %v", got)
		}
		e.expect(http.StatusNotFound, http.MethodPost, "/v1/document-revisions/purge", "root-tok",
			map[string]any{"target": target("document", sec), "revisions": []int{9}})

		// An unknown target is an error, not a purge of nothing. A known one
		// without old versions is fine.
		for kind, id := range map[string]string{"document": "doc_typo", "agent": "typo", "team": "typo", "project": "typo", "role": "typo"} {
			purge(http.StatusNotFound, "root-tok", withTarget(target(kind, id)))
		}
		if res := purge(http.StatusOK, "root-tok", withTarget(target("agent", "temp"))); res.Revisions != 0 {
			t.Errorf("second purge = %+v", res)
		}

		// Exactly one target and one rule.
		for name, body := range map[string]map[string]any{
			"no target":     {"keep_last": 1},
			"two targets":   {"target": map[string]any{"document": sec, "org": true}, "keep_last": 1},
			"no rule":       {"target": target("org", true)},
			"two rules":     {"target": target("org", true), "keep_last": 1, "before": "2999-01-01T00:00:00Z"},
			"keep_last 0":   {"target": target("org", true), "keep_last": 0},
			"keep_last -1":  {"target": target("org", true), "keep_last": -1},
			"revisions+org": {"target": target("org", true), "revisions": []int{1}},
		} {
			t.Run(name, func(t *testing.T) {
				e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/document-revisions/purge", "root-tok", body)
			})
		}
	})
}

func TestMCP_RestoreAndPurgeMemoryRevisions(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	a, err := e.store.GetAgent(ctx, e.agentA.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.grant(a.ID, "self", "memory:read", "memory:write")
	deps := MCPDeps{Store: e.store, Provisioning: NewProvisioningService(e.store, NewHealthService(), 10), Authz: e.authz}
	c := contextWithAgentID(hiveauth.ContextWithIdentity(ctx, hiveauth.Identity{Subject: a.ID, Username: a.ID, AuthMethod: "mtls"}), a.ID)

	var d memoryDocResponse
	unmarshalResult(t, callTool(t, makeCreateMemory(deps), c, map[string]any{"title": "T", "content": "v1"}), &d)
	for _, content := range []string{"v2", "v3"} {
		callTool(t, makeUpdateMemory(deps), c, map[string]any{"id": d.ID, "content": content})
	}
	var list revisionListResponse
	unmarshalResult(t, callTool(t, makeListMemoryRevisions(deps), c, map[string]any{"id": d.ID}), &list)
	var one revisionResponse
	unmarshalResult(t, callTool(t, makeGetMemoryRevision(deps), c, map[string]any{"id": d.ID, "number": 1}), &one)
	if len(list.Revisions) != 3 || one.Content != "v1" {
		t.Errorf("list = %+v, get = %+v", list, one)
	}
	if res := callTool(t, makeRestoreMemoryRevision(deps), c, map[string]any{"id": d.ID, "number": 1}); res.IsError {
		t.Fatal(resultText(t, res))
	}
	if got := revisionLines(t, e.store, d.ID); !slices.Equal(got, []string{"4 restore " + a.ID, "3 update " + a.ID, "2 update " + a.ID, "1 create " + a.ID}) {
		t.Errorf("revisions = %v", got)
	}

	// Another agent's memory and role documents are not found.
	other := &domain.Document{ID: "doc_other", Kind: domain.DocumentKindMemory, AgentID: "someone-else", Title: "T"}
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: "someone-else", Name: "someone-else", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.store.CreateDocument(ctx, other, domain.ActorNamed("x")); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []server.ToolHandlerFunc{makeListMemoryRevisions(deps), makeRestoreMemoryRevision(deps)} {
		if res := callTool(t, tool, c, map[string]any{"id": other.ID, "number": 1}); !res.IsError {
			t.Errorf("another agent's memory was reachable")
		}
	}

	// purge needs history:purge: without it the tool is refused.
	purgeArgs := map[string]any{"document": d.ID, "keep_last": 1}
	if res := callTool(t, makePurgeMemoryRevisions(deps), c, purgeArgs); !res.IsError {
		t.Error("purge without history:purge")
	}
	e.grant(a.ID, "self", "history:purge")
	if res := callTool(t, makePurgeMemoryRevisions(deps), c, map[string]any{"document": d.ID, "keep_last": 1, "dry_run": true}); res.IsError {
		t.Fatal(resultText(t, res))
	}
	// Nothing is rounded, skipped or guessed, since a purge is final.
	for name, bad := range map[string]map[string]any{
		"fraction":       {"revisions": []any{2.7}},
		"text in list":   {"revisions": []any{float64(1), "2"}},
		"not a list":     {"revisions": "1,2"},
		"keep fraction":  {"keep_last": 1.5},
		"dry_run a word": {"keep_last": float64(1), "dry_run": "yes"},
	} {
		bad["document"] = d.ID
		if res := callTool(t, makePurgeMemoryRevisions(deps), c, bad); !res.IsError {
			t.Errorf("%s: accepted", name)
		}
	}
	var pr purgeResponse
	unmarshalResult(t, callTool(t, makePurgeMemoryRevisions(deps), c, purgeArgs), &pr)
	if pr.Documents != 1 || pr.Revisions != 3 {
		t.Errorf("purge = %+v", pr)
	}
	if res := callTool(t, makePurgeMemoryRevisions(deps), c, map[string]any{"document": d.ID, "revisions": []any{4}}); !res.IsError {
		t.Error("purged the current version")
	}
	if res := callTool(t, makeRestoreMemoryRevision(deps), c, map[string]any{"id": d.ID, "number": 1}); !res.IsError {
		t.Error("restored a purged version")
	}
	if res := callTool(t, makePurgeMemoryRevisions(deps), c, map[string]any{"agent": "someone-else", "keep_last": 1}); !res.IsError {
		t.Error("purged another agent's memory")
	}
}
