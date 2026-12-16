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

func TestToolSetClient(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.EscapedPath() + " " + string(b)
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusConflict)
		case r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"image":{"image":"i:1"},"queued":[{"agent_id":"a","replacement_id":"r"}],"skipped":[{"agent_id":"b","reason":"off"}]}`))
		case r.URL.Path == "/v1/tool-sets":
			_, _ = w.Write([]byte(`[{"name":"media"}]`))
		default:
			_, _ = w.Write([]byte(`{"name":"media","packages":[{"name":"git"}],"revision":2,"images":[{"image":"i:1","node_id":"n"}]}`))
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
	list, err := c.ListToolSets(ctx)
	check("GET /v1/tool-sets ", err)
	if len(list) != 1 || list[0].Name != "media" {
		t.Errorf("list = %+v", list)
	}
	ts, err := c.GetToolSet(ctx, "a/b")
	check("GET /v1/tool-sets/a%2Fb ", err)
	if ts.Revision != 2 || ts.Packages[0].Name != "git" || ts.Images[0].NodeID != "n" {
		t.Errorf("set = %+v", ts)
	}
	_, err = c.PutToolSet(ctx, "media", ToolSetInput{Packages: []ToolPackage{{Name: "git"}}})
	check(`PUT /v1/tool-sets/media {"packages":[{"name":"git"}]}`, err)
	out, err := c.ReportToolSetImage(ctx, "media", ToolSetImageReport{Runtime: "acp", NodeID: "n", Image: "i:1", SetRevision: 2})
	check(`POST /v1/tool-sets/media/images {"runtime":"acp","node_id":"n","image":"i:1","set_revision":2}`, err)
	if out.Queued[0].ReplacementID != "r" || out.Skipped[0].Reason != "off" {
		t.Errorf("rollout = %+v", out)
	}
	if err := c.DeleteToolSet(ctx, "media"); !errors.Is(err, ErrConflict) {
		t.Errorf("delete err = %v", err)
	}
}
