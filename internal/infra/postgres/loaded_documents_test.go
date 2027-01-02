// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestLoadedDocuments(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	versioned(t, s, "doc-a", "t2", 2)
	versioned(t, s, "doc-b", "t2", 1)
	t0 := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)

	if _, err := s.GetLoadedDocuments(ctx, "ag", t0); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("empty: err = %v", err)
	}
	// Nothing to record, or nothing versioned.
	if ok, err := s.RecordLoadedDocuments(ctx, "ag", nil, t0); ok || err != nil {
		t.Fatalf("empty set = %v, %v", ok, err)
	}
	if ok, err := s.RecordLoadedDocuments(ctx, "ag", []string{"synthetic:x"}, t0); ok || err != nil {
		t.Fatalf("unversioned = %v, %v", ok, err)
	}

	rec := func(at time.Time, ids ...string) bool {
		t.Helper()
		ok, err := s.RecordLoadedDocuments(ctx, "ag", ids, at)
		mustDo(t, err)
		return ok
	}
	if !rec(t0, "doc-b", "doc-a") {
		t.Fatal("first set not recorded")
	}
	// Same set, in any order and with duplicates: nothing new.
	if rec(t0.Add(time.Minute), "doc-a", "doc-b", "doc-a") {
		t.Fatal("same set recorded again")
	}
	// A new version of a document is a different set.
	mustDo(t, errOf(s.UpdateTeamMemory(ctx, "t2", "doc-a", domain.DocumentUpdate{Title: "T", Content: "v3"}, domain.ActorNamed("ann"))))
	if !rec(t0.Add(2*time.Minute), "doc-a", "doc-b") {
		t.Fatal("changed set not recorded")
	}
	// Going back to an earlier set is recorded too, as the latest one differs.
	if !rec(t0.Add(3*time.Minute), "doc-b") {
		t.Fatal("smaller set not recorded")
	}

	nums := func(at time.Time) map[string]int {
		t.Helper()
		set, err := s.GetLoadedDocuments(ctx, "ag", at)
		mustDo(t, err)
		m := map[string]int{}
		for _, d := range set.Documents {
			m[d.DocumentID] = d.Number
			if d.Title != "T" || d.Purged || d.Gone || d.Kind != domain.DocumentKindTeamMemory || d.OwnerID != "t2" {
				t.Errorf("document = %+v", d)
			}
		}
		return m
	}
	if _, err := s.GetLoadedDocuments(ctx, "ag", t0.Add(-time.Second)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("before the first set: err = %v", err)
	}
	if m := nums(t0.Add(30 * time.Second)); len(m) != 2 || m["doc-a"] != 2 || m["doc-b"] != 1 {
		t.Errorf("first set = %v", m)
	}
	if m := nums(t0.Add(150 * time.Second)); len(m) != 2 || m["doc-a"] != 3 {
		t.Errorf("second set = %v", m)
	}
	if m := nums(t0.Add(time.Hour)); len(m) != 1 || m["doc-b"] != 1 {
		t.Errorf("last set = %v", m)
	}
	if _, err := s.GetLoadedDocuments(ctx, "other", t0.Add(time.Hour)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other agent: err = %v", err)
	}

	// Once nothing is served any more, that is the answer, not the last set.
	if !rec(t0.Add(4*time.Minute)) || rec(t0.Add(5*time.Minute)) {
		t.Error("the empty set was not recorded exactly once")
	}
	if m := nums(t0.Add(time.Hour)); len(m) != 0 {
		t.Errorf("after the last document went = %v", m)
	}

	// A purge keeps the records, but the title goes.
	before := time.Now().UTC().Add(time.Hour)
	_, err := s.PurgeDocumentRevisions(ctx, domain.PurgeTarget{Kind: domain.PurgeDocument, ID: "doc-a"}, domain.PurgeRule{Before: &before}, domain.ActorNamed("ann"), false)
	mustDo(t, err)
	set, err := s.GetLoadedDocuments(ctx, "ag", t0.Add(30*time.Second))
	mustDo(t, err)
	if len(set.Documents) != 2 {
		t.Fatalf("after purge: %+v", set.Documents)
	}
	for _, d := range set.Documents {
		if d.DocumentID == "doc-a" && (!d.Purged || d.Title != "" || d.Number != 2) {
			t.Errorf("purged version = %+v", d)
		}
	}

	// The records survive the deletion of the document.
	mustDo(t, s.DeleteDocument(ctx, "doc-b", nil, domain.ActorNamed("ann")))
	set, err = s.GetLoadedDocuments(ctx, "ag", t0.Add(210*time.Second))
	mustDo(t, err)
	if len(set.Documents) != 1 || set.Documents[0].DocumentID != "doc-b" || set.Documents[0].Title != "T" {
		t.Errorf("after delete: %+v", set.Documents)
	}
}
