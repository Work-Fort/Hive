// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

type prefDoc struct {
	Namespace string         `json:"namespace"`
	Value     map[string]any `json:"value"`
	Revision  int64          `json:"revision"`
	UpdatedAt *string        `json:"updated_at"`
}

type prefReq struct {
	method, path, token, body, contentType string
	headers                                map[string]string
}

func (e *dbPolicyEnv) pref(r prefReq) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body))
	if r.token != "" {
		req.Header.Set("Authorization", "Bearer "+r.token)
	}
	if r.body != "" {
		ct := r.contentType
		if ct == "" {
			ct = mergePatchContentType
		}
		req.Header.Set("Content-Type", ct)
	}
	for k, v := range r.headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, req)
	return rr
}

func decodePrefDoc(t *testing.T, rr *httptest.ResponseRecorder) prefDoc {
	t.Helper()
	var d prefDoc
	if err := json.Unmarshal(rr.Body.Bytes(), &d); err != nil {
		t.Fatalf("decode %s: %v", rr.Body.String(), err)
	}
	return d
}

func valueJSON(t *testing.T, v map[string]any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestREST_Preferences(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const p = "/v1/me/preferences/scope"

	// Unauthenticated: rejected.
	if rr := e.pref(prefReq{method: http.MethodGet, path: p}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d", rr.Code)
	}

	// Never written: {} / 0 / null, ETag "0".
	rr := e.pref(prefReq{method: http.MethodGet, path: p, token: "reader-tok"})
	if rr.Code != http.StatusOK || rr.Header().Get("ETag") != `"0"` {
		t.Fatalf("never written = %d %q %s", rr.Code, rr.Header().Get("ETag"), rr.Body)
	}
	if d := decodePrefDoc(t, rr); d.Namespace != "scope" || d.Revision != 0 || d.UpdatedAt != nil || d.Value == nil || len(d.Value) != 0 {
		t.Fatalf("never written body = %s", rr.Body)
	}

	// PATCH with merge-patch+json creates revision 1.
	rr = e.pref(prefReq{method: http.MethodPatch, path: p, token: "reader-tok", body: `{"theme":"dark","nav":{"open":true}}`})
	if rr.Code != http.StatusOK || rr.Header().Get("ETag") != `"1"` {
		t.Fatalf("patch = %d %q %s", rr.Code, rr.Header().Get("ETag"), rr.Body)
	}
	if d := decodePrefDoc(t, rr); d.Revision != 1 || d.UpdatedAt == nil {
		t.Fatalf("patch body = %s", rr.Body)
	}

	// Another device patches a different key with plain application/json:
	// both keys survive; null deletes a key.
	rr = e.pref(prefReq{method: http.MethodPatch, path: p, token: "reader-tok", contentType: "application/json; charset=utf-8",
		body: `{"density":"compact","nav":{"open":null,"width":240}}`})
	if rr.Code != http.StatusOK {
		t.Fatalf("json patch = %d %s", rr.Code, rr.Body)
	}
	if d := decodePrefDoc(t, rr); d.Revision != 2 || valueJSON(t, d.Value) != `{"density":"compact","nav":{"width":240},"theme":"dark"}` {
		t.Fatalf("merged = %s", rr.Body)
	}

	// ETag / If-None-Match.
	if rr := e.pref(prefReq{method: http.MethodGet, path: p, token: "reader-tok", headers: map[string]string{"If-None-Match": `"2"`}}); rr.Code != http.StatusNotModified || rr.Body.Len() != 0 {
		t.Fatalf("If-None-Match current = %d %s", rr.Code, rr.Body)
	}
	if rr := e.pref(prefReq{method: http.MethodGet, path: p, token: "reader-tok", headers: map[string]string{"If-None-Match": `"1"`}}); rr.Code != http.StatusOK {
		t.Fatalf("If-None-Match stale = %d", rr.Code)
	}

	// If-Match: stale -> 412, current -> ok.
	if rr := e.pref(prefReq{method: http.MethodPatch, path: p, token: "reader-tok", body: `{"x":1}`, headers: map[string]string{"If-Match": `"1"`}}); rr.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match = %d %s", rr.Code, rr.Body)
	}
	if rr := e.pref(prefReq{method: http.MethodPatch, path: p, token: "reader-tok", body: `{"x":1}`, headers: map[string]string{"If-Match": `bogus`}}); rr.Code != http.StatusBadRequest {
		t.Fatalf("malformed If-Match = %d %s", rr.Code, rr.Body)
	}
	rr = e.pref(prefReq{method: http.MethodPut, path: p, token: "reader-tok", contentType: "application/json", body: `{"only":true}`,
		headers: map[string]string{"If-Match": `"2"`}})
	if rr.Code != http.StatusOK || rr.Header().Get("ETag") != `"3"` {
		t.Fatalf("put = %d %s", rr.Code, rr.Body)
	}
	if d := decodePrefDoc(t, rr); valueJSON(t, d.Value) != `{"only":true}` {
		t.Fatalf("put replaced = %s", rr.Body)
	}
	// PUT does not take merge patches.
	if rr := e.pref(prefReq{method: http.MethodPut, path: p, token: "reader-tok", body: `{}`}); rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("put merge-patch = %d %s", rr.Code, rr.Body)
	}
	if rr := e.pref(prefReq{method: http.MethodPatch, path: p, token: "reader-tok", contentType: "text/plain", body: `{}`}); rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("patch text/plain = %d %s", rr.Code, rr.Body)
	}

	// Self-isolation: other callers (even admins and agents) see nothing of rita's.
	for _, tok := range []string{"root-tok", "carol-tok", "agent-tok"} {
		rr := e.pref(prefReq{method: http.MethodGet, path: p, token: tok})
		if rr.Code != http.StatusOK || decodePrefDoc(t, rr).Revision != 0 {
			t.Fatalf("%s sees %d %s", tok, rr.Code, rr.Body)
		}
	}
	// An mTLS agent has its own settings, keyed by its canonical name.
	if rr := e.pref(prefReq{method: http.MethodPatch, path: p, token: "agent-tok", body: `{"agent":1}`}); rr.Code != http.StatusOK {
		t.Fatalf("agent patch = %d %s", rr.Code, rr.Body)
	}
	if got, err := e.store.GetUserPreference(context.Background(), e.agentA.ID, "scope"); err != nil || got.Revision != 1 {
		t.Fatalf("agent row = %+v, %v", got, err)
	}
	// Rita's row is keyed by her OIDC subject, not her username.
	if _, err := e.store.GetUserPreference(context.Background(), "rita", "scope"); err == nil {
		t.Fatal("row keyed by username")
	}
	if got, err := e.store.GetUserPreference(context.Background(), "sub-rita", "scope"); err != nil || got.Revision != 3 {
		t.Fatalf("subject row = %+v, %v", got, err)
	}

	// List: all namespaces in one round trip.
	if rr := e.pref(prefReq{method: http.MethodPatch, path: "/v1/me/preferences/hive", token: "reader-tok", body: `{"tab":"agents"}`}); rr.Code != http.StatusOK {
		t.Fatalf("second namespace = %d", rr.Code)
	}
	rr = e.pref(prefReq{method: http.MethodGet, path: "/v1/me/preferences", token: "reader-tok"})
	var list struct {
		Preferences map[string]prefDoc `json:"preferences"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rr.Code, rr.Body)
	}
	if len(list.Preferences) != 2 || list.Preferences["scope"].Revision != 3 || valueJSON(t, list.Preferences["hive"].Value) != `{"tab":"agents"}` ||
		list.Preferences["scope"].Namespace != "scope" || list.Preferences["hive"].Namespace != "hive" || list.Preferences["hive"].UpdatedAt == nil {
		t.Fatalf("list body = %s", rr.Body)
	}
	// Each entry is exactly the single-namespace document.
	single := e.pref(prefReq{method: http.MethodGet, path: "/v1/me/preferences/hive", token: "reader-tok"})
	var raw struct {
		Preferences map[string]json.RawMessage `json:"preferences"`
	}
	var entry, doc map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(raw.Preferences["hive"], &entry)
	_ = json.Unmarshal(single.Body.Bytes(), &doc)
	delete(doc, "$schema")
	if valueJSON(t, entry) != valueJSON(t, doc) {
		t.Fatalf("list entry %s != document %s", raw.Preferences["hive"], single.Body)
	}
	rr = e.pref(prefReq{method: http.MethodGet, path: "/v1/me/preferences", token: "carol-tok"})
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) == "" || strings.Contains(rr.Body.String(), "agents") {
		t.Fatalf("carol list = %d %s", rr.Code, rr.Body)
	}

	// DELETE resets (204); old ETags never match again.
	if rr := e.pref(prefReq{method: http.MethodDelete, path: p, token: "reader-tok", headers: map[string]string{"If-Match": `"2"`}}); rr.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale delete = %d", rr.Code)
	}
	if rr := e.pref(prefReq{method: http.MethodDelete, path: p, token: "reader-tok"}); rr.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rr.Code, rr.Body)
	}
	rr = e.pref(prefReq{method: http.MethodGet, path: p, token: "reader-tok"})
	if d := decodePrefDoc(t, rr); d.Revision != 4 || len(d.Value) != 0 || rr.Header().Get("ETag") != `"4"` {
		t.Fatalf("after reset = %s", rr.Body)
	}
	if rr := e.pref(prefReq{method: http.MethodDelete, path: "/v1/me/preferences/never", token: "reader-tok"}); rr.Code != http.StatusNoContent {
		t.Fatalf("delete never written = %d", rr.Code)
	}
}

func TestREST_PreferencesListETag(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const all = "/v1/me/preferences"
	list := func(ifNoneMatch string) *httptest.ResponseRecorder {
		t.Helper()
		r := prefReq{method: http.MethodGet, path: all, token: "reader-tok"}
		if ifNoneMatch != "" {
			r.headers = map[string]string{"If-None-Match": ifNoneMatch}
		}
		return e.pref(r)
	}
	etagOf := func() string {
		t.Helper()
		rr := list("")
		et := rr.Header().Get("ETag")
		if rr.Code != http.StatusOK || len(et) < 3 || et[0] != '"' || et[len(et)-1] != '"' {
			t.Fatalf("list = %d ETag %q %s", rr.Code, et, rr.Body)
		}
		return et
	}
	write := func(method, path, body string) {
		t.Helper()
		r := prefReq{method: method, path: path, token: "reader-tok", body: body}
		if method == http.MethodPut {
			r.contentType = "application/json"
		}
		if rr := e.pref(r); rr.Code != http.StatusOK && rr.Code != http.StatusNoContent {
			t.Fatalf("%s %s = %d %s", method, path, rr.Code, rr.Body)
		}
	}

	// Empty set: fixed ETag, {} body, 304 when unchanged.
	empty := etagOf()
	if empty != `"`+emptyPreferencesETag+`"` {
		t.Fatalf("empty ETag = %s", empty)
	}
	if rr := list(""); !strings.HasSuffix(strings.TrimSpace(rr.Body.String()), `"preferences":{}}`) {
		t.Fatalf("empty body = %s", rr.Body)
	}
	if rr := list(empty); rr.Code != http.StatusNotModified || rr.Body.Len() != 0 || rr.Header().Get("ETag") != empty {
		t.Fatalf("empty 304 = %d %q %s", rr.Code, rr.Header().Get("ETag"), rr.Body)
	}

	write(http.MethodPatch, all+"/scope", `{"theme":"dark"}`)
	e1 := etagOf()
	if e1 == empty || len(e1) != 18 {
		t.Fatalf("ETag after first write = %s", e1)
	}
	// Stable across reads; 304 when unchanged (also among a list of ETags).
	if again := etagOf(); again != e1 {
		t.Fatalf("ETag not stable: %s then %s", e1, again)
	}
	if rr := list(`"nope", ` + e1); rr.Code != http.StatusNotModified || rr.Body.Len() != 0 {
		t.Fatalf("304 = %d %s", rr.Code, rr.Body)
	}
	// Another caller's writes do not touch it.
	if rr := e.pref(prefReq{method: http.MethodPatch, path: all + "/scope", token: "carol-tok", body: `{"x":1}`}); rr.Code != http.StatusOK {
		t.Fatalf("carol patch = %d", rr.Code)
	}
	if etagOf() != e1 {
		t.Fatal("another caller's write changed the ETag")
	}

	// A PATCH changes it; the old ETag no longer gives 304.
	write(http.MethodPatch, all+"/scope", `{"theme":"light"}`)
	e2 := etagOf()
	if e2 == e1 {
		t.Fatal("ETag unchanged after PATCH")
	}
	if rr := list(e1); rr.Code != http.StatusOK || rr.Body.Len() == 0 {
		t.Fatalf("stale If-None-Match = %d %s", rr.Code, rr.Body)
	}

	// A PATCH in another namespace changes it.
	write(http.MethodPatch, all+"/hive", `{"tab":"agents"}`)
	e3 := etagOf()
	if e3 == e2 {
		t.Fatal("ETag unchanged after PATCH of another namespace")
	}
	// A PUT changes it.
	write(http.MethodPut, all+"/hive", `{"tab":"teams"}`)
	e4 := etagOf()
	if e4 == e3 {
		t.Fatal("ETag unchanged after PUT")
	}

	// A DELETE changes it, and never returns to an earlier value.
	write(http.MethodDelete, all+"/hive", "")
	e5 := etagOf()
	if e5 == e4 || e5 == e3 {
		t.Fatalf("ETag after DELETE = %s (before %s, %s)", e5, e4, e3)
	}
	write(http.MethodDelete, all+"/scope", "")
	if got := etagOf(); got != empty {
		t.Fatalf("ETag after deleting everything = %s", got)
	}
}

func TestREST_PreferenceLimits(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	for _, tc := range []struct {
		name, method, path, body string
		want                     int
	}{
		{"bad namespace", http.MethodGet, "/v1/me/preferences/Bad_NS", "", http.StatusBadRequest},
		{"bad namespace patch", http.MethodPatch, "/v1/me/preferences/1abc", `{}`, http.StatusBadRequest},
		{"long namespace", http.MethodPut, "/v1/me/preferences/a" + strings.Repeat("b", 63), `{}`, http.StatusBadRequest},
		{"bad namespace delete", http.MethodDelete, "/v1/me/preferences/-x", "", http.StatusBadRequest},
		{"array value", http.MethodPatch, "/v1/me/preferences/scope", `[1]`, http.StatusBadRequest},
		{"null value", http.MethodPatch, "/v1/me/preferences/scope", `null`, http.StatusBadRequest},
		{"invalid json", http.MethodPatch, "/v1/me/preferences/scope", `{"a":`, http.StatusBadRequest},
		{"empty body", http.MethodPatch, "/v1/me/preferences/scope", ``, http.StatusBadRequest},
		{"too large", http.MethodPatch, "/v1/me/preferences/scope", `{"b":"` + strings.Repeat("x", domain.MaxPreferenceValueBytes) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		rr := e.pref(prefReq{method: tc.method, path: tc.path, token: "reader-tok", body: tc.body})
		if rr.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", tc.name, rr.Code, rr.Body, tc.want)
		}
	}

	// Merging can push an existing value over the limit.
	half := strings.Repeat("x", domain.MaxPreferenceValueBytes/2)
	if rr := e.pref(prefReq{method: http.MethodPatch, path: "/v1/me/preferences/scope", token: "reader-tok", body: `{"a":"` + half + `"}`}); rr.Code != http.StatusOK {
		t.Fatalf("half = %d %s", rr.Code, rr.Body)
	}
	if rr := e.pref(prefReq{method: http.MethodPatch, path: "/v1/me/preferences/scope", token: "reader-tok", body: `{"b":"` + half + `"}`}); rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("merged over limit = %d %s", rr.Code, rr.Body)
	}

	// Namespace count limit.
	for i := 1; i < domain.MaxPreferenceNamespaces; i++ {
		path := fmt.Sprintf("/v1/me/preferences/ns-%d", i)
		if rr := e.pref(prefReq{method: http.MethodPatch, path: path, token: "reader-tok", body: `{"i":1}`}); rr.Code != http.StatusOK {
			t.Fatalf("namespace %d = %d %s", i, rr.Code, rr.Body)
		}
	}
	if rr := e.pref(prefReq{method: http.MethodPatch, path: "/v1/me/preferences/one-more", token: "reader-tok", body: `{}`}); rr.Code != http.StatusConflict {
		t.Fatalf("namespace over limit = %d %s", rr.Code, rr.Body)
	}
}

func TestREST_PreferencesOpenAPI(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/openapi.json", nil)
	req.Header.Set("Authorization", "Bearer reader-tok")
	e.srv.Handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("openapi = %d", rr.Code)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			RequestBody *struct {
				Content map[string]struct {
					Schema struct {
						Type string `json:"type"`
					} `json:"schema"`
				} `json:"content"`
			} `json:"requestBody"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	ops := doc.Paths["/v1/me/preferences/{namespace}"]
	for _, m := range []string{"get", "patch", "put", "delete"} {
		if _, ok := ops[m]; !ok {
			t.Errorf("missing %s operation", m)
		}
	}
	if ct := ops["patch"].RequestBody.Content[mergePatchContentType]; ct.Schema.Type != "object" {
		t.Errorf("patch merge-patch schema = %+v", ops["patch"].RequestBody)
	}
	if _, ok := doc.Paths["/v1/me/preferences"]["get"]; !ok {
		t.Error("missing list operation")
	}
}
