// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandoffClient(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.EscapedPath() + " " + string(b) + r.Header.Get("If-Match")
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/agents/none/handoff":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = w.Write([]byte(`{"agent_id":"a1","content":"note","updated_at":"2026-12-15T05:00:00Z","note_version":"nv_1"}`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()

	check := func(want string, err error) {
		t.Helper()
		if err != nil || got != want {
			t.Errorf("request = %q, %v; want %q", got, err, want)
		}
	}
	h, err := c.PutHandoff(ctx, "", "note")
	check(`PUT /v1/agents/me/handoff {"content":"note"}`, err)
	if h.AgentID != "a1" || h.Content != "note" || h.NoteVersion != "nv_1" || h.UpdatedAt.IsZero() {
		t.Errorf("handoff = %+v", h)
	}
	_, err = c.GetHandoff(ctx, "a/b")
	check("GET /v1/agents/a%2Fb/handoff ", err)
	_, err = c.PutHandoffWithProof(ctx, "a1", "note", "hcr_1")
	check(`PUT /v1/agents/a1/handoff {"content":"note","context_ref":"hcr_1"}`, err)
	check("DELETE /v1/agents/a1/handoff ", c.DeleteHandoff(ctx, "a1"))
	check(`DELETE /v1/agents/me/handoff "nv_1"`, c.DeleteHandoffVersion(ctx, "", "nv_1"))
	if _, err := c.GetHandoff(ctx, "none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("absent err = %v, want ErrNotFound", err)
	}
}
