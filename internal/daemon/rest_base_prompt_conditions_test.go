// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// prompt is the base prompt in a; the headers must hold its revision.
func (e conditionEnv) prompt(what string, a conditionAnswer, code, rev int) basePromptResponse {
	e.t.Helper()
	var p basePromptResponse
	_ = json.Unmarshal([]byte(a.body), &p)
	if a.code != code || p.Revision != rev || a.header.Get("ETag") != documentETag(rev) || a.header.Get("X-Base-Prompt-Revision") != strconv.Itoa(rev) || a.header.Get("X-Document-Revision") != "" {
		e.t.Errorf("%s = %d, revision %d, %v, want %d and revision %d: %s", what, a.code, p.Revision, a.header, code, rev, a.body)
	}
	return p
}

func (e conditionEnv) wantPromptConflict(what string, a conditionAnswer, rev int, actor string) {
	e.t.Helper()
	if a.code != http.StatusConflict || a.CurrentRevision != rev || a.UpdatedBy != actor || a.header.Get("ETag") != documentETag(rev) ||
		a.header.Get("X-Base-Prompt-Revision") != strconv.Itoa(rev) || a.header.Get("X-Document-Revision") != "" || time.Since(a.UpdatedAt).Abs() > time.Hour {
		e.t.Errorf("%s = %d %v, want a conflict with revision %d by %s: %s", what, a.code, a.header, rev, actor, a.body)
	}
}

// wantNoPrompt checks a refusal that tells nothing about the prompt.
func (e conditionEnv) wantNoPrompt(what string, a conditionAnswer, codes ...int) {
	e.t.Helper()
	e.wantNothing(what, a, codes...)
	if rev := a.header.Get("X-Base-Prompt-Revision"); rev != "" {
		e.t.Errorf("%s shows revision %s", what, rev)
	}
}

func TestBasePromptConditionalPatch(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := conditionEnv{newDBPolicyEnvOn(t, store, []string{"root-admin"})}
		ctx := context.Background()
		const root, actor, prompts = "root-tok", "root-admin", "/v1/base-prompts"
		teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
		if err := store.CreateTeam(ctx, teamB); err != nil {
			t.Fatal(err)
		}
		e.expect(http.StatusCreated, "POST", "/v1/policy/rules", root, map[string]any{"team": "team-a", "principals": []string{"carol"}, "capabilities": []string{"team:manage"}})
		names := 0
		create := func(t *testing.T, more map[string]any) basePromptResponse {
			t.Helper()
			names++
			body := map[string]any{"name": fmt.Sprintf("p%d", names), "content": "v1", "provider_pattern": "google", "runtime_pattern": "agy", "model_pattern": "gem*", "priority": 7, "enabled": false, "team_id": e.teamA.ID}
			maps.Copy(body, more)
			return e.in(t).prompt("create", e.send("POST", prompts, root, "", body), http.StatusCreated, 1)
		}
		content := func(text string, base ...any) map[string]any {
			b := map[string]any{"content": text}
			if len(base) > 0 {
				b["base_revision"] = base[0]
			}
			return b
		}

		t.Run("seeded", func(t *testing.T) {
			e := e.in(t)
			if p := e.prompt("get", e.send("GET", prompts+"/bp_global_bounded", root, "", nil), 200, 1); p.UpdatedBy != "" {
				t.Errorf("updated_by = %q", p.UpdatedBy)
			}
		})

		t.Run("create has no base", func(t *testing.T) {
			e := e.in(t)
			for name, a := range map[string]conditionAnswer{
				"If-Match":        e.send("POST", prompts, root, `"1"`, map[string]any{"name": "x", "content": "x"}),
				"If-Match *":      e.send("POST", prompts, root, "*", map[string]any{"name": "x", "content": "x"}),
				"base_revision":   e.send("POST", prompts, root, "", map[string]any{"name": "x", "content": "x", "base_revision": 1}),
				"base_revision 0": e.send("POST", prompts, root, "", map[string]any{"name": "x", "content": "x", "base_revision": 0}),
			} {
				if a.code != http.StatusBadRequest {
					t.Errorf("create with %s = %d: %s", name, a.code, a.body)
				}
			}
		})

		t.Run("writes", func(t *testing.T) {
			e := e.in(t)
			created := create(t, nil)
			url := prompts + "/" + created.ID
			if created.UpdatedBy != actor {
				t.Errorf("created by %q", created.UpdatedBy)
			}
			// Matching saves in every form; what is omitted stays.
			for i, save := range []struct {
				ifMatch string
				base    []any
			}{{`"1"`, nil}, {`W/"2"`, nil}, {`3`, nil}, {"", []any{4}}, {`"5"`, []any{5}}, {"*", nil}, {"", nil}} {
				want := created
				want.Content, want.Revision = fmt.Sprintf("v%d", i+2), i+2
				got := e.prompt("save", e.send("PATCH", url, root, save.ifMatch, content(want.Content, save.base...)), 200, i+2)
				want.UpdatedAt = got.UpdatedAt
				if got != want {
					t.Errorf("save %d = %+v, want %+v", i, got, want)
				}
			}
			current := e.send("GET", url, root, "", nil)
			e.prompt("current", current, 200, 8)
			for name, a := range map[string]conditionAnswer{
				"stale If-Match":       e.send("PATCH", url, root, `"7"`, content("mine")),
				"stale base_revision":  e.send("PATCH", url, root, "", content("mine", 7)),
				"future revision":      e.send("PATCH", url, root, `"99"`, content("mine")),
				"If-Match 0":           e.send("PATCH", url, root, `"0"`, content("mine")),
				"base_revision 0":      e.send("PATCH", url, root, "", content("mine", 0)),
				"stale unchanged text": e.send("PATCH", url, root, `"7"`, content("v8")),
				"stale delete":         e.send("DELETE", url, root, `"7"`, nil),
			} {
				e.wantPromptConflict(name, a, 8, actor)
			}
			for name, a := range map[string]conditionAnswer{
				"both differ":            e.send("PATCH", url, root, `"8"`, content("mine", 7)),
				"negative base_revision": e.send("PATCH", url, root, "", content("mine", -1)),
				"negative If-Match":      e.send("PATCH", url, root, `"-1"`, content("mine")),
				"word":                   e.send("PATCH", url, root, "abc", content("mine")),
				"delete with a word":     e.send("DELETE", url, root, "abc", nil),
			} {
				if a.code != http.StatusBadRequest {
					t.Errorf("%s = %d, want 400: %s", name, a.code, a.body)
				}
			}
			for _, ifMatch := range []string{"", `"8"`} {
				e.prompt("unchanged save", e.send("PATCH", url, root, ifMatch, content("v8")), 200, 8)
			}
			if after := e.send("GET", url, root, "", nil); after.body != current.body {
				t.Errorf("refused and unchanged writes changed the prompt:\n%s\n%s", current.body, after.body)
			}
			if a := e.send("PATCH", url, root, `"8"`, map[string]any{"name": "global-bounded-execution"}); a.code != http.StatusConflict || a.CurrentRevision != 0 {
				t.Errorf("taken name = %d: %s", a.code, a.body)
			}
			if a := e.send("DELETE", url, root, `"8"`, nil); a.code != http.StatusNoContent {
				t.Errorf("delete = %d: %s", a.code, a.body)
			}
			for _, ifMatch := range []string{"", `"8"`, `"9"`} {
				e.wantNoPrompt("save after delete", e.send("PATCH", url, root, ifMatch, content("mine")), 404)
				e.wantNoPrompt("delete after delete", e.send("DELETE", url, root, ifMatch, nil), 404)
			}
			other := create(t, nil)
			if a := e.send("DELETE", prompts+"/"+other.ID, root, "", nil); a.code != http.StatusNoContent {
				t.Errorf("unconditional delete = %d: %s", a.code, a.body)
			}
		})

		// A refused caller learns nothing, whatever it sends.
		t.Run("no disclosure", func(t *testing.T) {
			e := e.in(t)
			own, foreign := create(t, nil), create(t, map[string]any{"team_id": teamB.ID})
			e.prompt("save of the own team", e.send("PATCH", prompts+"/"+own.ID, "carol-tok", `"1"`, content("v2")), 200, 2)
			e.wantPromptConflict("stale save of the own team", e.send("PATCH", prompts+"/"+own.ID, "carol-tok", `"1"`, content("v3")), 2, "carol")
			for _, c := range []struct{ token, id string }{{"reader-tok", own.ID}, {"reader-tok", foreign.ID}, {"carol-tok", foreign.ID}, {"carol-tok", "missing"}} {
				url := prompts + "/" + c.id
				for _, ifMatch := range []string{"", `"1"`, `"9"`, "abc"} {
					e.wantNoPrompt(c.token+" PATCH", e.send("PATCH", url, c.token, ifMatch, content("x")), 403, 404)
					e.wantNoPrompt(c.token+" DELETE", e.send("DELETE", url, c.token, ifMatch, nil), 403, 404)
				}
				e.wantNoPrompt(c.token+" base_revision", e.send("PATCH", url, c.token, "", content("x", 9)), 403, 404)
			}
			// Nor one that may not write to the team it moves the prompt to.
			e.wantNoPrompt("move", e.send("PATCH", prompts+"/"+own.ID, "carol-tok", `"9"`, map[string]any{"team_id": teamB.ID}), 403)

			// The prompt moved after the caller was authorized for its old team.
			text, nine := "x", 9
			_, err := store.UpdateBasePrompt(ctx, foreign.ID, e.teamA.ID, domain.BasePromptUpdate{Content: &text, BaseRevision: &nine}, domain.ActorNamed("carol"))
			for _, err := range []error{err, store.DeleteBasePrompt(ctx, foreign.ID, e.teamA.ID, &nine)} {
				var c *domain.BasePromptRevisionConflictError
				if !errors.Is(err, domain.ErrRevisionConflict) || errors.As(err, &c) {
					t.Errorf("write of a moved prompt = %v", err)
				}
			}
			e.prompt("moved prompt", e.send("GET", prompts+"/"+foreign.ID, root, "", nil), 200, 1)
		})

		// Of several saves from one revision, one succeeds, and its answer is
		// its own version. Unconditional ones keep each other's fields.
		t.Run("race", func(t *testing.T) {
			e := e.in(t)
			url := prompts + "/" + create(t, nil).ID
			const rounds, writers = 5, 6
			for round := range rounds {
				answers := make([]conditionAnswer, writers)
				var wg sync.WaitGroup
				for w := range writers {
					wg.Go(func() {
						answers[w] = e.send("PATCH", url, root, documentETag(round+1), content(fmt.Sprintf("%d-%d", round, w)))
					})
				}
				wg.Wait()
				won := 0
				for w, a := range answers {
					if a.code != 200 {
						e.wantPromptConflict("loser", a, round+2, actor)
						continue
					}
					won++
					if p := e.prompt("winner", a, 200, round+2); p.Content != fmt.Sprintf("%d-%d", round, w) {
						t.Errorf("the winner's answer holds %q", p.Content)
					}
				}
				if won != 1 {
					t.Fatalf("round %d: %d saves succeeded, want 1", round, won)
				}
			}
			changes := []map[string]any{content("free"), {"priority": 42}, {"enabled": true}, {"model_pattern": "opus*"}, {"runtime_pattern": "claude*"}, {"provider_pattern": "anthropic"}}
			var wg sync.WaitGroup
			for _, c := range changes {
				wg.Go(func() {
					if a := e.send("PATCH", url, root, "", c); a.code != 200 {
						t.Errorf("unconditional save = %d: %s", a.code, a.body)
					}
				})
			}
			wg.Wait()
			p := e.prompt("all changes", e.send("GET", url, root, "", nil), 200, rounds+1+len(changes))
			if p.Content != "free" || p.Priority != 42 || !p.Enabled || p.ModelPattern != "opus*" || p.RuntimePattern != "claude*" || p.ProviderPattern != "anthropic" {
				t.Errorf("a change was lost: %+v", p)
			}
		})
	})
}
