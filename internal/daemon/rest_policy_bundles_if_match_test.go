// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// doIfMatch is do with an If-Match header ("" sends none).
func (s *bundleTestServer) doIfMatch(method, path, user, ifMatch string, body any) (int, map[string]any, http.Header) {
	s.t.Helper()
	var buf *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		buf = bytes.NewReader(raw)
	} else {
		buf = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, path, buf)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	r.Header.Set("Authorization", "Bearer "+user)
	rr := httptest.NewRecorder()
	s.srv.Handler.ServeHTTP(rr, r)
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out, rr.Header()
}

func etagOf(rev int64) string { return `"` + strconv.FormatInt(rev, 10) + `"` }

// wantConflict checks a 409 that names the current revision in its headers
// and error detail.
func wantConflict(t *testing.T, what string, code int, out map[string]any, h http.Header, current int64) {
	t.Helper()
	if code != http.StatusConflict {
		t.Fatalf("%s = %d, want 409: %v", what, code, out)
	}
	if h.Get("ETag") != etagOf(current) || h.Get("X-Bundles-Revision") != strconv.FormatInt(current, 10) {
		t.Fatalf("%s: ETag %q, X-Bundles-Revision %q, want revision %d", what, h.Get("ETag"), h.Get("X-Bundles-Revision"), current)
	}
	errs, _ := out["errors"].([]any)
	if len(errs) != 1 || errs[0].(map[string]any)["value"] != float64(current) {
		t.Fatalf("%s: error details %v, want value %d", what, out["errors"], current)
	}
}

func TestPolicyBundles_ETagOnReads(t *testing.T) {
	s := newBundleTestServer(t)
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("reader", "*:*:read"))
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "mia",
		map[string]any{"id": "a1", "bundle": "reader", "principals": []string{"team:core"}})
	cur := s.currentRevision()

	for _, path := range []string{"/v1/policy/bundles", "/v1/policy/bundles/reader", "/v1/policy/assignments", "/v1/policy/assignments/a1"} {
		code, out, h := s.do(http.MethodGet, path, "rita", nil)
		if code != http.StatusOK || h.Get("ETag") != etagOf(cur) {
			t.Errorf("GET %s = %d, ETag %q, want %q: %v", path, code, h.Get("ETag"), etagOf(cur), out)
		}
	}
	list := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/assignments", "rita", nil)
	if int64(list["revision"].(float64)) != cur {
		t.Errorf("assignments revision = %v, want %d", list["revision"], cur)
	}
}

func TestPolicyBundles_IfMatch(t *testing.T) {
	s := newBundleTestServer(t)
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("reader", "*:*:read"))
	base := s.currentRevision()
	// Another admin saves in between.
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("other", "*:*:read"))
	cur := base + 1

	edited := grantsBody("reader", "*:*:read", "*:*:write")
	code, out, h := s.doIfMatch(http.MethodPut, "/v1/policy/bundles/reader", "mia", etagOf(base), edited)
	wantConflict(t, "stale update", code, out, h, cur)
	if got := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/reader", "rita", nil); len(got["grants"].([]any)) != 1 {
		t.Fatalf("stale update changed the bundle: %v", got)
	}

	for _, w := range []struct {
		what, method, path string
		body               any
	}{
		{"stale create", http.MethodPost, "/v1/policy/bundles", grantsBody("third", "*:*:read")},
		{"stale delete", http.MethodDelete, "/v1/policy/bundles/other", nil},
		{"stale assignment create", http.MethodPost, "/v1/policy/assignments",
			map[string]any{"id": "a1", "bundle": "reader", "principals": []string{"team:core"}}},
		{"stale rollback", http.MethodPost, "/v1/policy/bundles/rollback", map[string]any{"revision": base}},
	} {
		code, out, h := s.doIfMatch(w.method, w.path, "mia", etagOf(base), w.body)
		wantConflict(t, w.what, code, out, h, cur)
	}
	code, out, h = s.do(http.MethodPost, "/v1/policy/bundles/rollback", "mia", map[string]any{"revision": base, "base_revision": base})
	wantConflict(t, "stale rollback (base_revision)", code, out, h, cur)
	if loc := out["errors"].([]any)[0].(map[string]any)["location"]; loc != "body.base_revision" {
		t.Errorf("rollback conflict location = %v", loc)
	}
	if s.currentRevision() != cur {
		t.Fatalf("refused writes moved the revision")
	}

	// The current revision saves, weak and bare tags too; the response
	// carries the next ETag.
	code, out, h = s.doIfMatch(http.MethodPut, "/v1/policy/bundles/reader", "mia", etagOf(cur), edited)
	if code != http.StatusOK || h.Get("ETag") != etagOf(cur+1) {
		t.Fatalf("matching update = %d, ETag %q: %v", code, h.Get("ETag"), out)
	}
	if code, out, _ := s.doIfMatch(http.MethodPost, "/v1/policy/assignments", "mia", `W/"`+strconv.FormatInt(cur+1, 10)+`"`,
		map[string]any{"id": "a1", "bundle": "reader", "principals": []string{"team:core"}}); code != http.StatusCreated {
		t.Fatalf("weak tag = %d: %v", code, out)
	}
	if code, out, h := s.doIfMatch(http.MethodDelete, "/v1/policy/assignments/a1", "mia", strconv.FormatInt(cur+2, 10), nil); code != http.StatusNoContent || h.Get("ETag") != etagOf(cur+3) {
		t.Fatalf("bare tag delete = %d, ETag %q: %v", code, h.Get("ETag"), out)
	}

	// No If-Match (or "*") saves as before.
	if code, out, _ := s.do(http.MethodPut, "/v1/policy/bundles/reader", "mia", grantsBody("reader", "*:*:read")); code != http.StatusOK {
		t.Fatalf("update without If-Match = %d: %v", code, out)
	}
	if code, out, _ := s.doIfMatch(http.MethodPut, "/v1/policy/bundles/reader", "mia", "*", grantsBody("reader", "*:*:read")); code != http.StatusOK {
		t.Fatalf("update with If-Match * = %d: %v", code, out)
	}

	for _, bad := range []string{`"abc"`, `"0"`, `"1", "2"`} {
		if code, out, _ := s.doIfMatch(http.MethodPut, "/v1/policy/bundles/reader", "mia", bad, edited); code != http.StatusBadRequest {
			t.Errorf("If-Match %s = %d, want 400: %v", bad, code, out)
		}
	}

	// Rollback: If-Match and base_revision must agree; matching saves.
	now := s.currentRevision()
	if code, out, _ := s.doIfMatch(http.MethodPost, "/v1/policy/bundles/rollback", "mia", etagOf(now),
		map[string]any{"revision": base, "base_revision": now - 1}); code != http.StatusUnprocessableEntity {
		t.Fatalf("disagreeing rollback = %d: %v", code, out)
	}
	if code, out, h := s.doIfMatch(http.MethodPost, "/v1/policy/bundles/rollback", "mia", etagOf(now),
		map[string]any{"revision": base}); code != http.StatusOK || h.Get("ETag") != etagOf(now+1) {
		t.Fatalf("matching rollback = %d, ETag %q: %v", code, h.Get("ETag"), out)
	}
}

// TestPolicyBundles_IfMatchRace sends saves based on the same revision at
// once: exactly one is saved, the others get 409.
func TestPolicyBundles_IfMatchRace(t *testing.T) {
	s := newBundleTestServer(t)
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("reader", "*:*:read"))
	base := s.currentRevision()

	const writers = 4
	codes := make([]int, writers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			<-start
			body := grantsBody("reader", "*:*:read")
			body["description"] = "writer " + strconv.Itoa(i)
			codes[i], _, _ = s.doIfMatch(http.MethodPut, "/v1/policy/bundles/reader", "mia", etagOf(base), body)
		})
	}
	close(start)
	wg.Wait()
	saved := 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			saved++
		case http.StatusConflict:
		default:
			t.Fatalf("racing save = %d", c)
		}
	}
	if saved != 1 || s.currentRevision() != base+1 {
		t.Fatalf("codes %v, revision %d: want exactly one save at %d", codes, s.currentRevision(), base+1)
	}
}

// raceReadStore returns the object as read before running onRead, so a
// save made by onRead lands between the object read and the handler's
// other reads.
type raceReadStore struct {
	domain.Store
	onRead func()
}

func (r *raceReadStore) fire() {
	if f := r.onRead; f != nil {
		r.onRead = nil
		f()
	}
}

func (r *raceReadStore) GetPolicyBundle(ctx context.Context, name string) (*domain.PolicyBundle, error) {
	b, err := r.Store.GetPolicyBundle(ctx, name)
	r.fire()
	return b, err
}

func (r *raceReadStore) GetBundleAssignment(ctx context.Context, id string) (*domain.BundleAssignment, error) {
	a, err := r.Store.GetBundleAssignment(ctx, id)
	r.fire()
	return a, err
}

// A save landing while a single-item GET runs must not hand out old
// content under the new ETag: the If-Match write based on that GET has to
// conflict instead of silently overwriting the save.
func TestPolicyBundles_GetETagNotNewerThanContent(t *testing.T) {
	base, err := openTestStore(t)
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { base.Close() })
	rs := &raceReadStore{Store: base}
	s := newBundleTestServerWith(t, rs, nil)
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("reader", "*:*:read"))
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "mia",
		map[string]any{"id": "a1", "bundle": "reader", "principals": []string{"team:core"}})

	cases := []struct {
		get, put string
		save     func()
		body     map[string]any
	}{
		{
			get: "/v1/policy/bundles/reader", put: "/v1/policy/bundles/reader",
			save: func() {
				s.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/reader", "mia", grantsBody("reader", "*:*:read", "*:*:list"))
			},
			body: grantsBody("reader", "*:*:read", "*:*:get"),
		},
		{
			get: "/v1/policy/assignments/a1", put: "/v1/policy/assignments/a1",
			save: func() {
				s.expect(http.StatusOK, http.MethodPut, "/v1/policy/assignments/a1", "mia",
					map[string]any{"bundle": "reader", "principals": []string{"team:ops"}})
			},
			body: map[string]any{"bundle": "reader", "principals": []string{"team:dev"}},
		},
	}
	for _, c := range cases {
		rs.onRead = c.save
		code, out, h := s.do(http.MethodGet, c.get, "rita", nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d: %v", c.get, code, out)
		}
		code, out, h = s.doIfMatch(http.MethodPut, c.put, "mia", h.Get("ETag"), c.body)
		wantConflict(t, "PUT "+c.put+" based on the racing GET", code, out, h, s.currentRevision())
	}
}
