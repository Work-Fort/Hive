// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDocumentConditions(t *testing.T) {
	var got string
	status, answer := http.StatusOK, `{"ID":"d1","Revision":4}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + r.Header.Get("If-Match") + " " + string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	c, ctx := New(srv.URL, ""), context.Background()
	check := func(err error, want string) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("sent %q, want %q; %v", got, want, err)
		}
	}
	d, err := c.UpdateDocument(ctx, "d1", "T", "x", WithBaseRevision(3))
	check(err, `PUT /v1/documents/d1  {"base_revision":3,"content":"x","title":"T"}`)
	if d.Revision != 4 {
		t.Errorf("revision = %d", d.Revision)
	}
	// Zero is a condition, not the lack of one.
	_, err = c.UpdateOrgMemory(ctx, "d1", "T", "x", WithBaseRevision(0), WithLoad(LoadAlways))
	check(err, `PUT /v1/org/memory/d1  {"base_revision":0,"content":"x","load":"always","title":"T"}`)
	_, err = c.UpdateDocument(ctx, "d1", "T", "x")
	check(err, `PUT /v1/documents/d1  {"content":"x","title":"T"}`)
	_, err = c.SetMemoryMarks(ctx, "d1", MemoryMarks{}, IfDocumentRevision(3))
	check(err, `PATCH /v1/memory/d1/marks "3" {}`)
	_, err = c.RestoreDocumentRevision(ctx, "d1", 1, IfDocumentRevision(3))
	check(err, `POST /v1/documents/d1/revisions/1/restore "3" `)
	check(c.DeleteDocument(ctx, "d1"), `DELETE /v1/documents/d1  `)
	check(c.DeleteDocument(ctx, "d1", IfDocumentRevision(3)), `DELETE /v1/documents/d1 "3" `)
	check(c.DeleteTeamMemory(ctx, "t1", "d1", IfDocumentRevision(3)), `DELETE /v1/teams/t1/memory/d1 "3" `)
	check(c.DeleteProjectMemory(ctx, "p1", "d1", IfDocumentRevision(3)), `DELETE /v1/projects/p1/memory/d1 "3" `)
	check(c.DeleteOrgMemory(ctx, "d1", IfDocumentRevision(0)), `DELETE /v1/org/memory/d1 "0" `)

	status, answer = http.StatusConflict, `{"status":409,"detail":"stale","current_revision":5,"updated_by":"ann","updated_at":"2027-01-02T03:04:05Z"}`
	err = c.DeleteDocument(ctx, "d1", IfDocumentRevision(3))
	var conflict *DocumentConflictError
	var api *APIError
	if !errors.As(err, &conflict) || conflict.CurrentRevision != 5 || conflict.UpdatedBy != "ann" ||
		!conflict.UpdatedAt.Equal(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)) ||
		!errors.Is(err, ErrConflict) || !errors.As(err, &api) || api.StatusCode != 409 || err.Error() != "hive api error 409: stale" {
		t.Errorf("conflict = %#v", err)
	}
	// Another 409, such as of a purged version, is not about the revision.
	answer = `{"status":409,"detail":"purged"}`
	if _, err = c.RestoreDocumentRevision(ctx, "d1", 1); errors.As(err, &conflict) || !errors.Is(err, ErrConflict) {
		t.Errorf("other conflict = %#v", err)
	}
}

func TestBasePromptConditions(t *testing.T) {
	var got string
	status, answer := http.StatusOK, `{"id":"b1","revision":4,"updated_by":"ann"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + r.Header.Get("If-Match") + " " + string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	c, ctx := New(srv.URL, ""), context.Background()
	base, text := 0, "x"
	p, err := c.UpdateBasePrompt(ctx, "b1", UpdateBasePromptRequest{Content: &text, BaseRevision: &base})
	if want := `PATCH /v1/base-prompts/b1  {"content":"x","base_revision":0}`; err != nil || got != want || p.Revision != 4 || p.UpdatedBy != "ann" {
		t.Errorf("sent %q, want %q; %+v, %v", got, want, p, err)
	}
	if err := c.DeleteBasePrompt(ctx, "b1"); err != nil || got != "DELETE /v1/base-prompts/b1  " {
		t.Errorf("sent %q, %v", got, err)
	}
	status, answer = http.StatusConflict, `{"status":409,"detail":"stale","current_revision":5,"updated_by":"ann","updated_at":"2027-01-02T03:04:05Z"}`
	var conflict *DocumentConflictError
	if err := c.DeleteBasePrompt(ctx, "b1", IfDocumentRevision(3)); !errors.As(err, &conflict) || conflict.CurrentRevision != 5 || got != `DELETE /v1/base-prompts/b1 "3" ` {
		t.Errorf("sent %q, %v", got, err)
	}
}
