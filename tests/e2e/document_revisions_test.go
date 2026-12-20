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
