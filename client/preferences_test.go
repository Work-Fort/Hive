// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_Preferences(t *testing.T) {
	type seen struct{ method, path, ct, ifMatch, ifNoneMatch, body string }
	var last seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last = seen{r.Method, r.URL.EscapedPath(), r.Header.Get("Content-Type"), r.Header.Get("If-Match"), r.Header.Get("If-None-Match"), string(b)}
		switch {
		case r.URL.Path == "/v1/me/preferences" && r.Header.Get("If-None-Match") == `"abc123"`:
			w.WriteHeader(http.StatusNotModified)
		case r.URL.Path == "/v1/me/preferences":
			w.Header().Set("ETag", `"abc123"`)
			_, _ = io.WriteString(w, `{"preferences":{"scope":{"namespace":"scope","value":{"theme":"dark"},"revision":3,"updated_at":"2026-12-19T10:00:00Z"}}}`)
		case r.Header.Get("If-None-Match") == `"3"`:
			w.WriteHeader(http.StatusNotModified)
		case r.Header.Get("If-Match") == `"1"`:
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = io.WriteString(w, `{"status":412,"detail":"precondition failed: revision is 3"}`)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"namespace":"scope","value":{},"revision":0,"updated_at":null}`)
		default:
			w.Header().Set("ETag", `"4"`)
			_, _ = io.WriteString(w, `{"namespace":"scope","value":{"theme":"light"},"revision":4,"updated_at":"2026-12-19T10:01:00Z"}`)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()

	all, err := c.ListPreferences(ctx, "")
	if err != nil || all.Preferences["scope"].Revision != 3 || all.Preferences["scope"].Namespace != "scope" ||
		string(all.Preferences["scope"].Value["theme"]) != `"dark"` || all.ETag != "abc123" || last.ifNoneMatch != "" {
		t.Fatalf("list = %+v, %v", all, err)
	}
	if got, err := c.ListPreferences(ctx, all.ETag); !errors.Is(err, ErrNotModified) || got != nil || last.ifNoneMatch != `"abc123"` {
		t.Fatalf("conditional list = %+v, %v (%+v)", got, err, last)
	}

	p, err := c.GetPreference(ctx, "scope", -1)
	if err != nil || p.Revision != 0 || p.UpdatedAt != nil || last.ifNoneMatch != "" {
		t.Fatalf("get = %+v, %v (%+v)", p, err, last)
	}
	if _, err := c.GetPreference(ctx, "scope", 3); !errors.Is(err, ErrNotModified) {
		t.Fatalf("conditional get err = %v", err)
	}

	p, err = c.PatchPreference(ctx, "scope", json.RawMessage(`{"theme":"light","old":null}`), PreferenceWriteOptions{})
	if err != nil || p.Revision != 4 || p.UpdatedAt == nil {
		t.Fatalf("patch = %+v, %v", p, err)
	}
	if last.method != http.MethodPatch || last.path != "/v1/me/preferences/scope" || last.ct != "application/merge-patch+json" ||
		last.body != `{"theme":"light","old":null}` || last.ifMatch != "" {
		t.Fatalf("patch request = %+v", last)
	}

	stale := int64(1)
	if _, err := c.PatchPreference(ctx, "scope", json.RawMessage(`{}`), PreferenceWriteOptions{IfMatch: &stale}); !errors.Is(err, ErrPreconditionFailed) {
		t.Fatalf("stale patch err = %v", err)
	}

	rev := int64(4)
	if _, err := c.PutPreference(ctx, "scope", json.RawMessage(`{"a":1}`), PreferenceWriteOptions{IfMatch: &rev}); err != nil {
		t.Fatal(err)
	}
	if last.method != http.MethodPut || last.ct != "application/json" || last.ifMatch != `"4"` {
		t.Fatalf("put request = %+v", last)
	}

	if err := c.ResetPreference(ctx, "scope", PreferenceWriteOptions{}); err != nil || last.method != http.MethodDelete {
		t.Fatalf("reset = %v (%+v)", err, last)
	}
}
