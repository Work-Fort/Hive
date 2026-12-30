// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
)

func TestRuntimeSettings(t *testing.T) {
	var got string
	status, answer := http.StatusOK, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.RequestURI() + " " + string(body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c, ctx := New(srv.URL, "tok"), context.Background()
	want := func(request string, err error) {
		t.Helper()
		if err != nil || got != request {
			t.Errorf("%q, %v; want %q", got, err, request)
		}
	}

	answer = `{"runtimes":[{"runtime":"a","env":{"K":"v"}}]}`
	list, err := c.ListRuntimeEnv(ctx)
	if want("GET /v1/runtime-env ", err); list.GetRuntimes()[0].GetEnv()["K"] != "v" {
		t.Errorf("list = %v", list)
	}
	answer = `{"runtime":"a/b","env":{"K":"v"}}`
	e, err := c.PutRuntimeEnv(ctx, "a/b", map[string]string{"K": "v"})
	if want(`PUT /v1/runtime-env/a%2Fb {"env":{"K":"v"}}`, err); e.GetEnv()["K"] != "v" {
		t.Errorf("put = %v", e)
	}
	answer = `{"default_keeper":"k1"}`
	k, err := c.GetKeeperSettings(ctx)
	if want("GET /v1/settings/keepers ", err); k.GetDefaultKeeper() != "k1" {
		t.Errorf("get = %v", k)
	}
	// An empty field is sent, a nil one isn't.
	k, err = c.PutKeeperSettings(ctx, &hivev1.PutKeeperSettingsRequest{DefaultLoginKeeper: new(string)})
	if want(`PUT /v1/settings/keepers {"default_login_keeper":""}`, err); k.GetDefaultKeeper() != "k1" {
		t.Errorf("put = %v", k)
	}
	status, answer = http.StatusNotFound, `{}`
	if err := c.DeleteRuntimeEnv(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete = %v", err)
	}
}
