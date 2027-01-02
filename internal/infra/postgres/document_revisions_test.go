// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

// history renders the revisions of a document, oldest first, as
// "number action actor title/content/load".
func history(t *testing.T, s *Store, id string) []string {
	t.Helper()
	ctx := context.Background()
	revs, err := s.ListDocumentRevisions(ctx, id, 0, 10000)
	mustDo(t, err)
	var out []string
	for _, r := range slices.Backward(revs) {
		if r.Content != "" {
			t.Errorf("list returned content: %+v", r)
		}
		full, err := s.GetDocumentRevision(ctx, id, r.Number)
		mustDo(t, err)
		if time.Since(full.CreatedAt).Abs() > time.Hour {
			t.Errorf("revision time = %v", full.CreatedAt)
		}
		out = append(out, fmt.Sprintf("%d %s %s %s/%s/%s", full.Number, full.Action, full.Actor, full.Title, full.Content, full.Load))
	}
	return out
}

func wantHistory(t *testing.T, s *Store, id string, want ...string) {
	t.Helper()
	if got := history(t, s, id); !slices.Equal(got, want) {
		t.Errorf("history of %s:\n got %s\nwant %s", id, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

func seedRevisionOwners(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "t1", Name: "one"}), s.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "two"}),
		s.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
		s.CreateProject(ctx, &domain.Project{ID: "p1", Name: "hive", TeamID: "t2"}),
		s.CreateProject(ctx, &domain.Project{ID: "p2", Name: "flow", TeamID: "t2"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a1", Name: "a1", TeamID: "t1"}))
}

func revisionDocs() []*domain.Document {
	return []*domain.Document{
		{ID: "role", Kind: domain.DocumentKindRole, RoleID: "r1", Title: "T", Content: "v1"},
		{ID: "mem", Kind: domain.DocumentKindMemory, AgentID: "a1", Title: "T", Content: "v1"},
		{ID: "team", Kind: domain.DocumentKindTeamMemory, TeamID: "t2", Title: "T", Content: "v1"},
		{ID: "proj", Kind: domain.DocumentKindProjectMemory, ProjectID: "p1", Title: "T", Content: "v1"},
		{ID: "proj2", Kind: domain.DocumentKindProjectMemory, ProjectID: "p2", Title: "T", Content: "v1"},
		{ID: "org", Kind: domain.DocumentKindOrgMemory, Title: "T", Content: "v1"},
	}
}

func TestDocumentRevisions_WritePaths(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann, bob := domain.ActorNamed("ann"), domain.ActorNamed("bob")
	update := func(d *domain.Document, u domain.DocumentUpdate, actor domain.Actor) error {
		switch d.Kind {
		case domain.DocumentKindTeamMemory:
			return errOf(s.UpdateTeamMemory(ctx, d.TeamID, d.ID, u, actor))
		case domain.DocumentKindOrgMemory, domain.DocumentKindProjectMemory:
			return errOf(s.UpdateSharedMemory(ctx, d.Kind, d.ID, u, actor))
		}
		return errOf(s.UpdateDocument(ctx, d.ID, u, actor))
	}
	for _, d := range revisionDocs() {
		v2 := domain.DocumentUpdate{Title: "T", Content: "v2"}
		mustDo(t, s.CreateDocument(ctx, d, ann), update(d, v2, bob),
			update(d, v2, ann), // unchanged
			update(d, domain.DocumentUpdate{Title: "T", Content: "v2", Load: domain.DocumentLoadAlways}, ann), // unchanged
			update(d, domain.DocumentUpdate{Title: "T2", Content: "v2"}, domain.ImportActor))
		want := []string{"1 create ann T/v1/always", "2 update bob T/v2/always", "3 import import T2/v2/always"}
		load := "always"
		if d.Kind.IsMemory() {
			mustDo(t, update(d, domain.DocumentUpdate{Title: "T2", Content: "v2", Load: domain.DocumentLoadReference}, ann))
			load = "reference"
			want = append(want, "4 update ann T2/v2/reference")
		}
		mustDo(t, s.DeleteDocument(ctx, d.ID, nil, bob))
		wantHistory(t, s, d.ID, append(want, fmt.Sprintf("%d delete bob T2/v2/%s", len(want)+1, load))...)

		r, err := s.GetDocumentRevision(ctx, d.ID, 1)
		mustDo(t, err)
		if got := r.Document(); got.Kind != d.Kind || got.RoleID != d.RoleID || got.AgentID != d.AgentID || got.TeamID != d.TeamID || got.ProjectID != d.ProjectID {
			t.Errorf("%s revision belongs to %+v", d.ID, got)
		}
	}

	imported := &domain.Document{ID: "imp", Kind: domain.DocumentKindOrgMemory, Title: "T", CreatedAt: time.Unix(0, 0), UpdatedAt: time.Unix(0, 0)}
	mustDo(t, s.CreateDocument(ctx, imported, domain.ImportActor),
		errOf(s.UpdateSharedMemory(ctx, domain.DocumentKindOrgMemory, "imp", domain.DocumentUpdate{Title: "U", UpdatedBy: "zoe"}, domain.ImportActor)),
		errOf(s.UpdateDocument(ctx, "imp", domain.DocumentUpdate{Title: "V"}, domain.ActorNamed(""))))
	wantHistory(t, s, "imp", "1 import import T//always", "2 import import U//always", "3 update unknown V//always")

	// A document created again under its ID continues the numbering.
	mustDo(t, s.DeleteDocument(ctx, "imp", nil, bob), s.CreateDocument(ctx, imported, ann))
	if h := history(t, s, "imp"); len(h) != 5 || h[4] != "5 create ann T//always" {
		t.Errorf("recreated = %v", h)
	}
}

func TestDocumentRevisions_FailedWrites(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann := domain.ActorNamed("ann")
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, ann))
	}
	mustDo(t, s.CreateTask(ctx, &domain.Task{ID: "k1", TeamID: "t2", AgentID: "a1", Title: "x", Status: "pending"}),
		s.CreateRole(ctx, &domain.Role{ID: "r2", Name: "child", ParentID: "r1"}),
		s.CreateAgent(ctx, &domain.Agent{ID: "a2", Name: "a2", TeamID: "t1", Project: "hive"}))
	u := domain.DocumentUpdate{Title: "x", Content: "x"}
	for name, err := range map[string]error{
		"duplicate create":   s.CreateDocument(ctx, &domain.Document{ID: "org", Kind: domain.DocumentKindOrgMemory, Title: "x"}, ann),
		"unknown owner":      s.CreateDocument(ctx, &domain.Document{ID: "new", Kind: domain.DocumentKindMemory, AgentID: "nope", Title: "x"}, ann),
		"unknown document":   errOf(s.UpdateDocument(ctx, "new", u, ann)),
		"delete unknown":     s.DeleteDocument(ctx, "new", nil, ann),
		"other team":         errOf(s.UpdateTeamMemory(ctx, "t1", "team", u, ann)),
		"other kind":         errOf(s.UpdateSharedMemory(ctx, domain.DocumentKindOrgMemory, "proj", u, ann)),
		"bad load":           errOf(s.UpdateDocument(ctx, "mem", domain.DocumentUpdate{Title: "x", Load: "never"}, ann)),
		"role as reference":  errOf(s.UpdateDocument(ctx, "role", domain.DocumentUpdate{Title: "x", Load: domain.DocumentLoadReference}, ann)),
		"agent with tasks":   s.DeleteAgent(ctx, "a1", ann),
		"role with children": s.DeleteRole(ctx, "r1", ann),
		"team with tasks":    s.DeleteTeam(ctx, "t2", ann),
		"project with agent": s.DeleteProject(ctx, "p1", ann),
		"unknown agent":      s.DeleteAgent(ctx, "nope", ann),
	} {
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	for _, d := range revisionDocs() {
		wantHistory(t, s, d.ID, "1 create ann T/v1/always")
	}
	wantHistory(t, s, "new")

	// A change whose revision cannot be recorded does not happen.
	_, err := s.db.Exec("ALTER TABLE document_revisions RENAME TO gone")
	mustDo(t, err)
	mustDo(t, s.DeleteTask(ctx, "k1"))
	for name, err := range map[string]error{
		"update":       errOf(s.UpdateDocument(ctx, "mem", u, ann)),
		"delete":       s.DeleteDocument(ctx, "mem", nil, ann),
		"delete agent": s.DeleteAgent(ctx, "a1", ann),
		"create":       s.CreateDocument(ctx, &domain.Document{ID: "new", Kind: domain.DocumentKindOrgMemory, Title: "x"}, ann),
	} {
		if err == nil {
			t.Errorf("%s without its revision accepted", name)
		}
	}
	// Reads give the revision too, so they need the table back.
	_, err = s.db.Exec("ALTER TABLE gone RENAME TO document_revisions")
	mustDo(t, err)
	if d, err := s.GetDocument(ctx, "mem"); err != nil || d.Content != "v1" || d.Revision != 1 {
		t.Errorf("document after failed writes = %+v, %v", d, err)
	}
	if _, err := s.GetDocument(ctx, "new"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("document of failed create = %v", err)
	}
}

func TestDocumentRevisions_OwnerDeletion(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann, bob := domain.ActorNamed("ann"), domain.ActorNamed("bob")
	for _, d := range revisionDocs() {
		mustDo(t, s.CreateDocument(ctx, d, ann))
	}
	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: "mem2", Kind: domain.DocumentKindMemory, AgentID: "a1", Title: "T", Content: "v1"}, ann))
	// p2 goes by itself, p1 with its team.
	mustDo(t, s.DeleteAgent(ctx, "a1", bob), s.DeleteRole(ctx, "r1", bob), s.DeleteProject(ctx, "p2", bob), s.DeleteTeam(ctx, "t2", bob))
	for _, id := range []string{"role", "mem", "mem2", "team", "proj", "proj2"} {
		if _, err := s.GetDocument(ctx, id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s after owner deletion = %v", id, err)
		}
		wantHistory(t, s, id, "1 create ann T/v1/always", "2 delete bob T/v1/always")
	}
	wantHistory(t, s, "org", "1 create ann T/v1/always")
}

func TestDocumentRevisions_Paging(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: "org", Kind: domain.DocumentKindOrgMemory, Title: "1"}, domain.ActorNamed("ann")))
	for i := 2; i <= 12; i++ {
		mustDo(t, errOf(s.UpdateDocument(ctx, "org", domain.DocumentUpdate{Title: fmt.Sprint(i)}, domain.ActorNamed("ann"))))
	}
	for _, tc := range []struct {
		before, limit int
		want          []int
	}{{0, 3, []int{12, 11, 10}}, {10, 3, []int{9, 8, 7}}, {3, 5, []int{2, 1}}, {1, 5, nil}, {100, 1, []int{12}}} {
		revs, err := s.ListDocumentRevisions(ctx, "org", tc.before, tc.limit)
		mustDo(t, err)
		var got []int
		for _, r := range revs {
			got = append(got, r.Number)
			if r.Title != fmt.Sprint(r.Number) {
				t.Errorf("revision %d has title %s", r.Number, r.Title)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("before %d limit %d = %v, want %v", tc.before, tc.limit, got, tc.want)
		}
	}
	if _, err := s.GetDocumentRevision(ctx, "org", 13); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown revision = %v", err)
	}
}

func TestDocumentRevisions_Concurrent(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: "mem", Kind: domain.DocumentKindMemory, AgentID: "a1", Title: "T"}, domain.ActorNamed("ann")))

	const writers, edits = 8, 10
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for e := range edits {
				text := fmt.Sprintf("%d-%d", w, e)
				if err := errOf(s.UpdateDocument(ctx, "mem", domain.DocumentUpdate{Title: "T", Content: text}, domain.ActorNamed(text))); err != nil {
					t.Errorf("update: %v", err)
				}
			}
		})
	}
	wg.Wait()
	h := history(t, s, "mem")
	if len(h) != writers*edits+1 {
		t.Fatalf("%d revisions, want %d", len(h), writers*edits+1)
	}
	seen := map[string]bool{}
	for i, line := range h[1:] {
		var n int
		var action, actor, text string
		if _, err := fmt.Sscanf(line, "%d %s %s %s", &n, &action, &actor, &text); err != nil || n != i+2 || text != "T/"+actor+"/always" || seen[actor] {
			t.Errorf("revision %d = %q, %v", i+2, line, err)
		}
		seen[actor] = true
	}

	// Documents added and changed while their owner is deleted end with a
	// delete revision, or were never created.
	for w := range writers {
		wg.Go(func() {
			for e := range edits {
				id := fmt.Sprintf("new-%d-%d", w, e)
				_ = s.CreateDocument(ctx, &domain.Document{ID: id, Kind: domain.DocumentKindMemory, AgentID: "a1", Title: "T"}, domain.ActorNamed("ann"))
				_ = errOf(s.UpdateDocument(ctx, "mem", domain.DocumentUpdate{Title: id}, domain.ActorNamed("ann")))
			}
		})
	}
	wg.Go(func() {
		if err := s.DeleteAgent(ctx, "a1", domain.ActorNamed("bob")); err != nil {
			t.Errorf("delete agent: %v", err)
		}
	})
	wg.Wait()
	ids := []string{"mem"}
	for w := range writers {
		for e := range edits {
			ids = append(ids, fmt.Sprintf("new-%d-%d", w, e))
		}
	}
	for _, id := range ids {
		revs, err := s.ListDocumentRevisions(ctx, id, 0, 1)
		mustDo(t, err)
		if len(revs) > 0 && (revs[0].Action != domain.RevisionDelete || revs[0].Actor != "bob") {
			t.Errorf("%s ends with %+v", id, revs[0])
		}
	}
}

func TestDocumentRevisionsMigration(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	seedRevisionOwners(t, s)
	for _, d := range revisionDocs() {
		if d.Kind.IsSharedMemory() {
			d.AuthorID = "al"
		}
		if d.ID == "team" {
			d.UpdatedBy, d.Load = "bo", domain.DocumentLoadReference
		}
		d.UpdatedAt = time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
		mustDo(t, s.CreateDocument(ctx, d, domain.ActorNamed("ann")))
	}
	goose.SetBaseFS(embedMigrations)
	mustDo(t, goose.SetDialect(gooseDialect), goose.DownTo(s.pool, "migrations", 37))
	const many = 20000
	_, err := s.db.Exec(fmt.Sprintf(`
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d)
		INSERT INTO documents (id, kind, title, content) SELECT 'bulk-' || i, 'org_memory', 'T', 'some content' FROM n`, many))
	mustDo(t, err)
	mustDo(t, goose.Up(s.pool, "migrations"))

	var n int
	mustDo(t, s.db.QueryRow("SELECT COUNT(*) FROM document_revisions WHERE number = 1 AND action = 'baseline'").Scan(&n))
	if n != many+6 {
		t.Errorf("%d baselines, want %d", n, many+6)
	}
	for id, actor := range map[string]string{"role": "unknown", "mem": "unknown", "team": "bo", "proj": "al", "org": "al"} {
		d, err := s.GetDocument(ctx, id)
		mustDo(t, err)
		r, err := s.GetDocumentRevision(ctx, id, 1)
		mustDo(t, err)
		owner := d.RoleID + d.AgentID + d.TeamID + d.ProjectID
		if r.Action != domain.RevisionBaseline || r.Actor != actor || r.Title != d.Title || r.Content != "v1" || r.Load != d.Load ||
			r.Kind != d.Kind || r.OwnerID != owner || !r.CreatedAt.Equal(d.UpdatedAt) {
			t.Errorf("baseline of %s = %+v, document %+v", id, r, d)
		}
	}
	mustDo(t, errOf(s.UpdateDocument(ctx, "mem", domain.DocumentUpdate{Title: "T", Content: "v2"}, domain.ActorNamed("bob"))))
	if revs, err := s.ListDocumentRevisions(ctx, "mem", 0, 10); err != nil || len(revs) != 2 || revs[0].Number != 2 || revs[0].Actor != "bob" {
		t.Errorf("after migration = %+v, %v", revs, err)
	}
}
