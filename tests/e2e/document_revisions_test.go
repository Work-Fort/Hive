// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestDocumentRevisions(t *testing.T) {
	h := newHarness(t)
	c := h.Client
	team, err := c.CreateTeam(ctx(), "history-team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	agent, err := c.CreateAgent(ctx(), "history-agent", "history-agent", team.ID, "", "")
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	doc, err := c.CreateAgentMemory(ctx(), agent.ID, "Notes", "first")
	if err != nil {
		t.Fatalf("CreateAgentMemory: %v", err)
	}
	for range 2 { // the second save changes nothing
		if _, err := c.UpdateDocument(ctx(), doc.ID, "Notes 2", "second", client.WithLoad(client.LoadReference)); err != nil {
			t.Fatalf("UpdateDocument: %v", err)
		}
	}
	if err := c.DeleteDocument(ctx(), doc.ID); err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}

	want := []client.DocumentRevision{
		{Number: 3, Action: "delete", Title: "Notes 2", Content: "second", Load: "reference"},
		{Number: 2, Action: "update", Title: "Notes 2", Content: "second", Load: "reference"},
		{Number: 1, Action: "create", Title: "Notes", Content: "first", Load: "always"},
	}
	check := func() {
		t.Helper()
		var got []client.DocumentRevision
		opts := client.RevisionListOptions{Limit: 2}
		for {
			page, err := c.ListDocumentRevisions(ctx(), doc.ID, opts)
			if err != nil {
				t.Fatalf("ListDocumentRevisions: %v", err)
			}
			got = append(got, page.Revisions...)
			if page.NextBefore == 0 {
				break
			}
			opts.Before = page.NextBefore
		}
		if len(got) != len(want) {
			t.Fatalf("%d revisions, want %d: %+v", len(got), len(want), got)
		}
		for i, w := range want {
			if g := got[i]; g.Number != w.Number || g.Action != w.Action || g.Title != w.Title || g.Load != w.Load || g.Content != "" ||
				g.DocumentID != doc.ID || g.Kind != "memory" || g.OwnerID != agent.ID || g.Actor != "e2e-admin" || g.CreatedAt.IsZero() {
				t.Errorf("revision %d = %+v, want %+v", i, g, w)
			}
			if g, err := c.GetDocumentRevision(ctx(), doc.ID, w.Number); err != nil || g.Content != w.Content {
				t.Errorf("GetDocumentRevision %d = %+v, %v", w.Number, g, err)
			}
		}
	}
	check()
	// The history also outlives the document's owner.
	if err := c.DeleteAgent(ctx(), agent.ID); err != nil {
		t.Fatalf("DeleteAgent: %v", err)
	}
	check()
	if _, err := c.ListDocumentRevisions(ctx(), "doc_unknown", client.RevisionListOptions{}); !errors.Is(err, client.ErrNotFound) {
		t.Errorf("unknown document = %v", err)
	}
}

func TestDocumentRestoreAndPurge(t *testing.T) {
	h := newHarness(t)
	c := h.Client
	team, err := c.CreateTeam(ctx(), "purge-team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	agent, err := c.CreateAgent(ctx(), "purge-agent", "purge-agent", team.ID, "", "")
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	doc, err := c.CreateAgentMemory(ctx(), agent.ID, "Notes", "v1")
	if err != nil {
		t.Fatalf("CreateAgentMemory: %v", err)
	}
	for _, content := range []string{"v2", "v3", "v4"} {
		if _, err := c.UpdateDocument(ctx(), doc.ID, "Notes", content); err != nil {
			t.Fatalf("UpdateDocument: %v", err)
		}
	}

	// Restoring version 2 writes version 5 and keeps the history.
	d, err := c.RestoreDocumentRevision(ctx(), doc.ID, 2)
	if err != nil || d.Content != "v2" {
		t.Fatalf("RestoreDocumentRevision = %+v, %v", d, err)
	}
	page, err := c.ListDocumentRevisions(ctx(), doc.ID, client.RevisionListOptions{})
	if err != nil || len(page.Revisions) != 5 || page.Revisions[0].Action != "restore" || page.Revisions[0].Actor != "e2e-admin" {
		t.Fatalf("history = %+v, %v", page, err)
	}

	// A dry run counts; the real purge removes the content of versions 1 to 3.
	req := client.PurgeRevisionsRequest{Target: client.PurgeTarget{Document: doc.ID}, KeepLast: 2, Reason: "e2e", DryRun: true}
	res, err := c.PurgeDocumentRevisions(ctx(), req)
	if err != nil || res.Documents != 1 || res.Revisions != 3 || !res.DryRun {
		t.Fatalf("dry run = %+v, %v", res, err)
	}
	if r, _ := c.GetDocumentRevision(ctx(), doc.ID, 1); r == nil || r.Purged || r.Content != "v1" {
		t.Fatalf("dry run changed version 1: %+v", r)
	}
	req.DryRun = false
	if res, err = c.PurgeDocumentRevisions(ctx(), req); err != nil || res.Revisions != 3 {
		t.Fatalf("purge = %+v, %v", res, err)
	}
	r, err := c.GetDocumentRevision(ctx(), doc.ID, 1)
	if err != nil || !r.Purged || r.Title != "" || r.Content != "" || r.PurgedBy != "e2e-admin" || r.PurgedAt == nil || r.Action != "create" {
		t.Fatalf("purged version = %+v, %v", r, err)
	}
	if _, err := c.RestoreDocumentRevision(ctx(), doc.ID, 1); err == nil {
		t.Error("restored a purged version")
	}

	// The current version is refused by name; the others are free.
	bad := client.PurgeRevisionsRequest{Target: client.PurgeTarget{Document: doc.ID}, Revisions: []int{5}}
	if _, err := c.PurgeDocumentRevisions(ctx(), bad); err == nil {
		t.Error("purged the current version")
	}
	// A deleted document comes back, and everything of it can be purged.
	if err := c.DeleteDocument(ctx(), doc.ID); err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}
	if d, err = c.RestoreDocumentRevision(ctx(), doc.ID, 4); err != nil || d.ID != doc.ID || d.Content != "v4" {
		t.Fatalf("restore deleted = %+v, %v", d, err)
	}
	if err := c.DeleteDocument(ctx(), doc.ID); err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}
	all := client.PurgeRevisionsRequest{Target: client.PurgeTarget{Agent: agent.ID}, KeepLast: 1}
	if res, err = c.PurgeDocumentRevisions(ctx(), all); err != nil || res.Documents != 1 || res.Revisions != 4 {
		t.Fatalf("purge deleted = %+v, %v", res, err)
	}
}
