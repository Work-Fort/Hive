// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	myHandoff      = "/v1/agents/me/handoff"
	writerHandoff  = "/v1/agents/writer/handoff"
	myProvisioning = "/v1/agents/me/provisioning"
	proofRequired  = "/v1/settings/handoff-proof-required"
)

// handoffNote is a handoff as clients get it.
type handoffNote struct {
	AgentID     string    `json:"agent_id"`
	Content     string    `json:"content"`
	UpdatedAt   time.Time `json:"updated_at"`
	NoteVersion string    `json:"note_version"`
}

// newHandoffEnv has a "writer" and a read-only "reader" on team-a, and an
// "outsider" with the writer's capabilities on team-b.
func newHandoffEnv(t *testing.T) *dbPolicyEnv {
	t.Helper()
	store, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return newHandoffEnvOn(t, store)
}

// newHandoffEnvOn is newHandoffEnv on an open, empty store.
func newHandoffEnvOn(t *testing.T, store domain.Store) *dbPolicyEnv {
	t.Helper()
	e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	for id, team := range map[string]string{"writer": e.teamA.ID, "reader": e.teamA.ID, "outsider": teamB.ID} {
		if err := e.store.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: team}); err != nil {
			t.Fatal(err)
		}
		e.tokens[id] = hiveauth.Identity{Subject: id, Username: id, AuthMethod: "mtls"}
	}
	e.tokens["writer-read-scope"] = hiveauth.Identity{Subject: "writer", Username: "writer", AuthMethod: "apikey", Scopes: []string{"memory:read"}}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok", map[string]any{
		"team": "self", "principals": []string{"writer", "outsider"}, "capabilities": []string{"role:read", "memory:read", "memory:write"}})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "root-tok", map[string]any{
		"team": "self", "principals": []string{"reader"}, "capabilities": []string{"role:read", "memory:read"}})
	return e
}

// bootSession starts a session of the caller: it gets a new proof, and the note
// of an earlier session.
func (e *dbPolicyEnv) bootSession(token string) (ref string, note *domain.ProvisioningHandoff) {
	e.t.Helper()
	p := decodeJSON[domain.ProvisioningResponse](e.t, e.expect(http.StatusOK, http.MethodGet, myProvisioning, token, nil))
	if p.HandoffContextRef == "" {
		e.t.Fatal("provisioning has no handoff_context_ref")
	}
	return p.HandoffContextRef, p.Handoff
}

// putNote saves content with proof ref as the caller's handoff.
func (e *dbPolicyEnv) putNote(token, content, ref string) handoffNote {
	e.t.Helper()
	return decodeJSON[handoffNote](e.t, e.expect(http.StatusOK, http.MethodPut, myHandoff, token, withProof(content, ref)))
}

func withProof(content, ref string) map[string]any {
	return map[string]any{"content": content, "context_ref": ref}
}

// deleteNote sends a DELETE with these If-Match headers.
func (e *dbPolicyEnv) deleteNote(path, token string, ifMatch ...string) int {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodDelete, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, m := range ifMatch {
		req.Header.Add("If-Match", m)
	}
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, req)
	return rr.Code
}

// storedVersion is the version of the agent's verified note, "" for none.
func (e *dbPolicyEnv) storedVersion(agentID string) string {
	e.t.Helper()
	h, err := e.store.GetAgentHandoff(context.Background(), agentID)
	if errors.Is(err, domain.ErrNotFound) {
		return ""
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return h.NoteVersion
}

// revokeAndRegrant takes a role from the agent, which ends with the access it
// had before.
func (e *dbPolicyEnv) revokeAndRegrant(agentID string) {
	e.t.Helper()
	ctx := context.Background()
	if _, err := e.store.GetRole(ctx, "rl-temp"); errors.Is(err, domain.ErrNotFound) {
		if err := e.store.CreateRole(ctx, &domain.Role{ID: "rl-temp", Name: "temp"}); err != nil {
			e.t.Fatal(err)
		}
	}
	for _, roles := range [][]domain.AgentRole{{{RoleID: "rl-temp"}}, nil} {
		if err := e.store.SetAgentRoles(ctx, agentID, roles); err != nil {
			e.t.Fatal(err)
		}
	}
}

func TestHandoff_CRUD(t *testing.T) {
	e := newHandoffEnv(t)
	ref, _ := e.bootSession("writer")
	body := func(s string) map[string]any { return withProof(s, ref) }

	e.expect(http.StatusNotFound, http.MethodGet, myHandoff, "writer", nil)
	e.expect(http.StatusNoContent, http.MethodDelete, myHandoff, "writer", nil)

	put := decodeJSON[handoffNote](t, e.expect(http.StatusOK, http.MethodPut, myHandoff, "writer", body("  # Next\n- run tests \n")))
	if put.AgentID != "writer" || put.Content != "# Next\n- run tests" || put.UpdatedAt.IsZero() || put.NoteVersion == "" {
		t.Fatalf("put = %+v", put)
	}
	// Both paths address the same slot, and reading keeps it.
	for _, path := range []string{myHandoff, "/v1/agents/writer/handoff", myHandoff} {
		got := decodeJSON[handoffNote](t, e.expect(http.StatusOK, http.MethodGet, path, "writer", nil))
		if got != put {
			t.Fatalf("GET %s = %+v, want %+v", path, got, put)
		}
	}

	// Content limits: the size applies to the trimmed bytes.
	limit := strings.Repeat("x", domain.MaxHandoffBytes)
	for _, path := range []string{myHandoff, "/v1/agents/writer/handoff"} {
		for _, bad := range []any{body(""), body(" \n\t"), body(limit + "x"), body(strings.Repeat("é", domain.MaxHandoffBytes/2+1)), body("a\x00b"), map[string]any{}, map[string]any{"context_ref": ref}} {
			if out := e.expect(http.StatusUnprocessableEntity, http.MethodPut, path, "writer", bad); strings.Contains(string(out), ref) {
				t.Errorf("the refusal repeats the proof: %.300s", out)
			}
		}
	}
	if got := decodeJSON[handoffNote](t, e.expect(http.StatusOK, http.MethodGet, myHandoff, "writer", nil)); got != put {
		t.Fatalf("rejected puts changed the handoff: %+v", got)
	}
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/writer/handoff", "writer", body(limit+"\n"))

	version := `"` + e.storedVersion("writer") + `"`
	for range 2 {
		if code := e.deleteNote(writerHandoff, "writer", version); code != http.StatusNoContent {
			t.Errorf("delete = %d", code)
		}
	}
	e.expect(http.StatusNotFound, http.MethodGet, myHandoff, "writer", nil)
}

func TestHandoff_Authz(t *testing.T) {
	e := newHandoffEnv(t)
	ref, _ := e.bootSession("writer")
	body := withProof("note", ref)
	const target = writerHandoff
	e.expect(http.StatusOK, http.MethodPut, myHandoff, "writer", body)

	for _, tc := range []struct {
		token, path   string
		get, put, del int
	}{
		{"", target, 401, 401, 401},
		{"", myHandoff, 401, 401, 401},
		{"outsider", target, 403, 403, 403},
		{"reader", target, 200, 403, 403},
		{"reader", myHandoff, 404, 403, 403},
		{"agent-tok", target, 403, 403, 403},
		{"writer-read-scope", myHandoff, 200, 403, 403},
		{"root-tok", target, 200, 200, 204},
		// An authenticated caller without an agent record.
		{"root-tok", myHandoff, 404, 404, 404},
		{"root-tok", "/v1/agents/missing/handoff", 404, 404, 404},
		// Unprivileged callers cannot probe which agents exist.
		{"outsider", "/v1/agents/missing/handoff", 403, 403, 403},
	} {
		e.expect(tc.get, http.MethodGet, tc.path, tc.token, nil)
		e.expect(tc.put, http.MethodPut, tc.path, tc.token, body)
		if code := e.deleteNote(tc.path, tc.token, `"`+e.storedVersion("writer")+`"`); code != tc.del {
			t.Errorf("DELETE %s as %q = %d, want %d", tc.path, tc.token, code, tc.del)
		}
	}
}

func TestHandoff_Provisioning(t *testing.T) {
	e := newHandoffEnv(t)
	const path = myProvisioning
	const promptPath = "/v1/base-prompts/" + domain.ShutdownHandoffPromptID
	provision := func() (map[string]any, *domain.ProvisioningResponse) {
		t.Helper()
		raw := e.expect(http.StatusOK, http.MethodGet, path, "writer", nil)
		resp := decodeJSON[domain.ProvisioningResponse](t, raw)
		for _, b := range resp.BasePrompts {
			if b.ID == domain.ShutdownHandoffPromptID {
				t.Error("shutdown prompt leaked into base_prompts")
			}
		}
		if len(resp.Memory) != 0 {
			t.Errorf("memory = %+v, want none", resp.Memory)
		}
		return decodeJSON[map[string]any](t, raw), &resp
	}

	fields, resp := provision()
	if _, ok := fields["handoff"]; ok {
		t.Error("handoff present without a saved handoff")
	}
	if !strings.Contains(resp.ShutdownHandoffPrompt, "hive handoff set --content-file -") {
		t.Errorf("seeded shutdown prompt = %q", resp.ShutdownHandoffPrompt)
	}

	note := e.putNote("writer", "resume here", resp.HandoffContextRef)
	for range 2 {
		if _, resp = provision(); resp.Handoff == nil || resp.Handoff.Content != "resume here" || resp.Handoff.UpdatedAt.IsZero() ||
			resp.Handoff.AgentID != "writer" || resp.Handoff.NoteVersion != note.NoteVersion {
			t.Fatalf("handoff = %+v", resp.Handoff)
		}
	}

	// The prompt can be edited and disabled live.
	e.expect(http.StatusOK, http.MethodPatch, promptPath, "root-tok", map[string]any{"content": "custom"})
	if _, resp = provision(); resp.ShutdownHandoffPrompt != "custom" {
		t.Errorf("edited prompt = %q", resp.ShutdownHandoffPrompt)
	}
	e.expect(http.StatusOK, http.MethodPatch, promptPath, "root-tok", map[string]any{"enabled": false})
	if fields, _ = provision(); fields["shutdown_handoff_prompt"] != nil {
		t.Errorf("disabled prompt = %v", fields["shutdown_handoff_prompt"])
	}
	e.expect(http.StatusNoContent, http.MethodDelete, promptPath, "root-tok", nil)
	if fields, _ = provision(); fields["shutdown_handoff_prompt"] != nil {
		t.Errorf("deleted prompt = %v", fields["shutdown_handoff_prompt"])
	}
}

// The proof goes to the session itself and nobody else.
func TestHandoff_ProofStaysSecret(t *testing.T) {
	e := newHandoffEnv(t)
	first, _ := e.bootSession("writer")
	second, _ := e.bootSession("writer")
	if first == second {
		t.Error("two sessions got the same proof")
	}
	e.putNote("writer", "note", first)
	for _, c := range []struct{ path, token string }{
		{myHandoff, "writer"}, {writerHandoff, "root-tok"}, {"/v1/agents/writer/provisioning", "root-tok"},
	} {
		out := string(e.expect(http.StatusOK, http.MethodGet, c.path, c.token, nil))
		if !strings.Contains(out, `"note_version"`) || strings.Contains(out, "context_ref") || strings.Contains(out, first) {
			t.Errorf("GET %s = %s; want the version and no proof", c.path, out)
		}
	}
	// The next session's provisioning has its own proof, not the writer's.
	if out := string(e.expect(http.StatusOK, http.MethodGet, myProvisioning, "writer", nil)); strings.Contains(out, first) {
		t.Error("provisioning returned the proof of the session that wrote the note")
	}
	for _, body := range []map[string]any{
		{"context_ref": first},
		{"content": "x", "context_ref": first, "extra": 1}, // accepted
		{"content": 1, "context_ref": first},
		{"content": "x", "context_ref": []string{first}},
		{"content": "x", "context_ref": first, "contextRef": first},
	} {
		for _, path := range []string{myHandoff, writerHandoff} {
			if code, out := e.do(http.MethodPut, path, "writer", body); strings.Contains(string(out), first) {
				t.Errorf("the answer (%d) repeats the proof: %s", code, out)
			}
		}
	}
	stale := withProof("x", first)
	e.revokeAndRegrant("writer")
	if out := string(e.expect(http.StatusConflict, http.MethodPut, myHandoff, "writer", stale)); strings.Contains(out, first) {
		t.Errorf("the refusal repeats the proof: %s", out)
	}
}

// TestHandoffVectors runs the rules of Proto's
// contract-tests/hive_handoff_context.json.
func TestHandoffVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/hive_handoff_context.json")
	must(t, err)
	var file struct {
		PutRules []struct {
			ID, Proof, Stored string
			Required          bool
			ReplacesVerified  bool `json:"replaces_verified"`
			VerifiedAfter     bool `json:"verified_after"`
		} `json:"put_rules"`
		DeleteRules []struct {
			ID, Stored string
			IfMatch    *string `json:"if_match"`
			Deleted    bool
		} `json:"delete_rules"`
	}
	must(t, json.Unmarshal(raw, &file))
	if len(file.PutRules) == 0 || len(file.DeleteRules) == 0 {
		t.Fatal("no vectors")
	}
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newHandoffEnvOn(t, store)
		for _, c := range file.PutRules {
			e.expect(http.StatusNoContent, http.MethodDelete, proofRequired, "root-tok", nil)
			stale, _ := e.bootSession("writer")
			e.revokeAndRegrant("writer") // also removes the last case's note
			current, _ := e.bootSession("writer")
			before := ""
			switch c.Stored {
			case "verified":
				before = e.putNote("writer", "before", current).NoteVersion
			case "unverified":
				e.expect(http.StatusOK, http.MethodPut, myHandoff, "writer", map[string]any{"content": "before"})
			}
			if c.Required {
				e.expect(http.StatusNoContent, http.MethodPut, proofRequired, "root-tok", nil)
			}
			body := map[string]any{"content": "after"}
			if ref := map[string]string{"current": current, "stale": stale}[c.Proof]; ref != "" {
				body["context_ref"] = ref
			}
			want := http.StatusOK
			switch {
			case c.Proof == "stale":
				want = http.StatusConflict
			case c.Proof == "missing" && (c.Required || c.Stored == "verified"):
				want = http.StatusPreconditionFailed
			}
			if code, out := e.do(http.MethodPut, myHandoff, "writer", body); code != want {
				t.Errorf("%s: put = %d (%s), want %d", c.ID, code, out, want)
			}
			after := e.storedVersion("writer")
			if (after != "") != c.VerifiedAfter {
				t.Errorf("%s: verified note after = %q, want one: %v", c.ID, after, c.VerifiedAfter)
			}
			if before != "" && (after != before) != c.ReplacesVerified {
				t.Errorf("%s: version %q -> %q, want replaced: %v", c.ID, before, after, c.ReplacesVerified)
			}
			// Both readers agree.
			want = http.StatusNotFound
			if c.VerifiedAfter {
				want = http.StatusOK
			}
			e.expect(want, http.MethodGet, myHandoff, "writer", nil)
			if _, note := e.bootSession("writer"); (note != nil) != c.VerifiedAfter {
				t.Errorf("%s: provisioned note = %+v, want one: %v", c.ID, note, c.VerifiedAfter)
			}
		}
		e.expect(http.StatusNoContent, http.MethodDelete, proofRequired, "root-tok", nil)

		for _, c := range file.DeleteRules {
			ref, _ := e.bootSession("writer")
			first := e.putNote("writer", "note", ref).NoteVersion
			real := map[string]string{"nv_example_1": first, "nv_example_2": "nv_other", "hcr_example_session_a": ref}
			if c.Stored == "nv_example_2" {
				real["nv_example_2"] = e.putNote("writer", "note", ref).NoteVersion
			}
			var headers []string
			if c.IfMatch != nil {
				h := *c.IfMatch
				for from, to := range real {
					h = strings.ReplaceAll(h, from, to)
				}
				headers = []string{h}
			}
			want := http.StatusPreconditionFailed
			if c.Deleted {
				want = http.StatusNoContent
			}
			if code := e.deleteNote(myHandoff, "writer", headers...); code != want {
				t.Errorf("%s: delete = %d, want %d", c.ID, code, want)
			}
			if gone := e.storedVersion("writer") == ""; gone != c.Deleted {
				t.Errorf("%s: note gone = %v, want %v", c.ID, gone, c.Deleted)
			}
		}

		// Two headers are a list too, and an empty tag names no version.
		ref, _ := e.bootSession("writer")
		v := `"` + e.putNote("writer", "note", ref).NoteVersion + `"`
		for _, headers := range [][]string{{v, v}, {`""`}, {""}, {strings.Trim(v, `"`)}} {
			if code := e.deleteNote(myHandoff, "writer", headers...); code != http.StatusPreconditionFailed {
				t.Errorf("If-Match %q = %d, want 412", headers, code)
			}
		}
	})
}

// Session B, on a host without any state of session A, gets the note of A and
// clears it with its version.
func TestHandoff_NextSession(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newHandoffEnvOn(t, store)
		refA, note := e.bootSession("writer")
		if note != nil {
			t.Fatalf("first session got a note: %+v", note)
		}
		written := e.putNote("writer", "from A", refA)

		refB, note := e.bootSession("writer")
		if note == nil || note.Content != "from A" || note.NoteVersion != written.NoteVersion {
			t.Fatalf("session B got %+v, want %+v", note, written)
		}
		// A writes once more while B starts: B's cleanup leaves that note.
		again := e.putNote("writer", "from A", refA)
		if code := e.deleteNote(myHandoff, "writer", `"`+note.NoteVersion+`"`); code != http.StatusPreconditionFailed {
			t.Errorf("stale delete = %d, want 412", code)
		}
		if got := e.storedVersion("writer"); got != again.NoteVersion {
			t.Errorf("version = %q, want %q", got, again.NoteVersion)
		}
		if code := e.deleteNote(myHandoff, "writer", `"`+again.NoteVersion+`"`); code != http.StatusNoContent {
			t.Errorf("delete = %d, want 204", code)
		}
		e.putNote("writer", "from B", refB)
	})
}

// A revoked agent's note is gone on every host, although the agent may not
// delete it itself, and regranting the access brings nothing back.
func TestHandoff_Revoked(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newHandoffEnvOn(t, store)
		ref, _ := e.bootSession("writer")
		old := e.putNote("writer", "secret of the old access", ref)

		rules, err := store.ListPolicyRules(context.Background())
		must(t, err)
		rulePath, rule := "", map[string]any{"team": "self", "principals": []string{"writer", "outsider"}}
		for _, r := range rules {
			if strings.Join(r.Principals, " ") == "writer outsider" {
				rulePath = "/v1/policy/rules/" + r.ID
			}
		}
		rule["capabilities"] = []string{"role:read", "memory:read"}
		e.expect(http.StatusOK, http.MethodPut, rulePath, "root-tok", rule)

		e.expect(http.StatusNotFound, http.MethodGet, myHandoff, "writer", nil)
		if _, note := e.bootSession("writer"); note != nil {
			t.Errorf("provisioning still has %+v", note)
		}
		if code := e.deleteNote(myHandoff, "writer", `"`+old.NoteVersion+`"`); code != http.StatusForbidden {
			t.Errorf("delete without memory:write = %d, want 403", code)
		}
		e.expect(http.StatusForbidden, http.MethodPut, myHandoff, "writer", withProof("late", ref))

		rule["capabilities"] = []string{"role:read", "memory:read", "memory:write"}
		e.expect(http.StatusOK, http.MethodPut, rulePath, "root-tok", rule)
		e.expect(http.StatusNotFound, http.MethodGet, myHandoff, "writer", nil)
		e.expect(http.StatusConflict, http.MethodPut, myHandoff, "writer", withProof("late", ref))

		// Nor does the late write touch the note of a newer session.
		fresh, _ := e.bootSession("writer")
		clean := e.putNote("writer", "clean", fresh)
		e.expect(http.StatusConflict, http.MethodPut, myHandoff, "writer", withProof("late", ref))
		if got := e.storedVersion("writer"); got != clean.NoteVersion {
			t.Errorf("version = %q, want %q", got, clean.NoteVersion)
		}
		// A proof is good for its own agent only.
		e.expect(http.StatusConflict, http.MethodPut, myHandoff, "outsider", withProof("x", fresh))
	})
}

func TestHandoff_ProofRequiredSetting(t *testing.T) {
	e := newHandoffEnv(t)
	e.grant("rita", "*", "agent:manage")
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		e.expect(http.StatusForbidden, method, proofRequired, "writer", nil)
		e.expect(http.StatusForbidden, method, proofRequired, "reader-tok", nil)
		e.expect(http.StatusUnauthorized, method, proofRequired, "", nil)
	}
	e.grant("rita", "*", "policy:manage")
	for _, tok := range []string{"root-tok", "reader-tok"} {
		e.expect(http.StatusNotFound, http.MethodGet, proofRequired, tok, nil)
		for range 2 {
			e.expect(http.StatusNoContent, http.MethodPut, proofRequired, tok, nil)
		}
		e.expect(http.StatusNoContent, http.MethodGet, proofRequired, tok, nil)
		e.expect(http.StatusNoContent, http.MethodDelete, proofRequired, tok, nil)
		e.expect(http.StatusNotFound, http.MethodGet, proofRequired, tok, nil)
	}
}
