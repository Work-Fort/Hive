// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The CLI sends --base-revision only when given, explains a refused one, and
// shows the revision to use.
func TestMemoryUpdate_BaseRevision(t *testing.T) {
	var ifMatch []string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"ID":"d1","Title":"Guide","Content":"text","Revision":7}`))
			return
		}
		ifMatch = append(ifMatch, r.Header.Get("If-Match"))
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		if base, ok := body["base_revision"]; (ok && base != float64(7)) || (r.Header.Get("If-Match") != "" && r.Header.Get("If-Match") != `"7"`) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"status":409,"detail":"changed","current_revision":7,"updated_by":"hive-dev","updated_at":"2026-05-10T12:00:00Z"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ID":"d1","Title":"Guide","Content":"new","Revision":8}`))
	}))
	defer srv.Close()
	run := func(args ...string) (string, error) {
		return runCmd(newMemoryCmd(), srv.URL, args...)
	}
	conditional := func() bool { _, ok := body["base_revision"]; return ok || ifMatch[len(ifMatch)-1] != "" }

	if out, err := run("get", "d1"); err != nil || !strings.Contains(out, "Revision: 7") {
		t.Fatalf("get: %v\n%s", err, out)
	}
	if _, err := run("update", "d1", "--title", "Guide", "--content", "new"); err != nil || conditional() {
		t.Fatalf("update without a base: %v, body %v", err, body)
	}
	if _, err := run("update", "d1", "--title", "Guide", "--content", "new", "--base-revision", "7"); err != nil || !conditional() {
		t.Fatalf("update of the current revision: %v, body %v", err, body)
	}
	_, err := run("update", "d1", "--title", "Guide", "--content", "new", "--base-revision", "6")
	if err == nil {
		t.Fatal("update of an old revision succeeded")
	}
	for _, want := range []string{"nothing was saved", "hive-dev", "2026-05-10T12:00:00Z", "hive memory get d1", "--base-revision 7"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("conflict message lacks %q: %v", want, err)
		}
	}
	sent := len(ifMatch)
	if _, err := run("update", "d1", "--title", "Guide", "--content", "new", "--base-revision", "-1"); err == nil || len(ifMatch) != sent {
		t.Errorf("negative base: %v, %d writes", err, len(ifMatch)-sent)
	}
}
