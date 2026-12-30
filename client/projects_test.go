// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestProjectLeadsClient(t *testing.T) {
	var got, answer string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.EscapedPath() + " " + string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()

	answer = `{"project_id":"prj_1","lead_agent_ids":["a","b"],"revision":"3"}`
	l, err := c.GetProjectLeads(ctx, "my app")
	if err != nil || l.GetProjectId() != "prj_1" || l.GetRevision() != 3 || !slices.Equal(l.GetLeadAgentIds(), []string{"a", "b"}) {
		t.Fatalf("get = %+v, %v", l, err)
	}
	if want := "GET /v1/projects/my%20app/leads "; got != want {
		t.Errorf("request = %q, want %q", got, want)
	}

	answer = `{"project_id":"prj_1","lead_agent_ids":["b"],"revision":"4"}`
	l, err = c.SetProjectLeads(ctx, "prj_1", 3, []string{"b"})
	if err != nil || l.GetRevision() != 4 || !slices.Equal(l.GetLeadAgentIds(), []string{"b"}) {
		t.Fatalf("set = %+v, %v", l, err)
	}
	if want := `PUT /v1/projects/prj_1/leads {"lead_agent_ids":["b"],"expected_revision":"3"}`; got != want {
		t.Errorf("request = %s, want %s", got, want)
	}

	answer = `{"project_id":"prj_1","revision":"5"}`
	l, err = c.SetProjectLeads(ctx, "prj_1", 4, nil)
	if err != nil || l.GetRevision() != 5 || len(l.GetLeadAgentIds()) != 0 {
		t.Fatalf("clear = %+v, %v", l, err)
	}
	if want := `PUT /v1/projects/prj_1/leads {"expected_revision":"4","clear_all":true}`; got != want {
		t.Errorf("request = %s, want %s", got, want)
	}

	status, answer = http.StatusConflict, `{"status":409,"detail":"stale revision"}`
	var apiErr *APIError
	if _, err = c.SetProjectLeads(ctx, "prj_1", 4, []string{"a"}); !errors.Is(err, ErrConflict) || !errors.As(err, &apiErr) || apiErr.Message != "stale revision" {
		t.Errorf("stale set: err = %v, want ErrConflict", err)
	}
}
