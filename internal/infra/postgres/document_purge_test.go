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

// versioned creates a team memory document with versions 1 to n, whose
// content is "v<number>".
func versioned(t *testing.T, s *Store, id, teamID string, n int) {
	t.Helper()
	ctx := context.Background()
	ann := domain.ActorNamed("ann")
	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: id, Kind: domain.DocumentKindTeamMemory, TeamID: teamID, Title: "T", Content: "v1"}, ann))
	for i := 2; i <= n; i++ {
		mustDo(t, errOf(s.UpdateTeamMemory(ctx, teamID, id, domain.DocumentUpdate{Title: "T", Content: "v" + string(rune('0'+i))}, ann)))
	}
}

func purgedNumbers(t *testing.T, s *Store, id string) []int {
	t.Helper()
	revs, err := s.ListDocumentRevisions(context.Background(), id, 0, 1000)
	mustDo(t, err)
	var out []int
	for i := len(revs) - 1; i >= 0; i-- {
		if revs[i].Purged() {
			out = append(out, revs[i].Number)
		}
	}
	return out
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestRestoreDocumentRevision(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann, bob := domain.ActorNamed("ann"), domain.ActorNamed("bob")
	versioned(t, s, "doc", "t2", 3)
	mustDo(t, errOf(s.UpdateTeamMemory(ctx, "t2", "doc", domain.DocumentUpdate{Title: "T3", Content: "v4", Load: domain.DocumentLoadReference}, ann)))

	// Restoring writes a new version and keeps the history.
	d, err := s.RestoreDocumentRevision(ctx, "doc", 2, nil, bob)
	mustDo(t, err)
	if d.Title != "T" || d.Content != "v2" || d.Load != domain.DocumentLoadAlways || d.UpdatedBy != "bob" {
		t.Errorf("restored = %+v", d)
	}
	wantHistory(t, s, "doc", "1 create ann T/v1/always", "2 update ann T/v2/always", "3 update ann T/v3/always",
		"4 update ann T3/v4/reference", "5 restore bob T/v2/always")

	// A deleted document comes back under its ID, with the next number.
	mustDo(t, s.DeleteDocument(ctx, "doc", nil, ann))
	d, err = s.RestoreDocumentRevision(ctx, "doc", 4, nil, bob)
	mustDo(t, err)
	if d.ID != "doc" || d.TeamID != "t2" || d.Title != "T3" || d.Content != "v4" || d.Load != domain.DocumentLoadReference {
		t.Errorf("recreated = %+v", d)
	}
	if got, err := s.GetDocument(ctx, "doc"); err != nil || got.Content != "v4" {
		t.Errorf("get = %+v, %v", got, err)
	}
	wantHistory(t, s, "doc", "1 create ann T/v1/always", "2 update ann T/v2/always", "3 update ann T/v3/always",
		"4 update ann T3/v4/reference", "5 restore bob T/v2/always", "6 delete ann T/v2/always", "7 restore bob T3/v4/reference")

	// Unknown version and document.
	if _, err := s.RestoreDocumentRevision(ctx, "doc", 99, nil, bob); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown version: %v", err)
	}
	if _, err := s.RestoreDocumentRevision(ctx, "nope", 1, nil, bob); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown document: %v", err)
	}

	// A purged version cannot be restored.
	_, err = s.PurgeDocumentRevisions(ctx, domain.PurgeTarget{Kind: domain.PurgeDocument, ID: "doc"}, domain.PurgeRule{Revisions: []int{1}}, bob, false)
	mustDo(t, err)
	if _, err := s.RestoreDocumentRevision(ctx, "doc", 1, nil, bob); !errors.Is(err, domain.ErrRestoreConflict) {
		t.Errorf("purged: %v", err)
	}
}

func TestRestoreDocumentRevision_OwnerGone(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann := domain.ActorNamed("ann")
	for _, d := range []*domain.Document{
		{ID: "mem", Kind: domain.DocumentKindMemory, AgentID: "a1", Title: "T", Content: "x"},
		{ID: "proj", Kind: domain.DocumentKindProjectMemory, ProjectID: "p1", Title: "T", Content: "x"},
		{ID: "org", Kind: domain.DocumentKindOrgMemory, Title: "T", Content: "x"},
		{ID: "role", Kind: domain.DocumentKindRole, RoleID: "r1", Title: "T", Content: "x"},
	} {
		mustDo(t, s.CreateDocument(ctx, d, ann), s.DeleteDocument(ctx, d.ID, nil, ann))
	}
	// Owners that still exist: the documents come back.
	for _, id := range []string{"mem", "proj", "org", "role"} {
		if _, err := s.RestoreDocumentRevision(ctx, id, 1, nil, ann); err != nil {
			t.Errorf("restore %s: %v", id, err)
		}
		mustDo(t, s.DeleteDocument(ctx, id, nil, ann))
	}
	// Owners that are gone: conflict. The agent and role are deleted here;
	// the document history stays.
	mustDo(t, s.DeleteAgent(ctx, "a1", ann))
	if _, err := s.RestoreDocumentRevision(ctx, "mem", 1, nil, ann); !errors.Is(err, domain.ErrRestoreConflict) {
		t.Errorf("agent gone: %v", err)
	}
	mustDo(t, s.DeleteRole(ctx, "r1", ann))
	if _, err := s.RestoreDocumentRevision(ctx, "role", 1, nil, ann); !errors.Is(err, domain.ErrRestoreConflict) {
		t.Errorf("role gone: %v", err)
	}
	if _, err := s.GetDocument(ctx, "mem"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("document came back: %v", err)
	}
}

func TestPurgeDocumentRevisions_Rules(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	bob := domain.ActorNamed("bob")
	doc := domain.PurgeTarget{Kind: domain.PurgeDocument, ID: "doc"}
	purge := func(target domain.PurgeTarget, rule domain.PurgeRule, dry bool) domain.PurgeResult {
		t.Helper()
		res, err := s.PurgeDocumentRevisions(ctx, target, rule, bob, dry)
		mustDo(t, err)
		return res
	}
	versioned(t, s, "doc", "t2", 5)

	// keep_last: dry run changes nothing; the real run purges all but the newest 2.
	if res := purge(doc, domain.PurgeRule{KeepLast: 2}, true); res.Documents != 1 || res.Revisions != 3 {
		t.Errorf("dry run = %+v", res)
	}
	if got := purgedNumbers(t, s, "doc"); len(got) != 0 {
		t.Errorf("dry run purged %v", got)
	}
	if res := purge(doc, domain.PurgeRule{KeepLast: 2}, false); res.Documents != 1 || res.Revisions != 3 {
		t.Errorf("keep_last = %+v", res)
	}
	if got := purgedNumbers(t, s, "doc"); !equalInts(got, []int{1, 2, 3}) {
		t.Errorf("purged %v", got)
	}
	// A purge leaves the row, without title and content, and says who and when.
	r, err := s.GetDocumentRevision(ctx, "doc", 1)
	mustDo(t, err)
	if r.Title != "" || r.Content != "" || r.PurgedBy != "bob" || time.Since(*r.PurgedAt).Abs() > time.Hour ||
		r.Action != domain.RevisionCreate || r.Actor != "ann" || r.Number != 1 {
		t.Errorf("purged row = %+v", r)
	}
	// Again: nothing left to purge.
	if res := purge(doc, domain.PurgeRule{KeepLast: 2}, false); res.Revisions != 0 || res.Documents != 0 {
		t.Errorf("second purge = %+v", res)
	}
	// keep_last 1 keeps the current version.
	if res := purge(doc, domain.PurgeRule{KeepLast: 1}, false); res.Revisions != 1 {
		t.Errorf("keep 1 = %+v", res)
	}
	cur, err := s.GetDocumentRevision(ctx, "doc", 5)
	mustDo(t, err)
	if cur.Purged() || cur.Content != "v5" {
		t.Errorf("current version = %+v", cur)
	}

	// before: even a date in the future keeps the current version.
	versioned(t, s, "doc2", "t2", 3)
	future := time.Now().Add(time.Hour)
	if res := purge(domain.PurgeTarget{Kind: domain.PurgeDocument, ID: "doc2"}, domain.PurgeRule{Before: &future}, false); res.Revisions != 2 {
		t.Errorf("before future = %+v", res)
	}
	versioned(t, s, "doc3", "t2", 3)
	past := time.Now().Add(-time.Hour)
	if res := purge(domain.PurgeTarget{Kind: domain.PurgeDocument, ID: "doc3"}, domain.PurgeRule{Before: &past}, false); res.Revisions != 0 {
		t.Errorf("before past = %+v", res)
	}

	// revisions: chosen numbers; the current version is refused, unknown not found.
	versioned(t, s, "doc4", "t2", 4)
	d4 := domain.PurgeTarget{Kind: domain.PurgeDocument, ID: "doc4"}
	if _, err := s.PurgeDocumentRevisions(ctx, d4, domain.PurgeRule{Revisions: []int{2, 4}}, bob, false); !errors.Is(err, domain.ErrInvalidPurge) {
		t.Errorf("current: %v", err)
	}
	if got := purgedNumbers(t, s, "doc4"); len(got) != 0 {
		t.Errorf("refused purge changed %v", got)
	}
	if _, err := s.PurgeDocumentRevisions(ctx, d4, domain.PurgeRule{Revisions: []int{9}}, bob, false); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	if res := purge(d4, domain.PurgeRule{Revisions: []int{2, 3}}, false); res.Revisions != 2 {
		t.Errorf("revisions = %+v", res)
	}
	if res := purge(d4, domain.PurgeRule{Revisions: []int{2, 3}}, false); res.Revisions != 0 {
		t.Errorf("revisions again = %+v", res)
	}
	if got := purgedNumbers(t, s, "doc4"); !equalInts(got, []int{2, 3}) {
		t.Errorf("purged %v", got)
	}

	// Rule and target validation.
	for name, rule := range map[string]domain.PurgeRule{
		"none":     {},
		"two":      {KeepLast: 1, Revisions: []int{1}},
		"negative": {KeepLast: -1},
		"zero no":  {Revisions: []int{0}},
	} {
		if _, err := s.PurgeDocumentRevisions(ctx, d4, rule, bob, false); !errors.Is(err, domain.ErrInvalidPurge) {
			t.Errorf("%s: %v", name, err)
		}
	}
	teamTarget := domain.PurgeTarget{Kind: domain.PurgeTeam, ID: "t2"}
	if _, err := s.PurgeDocumentRevisions(ctx, teamTarget, domain.PurgeRule{Revisions: []int{1}}, bob, false); !errors.Is(err, domain.ErrInvalidPurge) {
		t.Errorf("revisions on a team: %v", err)
	}
}

func TestPurgeDocumentRevisions_Targets(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann, bob := domain.ActorNamed("ann"), domain.ActorNamed("bob")
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, ann))
		u := domain.DocumentUpdate{Title: "T", Content: "v2"}
		switch d.Kind {
		case domain.DocumentKindTeamMemory:
			mustDo(t, errOf(s.UpdateTeamMemory(ctx, d.TeamID, d.ID, u, ann)))
		case domain.DocumentKindOrgMemory, domain.DocumentKindProjectMemory:
			mustDo(t, errOf(s.UpdateSharedMemory(ctx, d.Kind, d.ID, u, ann)))
		default:
			mustDo(t, errOf(s.UpdateDocument(ctx, d.ID, u, ann)))
		}
	}
	// A deleted document is purged entirely, also its last version.
	mustDo(t, s.DeleteDocument(ctx, "proj2", nil, ann))
	one := domain.PurgeRule{KeepLast: 1}

	for _, c := range []struct {
		target    domain.PurgeTarget
		documents int
		revisions int
		purged    string
	}{
		{domain.PurgeTarget{Kind: domain.PurgeAgent, ID: "a1"}, 1, 1, "mem"},
		{domain.PurgeTarget{Kind: domain.PurgeTeam, ID: "t2"}, 1, 1, "team"},
		{domain.PurgeTarget{Kind: domain.PurgeRole, ID: "r1"}, 1, 1, "role"},
		{domain.PurgeTarget{Kind: domain.PurgeOrg}, 1, 1, "org"},
		// proj has 1 old version, proj2 (deleted) has 2 old and a delete version.
		{domain.PurgeTarget{Kind: domain.PurgeProject, ID: "p1"}, 1, 1, "proj"},
	} {
		dry, err := s.PurgeDocumentRevisions(ctx, c.target, one, bob, true)
		mustDo(t, err)
		res, err := s.PurgeDocumentRevisions(ctx, c.target, one, bob, false)
		mustDo(t, err)
		if res != dry || res.Documents != c.documents || res.Revisions != c.revisions {
			t.Errorf("%v: dry %+v, real %+v", c.target, dry, res)
		}
		if got := purgedNumbers(t, s, c.purged); !equalInts(got, []int{1}) {
			t.Errorf("%s purged %v", c.purged, got)
		}
	}
	// Other documents were not touched.
	if got := purgedNumbers(t, s, "proj2"); len(got) != 0 {
		t.Errorf("proj2 purged %v", got)
	}
	// All versions of a deleted document, the delete version too.
	res, err := s.PurgeDocumentRevisions(ctx, domain.PurgeTarget{Kind: domain.PurgeProject, ID: "p2"}, one, bob, false)
	mustDo(t, err)
	if res.Documents != 1 || res.Revisions != 2 {
		t.Errorf("deleted keep_last = %+v", res)
	}
	future := time.Now().Add(time.Hour)
	res, err = s.PurgeDocumentRevisions(ctx, domain.PurgeTarget{Kind: domain.PurgeProject, ID: "p2"}, domain.PurgeRule{Before: &future}, bob, false)
	mustDo(t, err)
	if res.Revisions != 1 || !equalInts(purgedNumbers(t, s, "proj2"), []int{1, 2, 3}) {
		t.Errorf("deleted before = %+v, purged %v", res, purgedNumbers(t, s, "proj2"))
	}
}
