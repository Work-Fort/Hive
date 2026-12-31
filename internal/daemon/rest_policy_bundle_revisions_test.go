// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/policy"
)

func (s *bundleTestServer) servedVersion() string {
	s.t.Helper()
	out := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/shared/bundles", "rita", nil)
	v, _ := out["version"].(string)
	if v == "" {
		s.t.Fatalf("shared bundles without version: %v", out)
	}
	return v
}

func (s *bundleTestServer) currentRevision() int64 {
	s.t.Helper()
	out := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", "rita", nil)
	return int64(out["revision"].(float64))
}

func revisionsOf(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	raw, ok := out["revisions"].([]any)
	if !ok {
		t.Fatalf("no revisions: %v", out)
	}
	list := make([]map[string]any, len(raw))
	for i, r := range raw {
		list[i] = r.(map[string]any)
	}
	return list
}

func revNum(r map[string]any) int64 { return int64(r["revision"].(float64)) }

func TestBundleRevisions_ListedAndPaged(t *testing.T) {
	s := newBundleTestServer(t)
	start := s.currentRevision()
	for i := range 5 {
		s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("b"+strconv.Itoa(i), "*:*:read"))
	}

	all := revisionsOf(t, s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/revisions", "rita", nil))
	if len(all) != 6 {
		t.Fatalf("revisions = %d, want baseline + 5: %v", len(all), all)
	}
	for i, r := range all {
		if want := start + 5 - int64(i); revNum(r) != want {
			t.Errorf("revisions[%d] = %d, want %d (newest first)", i, revNum(r), want)
		}
		if sha, _ := r["sha256"].(string); len(sha) != 64 {
			t.Errorf("revision %d sha256 = %q", revNum(r), sha)
		}
		if r["created_at"] == nil {
			t.Errorf("revision %d without created_at", revNum(r))
		}
	}
	if all[0]["created_by"] != "mia" {
		t.Errorf("newest created_by = %v, want mia", all[0]["created_by"])
	}
	if base := all[5]; revNum(base) != start || base["note"] != "baseline" || base["created_by"] != nil {
		t.Errorf("baseline = %v", base)
	}
	if all[0]["sha256"] == all[1]["sha256"] {
		t.Error("different snapshots share a sha256")
	}

	// Page through with limit=2.
	var paged []int64
	path := "/v1/policy/bundles/revisions?limit=2"
	for range 10 {
		out := s.expect(http.StatusOK, http.MethodGet, path, "rita", nil)
		page := revisionsOf(t, out)
		if len(page) > 2 {
			t.Fatalf("page of %d", len(page))
		}
		for _, r := range page {
			paged = append(paged, revNum(r))
		}
		next, ok := out["next_before"].(float64)
		if !ok {
			break
		}
		path = "/v1/policy/bundles/revisions?limit=2&before=" + strconv.FormatInt(int64(next), 10)
	}
	if len(paged) != 6 || paged[0] != start+5 || paged[5] != start {
		t.Errorf("paged = %v", paged)
	}

	// One revision with its content.
	out := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/revisions/"+strconv.FormatInt(start+2, 10), "rita", nil)
	if bundles := out["bundles"].([]any); len(bundles) != 2 {
		t.Errorf("revision %d bundles = %v", start+2, bundles)
	}
	if rev := out["revision"].(map[string]any); revNum(rev) != start+2 || rev["sha256"] != all[3]["sha256"] {
		t.Errorf("revision = %v", rev)
	}
	s.expect(http.StatusNotFound, http.MethodGet, "/v1/policy/bundles/revisions/9999", "rita", nil)
	s.expect(http.StatusForbidden, http.MethodGet, "/v1/policy/bundles/revisions", "nora", nil)

	// "revisions" and "rollback" can't be bundle names.
	s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("revisions", "*:*:read"))
	s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("rollback", "*:*:read"))
}

func TestBundleRevisions_RollbackRestoresContent(t *testing.T) {
	s := newBundleTestServer(t)
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("reader", "*:*:read"))
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "mia", map[string]any{
		"id": "core-read", "bundle": "reader", "principals": []string{"team:core"}, "scope": map[string]string{"repo": "hive"},
	})
	target := s.currentRevision()
	targetVersion := s.servedVersion()
	targetSnap := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/revisions/"+strconv.FormatInt(target, 10), "rita", nil)

	s.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/reader", "mia", grantsBody("reader", "*:*:read", "flow:item:write"))
	s.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/assignments/core-read", "mia", nil)
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("writer", "*:*:write"))
	before := s.currentRevision()
	if s.servedVersion() == targetVersion {
		t.Fatal("served version did not change with the edits")
	}

	s.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/bundles/rollback", "rita", map[string]any{"revision": target})
	s.expect(http.StatusNotFound, http.MethodPost, "/v1/policy/bundles/rollback", "alice", map[string]any{"revision": 9999})
	s.expect(http.StatusConflict, http.MethodPost, "/v1/policy/bundles/rollback", "alice", map[string]any{"revision": target, "base_revision": before - 1})

	code, out, h := s.do(http.MethodPost, "/v1/policy/bundles/rollback", "alice", map[string]any{
		"revision": target, "base_revision": before, "note": "undo the writer",
	})
	if code != http.StatusOK {
		t.Fatalf("rollback = %d: %v", code, out)
	}
	rev := out["revision"].(map[string]any)
	if out["saved"] != true || revNum(rev) != before+1 || rev["rolled_back_from"].(float64) != float64(target) ||
		rev["note"] != "undo the writer" || rev["created_by"] != "alice" {
		t.Errorf("rollback = %v", out)
	}
	if h.Get("X-Bundles-Revision") != strconv.FormatInt(before+1, 10) {
		t.Errorf("X-Bundles-Revision = %q", h.Get("X-Bundles-Revision"))
	}
	if rev["sha256"] != targetSnap["revision"].(map[string]any)["sha256"] {
		t.Errorf("sha256 %v differs from the restored revision's %v", rev["sha256"], targetSnap["revision"])
	}
	if got := s.currentRevision(); got != before+1 {
		t.Errorf("revision = %d, want %d", got, before+1)
	}

	bundles := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", "rita", nil)["bundles"].([]any)
	if len(bundles) != 1 {
		t.Fatalf("bundles = %v", bundles)
	}
	reader := bundles[0].(map[string]any)
	if grants := reader["grants"].([]any); reader["name"] != "reader" || len(grants) != 1 ||
		grants[0].(map[string]any)["permission"] != "*:*:read" {
		t.Errorf("reader = %v", reader)
	}
	assignments := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/assignments", "rita", nil)["assignments"].([]any)
	if len(assignments) != 1 || assignments[0].(map[string]any)["id"] != "core-read" {
		t.Errorf("assignments = %v", assignments)
	}
	if v := s.servedVersion(); v != targetVersion {
		t.Errorf("served version = %s, want the restored revision's %s", v, targetVersion)
	}

	newest := revisionsOf(t, s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/revisions?limit=1", "rita", nil))
	if len(newest) != 1 || revNum(newest[0]) != before+1 {
		t.Errorf("newest = %v", newest)
	}
}

func TestBundleRevisions_RollbackRevalidates(t *testing.T) {
	store, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	// Under these rules no other service's permission must be unscoped, so a
	// scoped combine:policy:read grant is accepted.
	lax, err := policy.NewBundleRules([]string{})
	if err != nil {
		t.Fatal(err)
	}
	old := newBundleTestServerWith(t, store, lax)
	old.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", map[string]any{
		"name": "policy-read", "grants": []map[string]any{{"permission": "combine:policy:read", "scope": map[string]string{"repo": "hive"}}},
	})
	target := old.currentRevision()
	old.expect(http.StatusNoContent, http.MethodDelete, "/v1/policy/bundles/policy-read", "mia", nil)

	// Today's rules make combine:policy:read unscoped only, so the old
	// revision's scoped grant no longer validates.
	s := newBundleTestServerWith(t, store, nil)
	before := s.currentRevision()
	out := s.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/policy/bundles/rollback", "alice", map[string]any{"revision": target})
	if detail, _ := out["detail"].(string); !strings.Contains(detail, "invalid_snapshot") || !strings.Contains(detail, "policy-read") {
		t.Errorf("detail = %v", out["detail"])
	}
	if got := s.currentRevision(); got != before {
		t.Errorf("revision = %d after a refused rollback, want %d", got, before)
	}
	if bundles := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", "rita", nil)["bundles"].([]any); len(bundles) != 0 {
		t.Errorf("bundles = %v", bundles)
	}
}

func TestBundleRevisions_RollbackByPolicyManage(t *testing.T) {
	s := newBundleTestServer(t)
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "alice", grantsBody("padmin", "hive:policy:admin"))
	revs := revisionsOf(t, s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/revisions", "rita", nil))
	baseline := revNum(revs[len(revs)-1])

	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/bundles", "mia", grantsBody("reader", "*:*:read"))
	ordinary := s.currentRevision()
	s.expect(http.StatusOK, http.MethodPut, "/v1/policy/bundles/reader", "mia", grantsBody("reader", "*:*:read", "*:*:write"))

	// policy:manage may roll back changes to ordinary bundles.
	s.expect(http.StatusOK, http.MethodPost, "/v1/policy/bundles/rollback", "mia", map[string]any{"revision": ordinary})
	got := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles/reader", "mia", nil)
	if grants := got["grants"].([]any); len(grants) != 1 {
		t.Errorf("reader after the rollback = %v", got)
	}

	// Rolling back to before the privileged bundle existed removes it.
	before := s.currentRevision()
	out := s.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/bundles/rollback", "mia", map[string]any{"revision": baseline})
	if detail, _ := out["detail"].(string); !strings.Contains(detail, "policy:admin") {
		t.Errorf("detail = %v", out["detail"])
	}
	if got := s.currentRevision(); got != before {
		t.Errorf("revision = %d after a refused rollback, want %d", got, before)
	}

	// Assigning the privileged bundle and rolling that back needs policy:admin too.
	s.expect(http.StatusCreated, http.MethodPost, "/v1/policy/assignments", "alice", map[string]any{
		"id": "core-admin", "bundle": "padmin", "principals": []string{"team:core"},
	})
	s.expect(http.StatusForbidden, http.MethodPost, "/v1/policy/bundles/rollback", "mia", map[string]any{"revision": before})

	s.expect(http.StatusOK, http.MethodPost, "/v1/policy/bundles/rollback", "alice", map[string]any{"revision": baseline})
	if bundles := s.expect(http.StatusOK, http.MethodGet, "/v1/policy/bundles", "rita", nil)["bundles"].([]any); len(bundles) != 0 {
		t.Errorf("bundles after rollback to baseline = %v", bundles)
	}
}
