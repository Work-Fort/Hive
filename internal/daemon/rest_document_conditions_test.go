// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// conditionEnv sends document requests with an If-Match header.
type conditionEnv struct{ *dbPolicyEnv }

// in is e for a subtest.
func (e conditionEnv) in(t *testing.T) conditionEnv {
	env := *e.dbPolicyEnv
	env.t = t
	return conditionEnv{&env}
}

type conditionAnswer struct {
	code   int
	header http.Header
	body   string
	doc    documentResponse
	// Of a conflict.
	CurrentRevision int       `json:"current_revision"`
	UpdatedBy       string    `json:"updated_by"`
	Actor           string    `json:"actor"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (e conditionEnv) send(method, path, token, ifMatch string, body map[string]any) conditionAnswer {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			e.t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, &buf)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Authorization", "Bearer "+token)
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	w := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(w, r)
	a := conditionAnswer{code: w.Code, header: w.Header(), body: w.Body.String()}
	switch {
	case w.Code == http.StatusConflict:
		_ = json.Unmarshal(w.Body.Bytes(), &a)
	case w.Code < 300 && w.Body.Len() > 0:
		if err := json.Unmarshal(w.Body.Bytes(), &a.doc); err != nil {
			e.t.Fatalf("%s %s: %v in %s", method, path, err, a.body)
		}
	}
	return a
}

// wantRevision checks a success: the body and both headers hold rev.
func (e conditionEnv) wantRevision(what string, a conditionAnswer, code, rev int) {
	e.t.Helper()
	if a.code != code || a.doc.Revision != rev || a.header.Get("ETag") != documentETag(rev) || a.header.Get("X-Document-Revision") != strconv.Itoa(rev) {
		e.t.Errorf("%s = %d, revision %d, ETag %s, X-Document-Revision %s, want %d and revision %d: %s", what, a.code, a.doc.Revision,
			a.header.Get("ETag"), a.header.Get("X-Document-Revision"), code, rev, a.body)
	}
}

// wantConflict checks a 409 that names the current revision and its actor.
func (e conditionEnv) wantConflict(what string, a conditionAnswer, rev int, actor string) {
	e.t.Helper()
	if a.code != http.StatusConflict || a.CurrentRevision != rev || a.UpdatedBy != actor || a.Actor != actor ||
		a.header.Get("ETag") != documentETag(rev) || a.header.Get("X-Document-Revision") != strconv.Itoa(rev) || time.Since(a.UpdatedAt).Abs() > time.Hour {
		e.t.Errorf("%s = %d %v, want a conflict with revision %d by %s: %s", what, a.code, a.header, rev, actor, a.body)
	}
}

// wantNothing checks a refusal that tells nothing about the document.
func (e conditionEnv) wantNothing(what string, a conditionAnswer, codes ...int) {
	e.t.Helper()
	ok := false
	for _, c := range codes {
		ok = ok || a.code == c
	}
	leak := a.header.Get("ETag") + a.header.Get("X-Document-Revision")
	for _, word := range []string{"current_revision", "updated_by", "updated_at", "actor", "root-admin"} {
		if strings.Contains(a.body, word) {
			leak += " " + word
		}
	}
	if !ok || leak != "" {
		e.t.Errorf("%s = %d, want one of %v without a trace of the document; found %q in %v %s", what, a.code, codes, leak, a.header, a.body)
	}
}

func TestDocumentIfMatchAndBaseRevisionConflict(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := conditionEnv{newDBPolicyEnvOn(t, store, []string{"root-admin"})}
		project := &domain.Project{ID: NewID("prj"), Name: "apollo", TeamID: e.teamA.ID}
		role := &domain.Role{ID: NewID("rol"), Name: "dev"}
		teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
		projectB := &domain.Project{ID: NewID("prj"), Name: "gemini", TeamID: teamB.ID}
		ctx := context.Background()
		for _, err := range []error{store.CreateProject(ctx, project), store.CreateRole(ctx, role), store.CreateTeam(ctx, teamB), store.CreateProject(ctx, projectB)} {
			if err != nil {
				t.Fatal(err)
			}
		}

		const root, actor = "root-tok", "root-admin"
		body := func(content string, base ...any) map[string]any {
			b := map[string]any{"title": "Doc", "content": content}
			if len(base) > 0 {
				b["base_revision"] = base[0]
			}
			return b
		}
		teamPath, projectPath := "/v1/teams/"+e.teamA.ID+"/memory", "/v1/projects/"+project.ID+"/memory"
		kinds := []struct {
			name, create string
			own          string // path for PUT and DELETE besides /v1/documents
		}{
			{"role", "/v1/roles/" + role.ID + "/documents", ""},
			{"agent", "/v1/agents/" + e.agentA.ID + "/memory", ""},
			{"team", teamPath, teamPath},
			{"project", projectPath, projectPath},
			{"org", "/v1/org/memory", "/v1/org/memory"},
		}
		for _, k := range kinds {
			t.Run(k.name, func(t *testing.T) {
				e := e.in(t)
				// A create has no base.
				for name, a := range map[string]conditionAnswer{
					"If-Match":        e.send("POST", k.create, root, `"1"`, body("x")),
					"If-Match *":      e.send("POST", k.create, root, `*`, body("x")),
					"base_revision":   e.send("POST", k.create, root, "", body("x", 1)),
					"base_revision 0": e.send("POST", k.create, root, "", body("x", 0)),
				} {
					if a.code != http.StatusBadRequest {
						t.Errorf("create with %s = %d: %s", name, a.code, a.body)
					}
				}
				paths := []string{"/v1/documents/"}
				if k.own != "" {
					paths = append(paths, k.own+"/")
				}
				for _, path := range paths {
					created := e.send("POST", k.create, root, "", body("v1"))
					e.wantRevision("create", created, http.StatusCreated, 1)
					id := created.doc.ID
					doc, url := "/v1/documents/"+id, path+id
					e.wantRevision("get", e.send("GET", doc, root, "", nil), 200, 1)
					if k.name != "role" {
						e.wantRevision("get memory", e.send("GET", "/v1/memory/"+id, root, "", nil), 200, 1)
					}

					// Matching saves, in every form of the revision.
					for i, save := range []struct {
						ifMatch string
						base    []any
					}{{`"1"`, nil}, {`W/"2"`, nil}, {`3`, nil}, {"", []any{4}}, {`"5"`, []any{5}}, {"*", nil}, {"", nil}} {
						text := fmt.Sprintf("v%d", i+2)
						a := e.send("PUT", url, root, save.ifMatch, body(text, save.base...))
						e.wantRevision("save "+text, a, 200, i+2)
						if a.doc.Content != text {
							t.Errorf("save %s returned %q", text, a.doc.Content)
						}
					}
					current := e.send("GET", doc, root, "", nil)
					e.wantRevision("current", current, 200, 8)

					// Stale saves, also of the current text.
					for name, a := range map[string]conditionAnswer{
						"stale If-Match":       e.send("PUT", url, root, `"7"`, body("mine")),
						"stale base_revision":  e.send("PUT", url, root, "", body("mine", 7)),
						"future revision":      e.send("PUT", url, root, `"99"`, body("mine")),
						"If-Match 0":           e.send("PUT", url, root, `"0"`, body("mine")),
						"base_revision 0":      e.send("PUT", url, root, "", body("mine", 0)),
						"stale unchanged text": e.send("PUT", url, root, `"7"`, body("v8")),
						"stale delete":         e.send("DELETE", url, root, `"7"`, nil),
						"stale restore":        e.send("POST", doc+"/revisions/1/restore", root, `"7"`, nil),
					} {
						e.wantConflict(name, a, 8, actor)
					}
					for name, a := range map[string]conditionAnswer{
						"both differ":            e.send("PUT", url, root, `"8"`, body("mine", 7)),
						"negative base_revision": e.send("PUT", url, root, "", body("mine", -1)),
						"negative If-Match":      e.send("PUT", url, root, `"-1"`, body("mine")),
						"word":                   e.send("PUT", url, root, `"abc"`, body("mine")),
						"list":                   e.send("PUT", url, root, `"7", "8"`, body("mine")),
						"half quoted":            e.send("PUT", url, root, `"8`, body("mine")),
						"weak without quotes":    e.send("PUT", url, root, `W/8`, body("mine")),
						"signed":                 e.send("PUT", url, root, `+8`, body("mine")),
						"delete with a word":     e.send("DELETE", url, root, "abc", nil),
						"restore with a word":    e.send("POST", doc+"/revisions/1/restore", root, "abc", nil),
					} {
						if a.code != http.StatusBadRequest {
							t.Errorf("%s = %d, want 400: %s", name, a.code, a.body)
						}
					}

					// Saving the current text changes nothing, not even the time.
					for _, ifMatch := range []string{"", `"8"`} {
						e.wantRevision("unchanged save", e.send("PUT", url, root, ifMatch, body("v8")), 200, 8)
					}
					after := e.send("GET", doc, root, "", nil)
					if after.body != current.body {
						t.Errorf("refused and unchanged writes changed the document:\n%s\n%s", current.body, after.body)
					}

					rev := 8
					if k.name != "role" {
						marks := "/v1/memory/" + id + "/marks"
						given := map[string]any{"given_by": "kaz"}
						e.wantConflict("stale marks", e.send("PATCH", marks, root, `"7"`, given), 8, actor)
						e.wantRevision("marks", e.send("PATCH", marks, root, `"8"`, given), 200, 9)
						e.wantConflict("stale unchanged marks", e.send("PATCH", marks, root, `"8"`, given), 9, actor)
						e.wantRevision("unconditional marks", e.send("PATCH", marks, root, "", map[string]any{"given_by": ""}), 200, 10)
						if a := e.send("PATCH", marks, root, "x", given); a.code != 400 {
							t.Errorf("marks with a word = %d", a.code)
						}
						rev = 10
					}
					restored := e.send("POST", doc+"/revisions/1/restore", root, documentETag(rev), nil)
					e.wantRevision("restore", restored, 200, rev+1)
					if restored.doc.Content != "v1" {
						t.Errorf("restored %q", restored.doc.Content)
					}

					// Deleted: gone with and without a condition, never brought back by a save.
					if a := e.send("DELETE", url, root, documentETag(rev+1), nil); a.code != http.StatusNoContent {
						t.Errorf("delete = %d: %s", a.code, a.body)
					}
					for _, ifMatch := range []string{"", documentETag(rev + 1), documentETag(rev + 2)} {
						e.wantNothing("save after delete", e.send("PUT", url, root, ifMatch, body("mine")), http.StatusNotFound)
					}
					e.wantConflict("stale restore after delete", e.send("POST", doc+"/revisions/1/restore", root, documentETag(rev+1), nil), rev+2, actor)
					e.wantRevision("restore after delete", e.send("POST", doc+"/revisions/1/restore", root, documentETag(rev+2), nil), 200, rev+3)
					if a := e.send("DELETE", url, root, "", nil); a.code != http.StatusNoContent {
						t.Errorf("unconditional delete = %d: %s", a.code, a.body)
					}
				}
			})
		}

		// A refused caller learns nothing, whatever it sends.
		t.Run("no disclosure", func(t *testing.T) {
			e := e.in(t)
			for _, k := range kinds {
				id := e.send("POST", k.create, root, "", body("secret")).doc.ID
				type request struct {
					method, path string
					body         map[string]any
				}
				requests := []request{
					{"PUT", "/v1/documents/" + id, body("x")}, {"DELETE", "/v1/documents/" + id, nil},
					{"POST", "/v1/documents/" + id + "/revisions/1/restore", nil},
				}
				if k.name != "role" {
					requests = append(requests, request{"PATCH", "/v1/memory/" + id + "/marks", map[string]any{"given_by": "x"}})
				}
				if k.own != "" {
					requests = append(requests, request{"PUT", k.own + "/" + id, body("x")}, request{"DELETE", k.own + "/" + id, nil})
				}
				for _, r := range requests {
					for _, ifMatch := range []string{"", `"1"`, `"9"`, "abc"} {
						e.wantNothing(k.name+" "+r.method+" "+r.path+" If-Match "+ifMatch, e.send(r.method, r.path, "reader-tok", ifMatch, r.body), 403, 404)
					}
					if r.method == "PUT" {
						b := maps.Clone(r.body)
						b["base_revision"] = 9
						e.wantNothing(k.name+" "+r.method+" "+r.path+" base_revision", e.send(r.method, r.path, "reader-tok", "", b), 403, 404)
					}
				}
				// An allowed caller on a path of another owner.
				for _, path := range []string{"/v1/teams/" + teamB.ID + "/memory/", "/v1/projects/" + projectB.ID + "/memory/", "/v1/org/memory/"} {
					if path == k.own+"/" {
						continue
					}
					e.wantNothing(k.name+" PUT "+path, e.send("PUT", path+id, root, `"9"`, body("x")), 404)
					e.wantNothing(k.name+" DELETE "+path, e.send("DELETE", path+id, root, `"9"`, nil), 404)
				}
			}
		})

		// Of several saves from one revision, one succeeds; its answer is its
		// own version, whatever follows.
		t.Run("race", func(t *testing.T) {
			e := e.in(t)
			id := e.send("POST", "/v1/org/memory", root, "", body("v1")).doc.ID
			const rounds, writers = 5, 6
			for round := range rounds {
				answers := make([]conditionAnswer, writers)
				var wg sync.WaitGroup
				for w := range writers {
					wg.Go(func() {
						answers[w] = e.send("PUT", "/v1/org/memory/"+id, root, documentETag(round+1), body(fmt.Sprintf("%d-%d", round, w)))
					})
				}
				wg.Wait()
				won := 0
				for w, a := range answers {
					if a.code == 200 {
						won++
						e.wantRevision("winner", a, 200, round+2)
						if want := fmt.Sprintf("%d-%d", round, w); a.doc.Content != want {
							t.Errorf("the winner's answer holds %q, want %q", a.doc.Content, want)
						}
						continue
					}
					e.wantConflict("loser", a, round+2, actor)
				}
				if won != 1 {
					t.Fatalf("round %d: %d saves succeeded, want 1", round, won)
				}
			}
			// Unconditional saves all succeed, each with its own text and revision.
			var wg sync.WaitGroup
			revisions := make([]int, writers)
			for w := range writers {
				wg.Go(func() {
					text := fmt.Sprintf("free-%d", w)
					a := e.send("PUT", "/v1/documents/"+id, root, "", body(text))
					revisions[w] = a.doc.Revision
					stored, err := store.GetDocumentRevision(ctx, id, max(a.doc.Revision, 1))
					if a.code != 200 || a.doc.Content != text || err != nil || stored.Content != text || a.header.Get("ETag") != documentETag(a.doc.Revision) {
						t.Errorf("unconditional save of %q = %d, revision %d holds %+v, %v: %s", text, a.code, a.doc.Revision, stored, err, a.body)
					}
				})
			}
			wg.Wait()
			seen := map[int]bool{}
			for _, r := range revisions {
				seen[r] = true
			}
			if len(seen) != writers {
				t.Errorf("revisions of %d saves = %v", writers, revisions)
			}
		})
	})
}

func TestMCP_UpdateMemoryBaseRevision(t *testing.T) {
	env := setupTestEnv(t)
	deps, ctx := env.deps, env.ctx
	created := callTool(t, makeCreateMemory(deps), ctx, map[string]any{"title": "Notes", "content": "v1"})
	doc := decode[memoryDocResponse](t, []byte(resultText(t, created)))
	if doc.Revision != 1 {
		t.Fatalf("created = %+v", doc)
	}
	update := func(args map[string]any) (bool, string) {
		t.Helper()
		args["id"] = doc.ID
		res := callTool(t, makeUpdateMemory(deps), ctx, args)
		return !res.IsError, resultText(t, res)
	}
	if ok, out := update(map[string]any{"content": "v2", "base_revision": float64(1)}); !ok || !strings.Contains(out, `"revision": 2`) {
		t.Errorf("matching update = %s", out)
	}
	for _, base := range []float64{0, 1, 3} {
		ok, out := update(map[string]any{"content": "v3", "base_revision": base})
		if ok || !strings.Contains(out, "nothing was saved") || !strings.Contains(out, "current revision is 2") || !strings.Contains(out, " changed the document at 20") {
			t.Errorf("update from revision %v = %s", base, out)
		}
	}
	for _, base := range []any{float64(-1), 1.5, "1", true} {
		if ok, out := update(map[string]any{"content": "v3", "base_revision": base}); ok || !strings.Contains(out, "invalid base_revision") {
			t.Errorf("base_revision %v = %s", base, out)
		}
	}
	if ok, out := update(map[string]any{"content": "v3"}); !ok || !strings.Contains(out, `"revision": 3`) {
		t.Errorf("unconditional update = %s", out)
	}
	if out := resultText(t, callTool(t, makeListMemory(deps), ctx, map[string]any{})); !strings.Contains(out, `"revision": 3`) {
		t.Errorf("list = %s", out)
	}
	if out := resultText(t, callTool(t, makeGetMemory(deps), ctx, map[string]any{"id": doc.ID})); !strings.Contains(out, `"revision": 3`) {
		t.Errorf("get = %s", out)
	}
}
