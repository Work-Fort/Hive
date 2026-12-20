// SPDX-License-Identifier: Apache-2.0
package flowruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestClient_StartSendsTokenAndReadsAnswer(t *testing.T) {
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.EscapedPath()
		w.Header().Set("Retry-After", "9")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"capacity_exceeded","error":"full"}`))
	}))
	defer srv.Close()
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("tok-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{URL: srv.URL + "/", TokenFile: tok})
	if err != nil {
		t.Fatal(err)
	}
	a, err := c.Start(context.Background(), StartRequest{AgentID: "a/b"})
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tok-1" || path != "/v1/runtime/agents/a%2Fb/start" {
		t.Errorf("auth=%q path=%q", auth, path)
	}
	if a.OK() || a.HTTPStatus != 503 || a.Status != StatusCapacityExceeded || a.RetryAfterSeconds != 9 || a.Detail != "full" {
		t.Errorf("answer = %+v", a)
	}
}

func TestClient_StartSendsConfiguredToken(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
	}))
	defer srv.Close()
	c, err := New(Config{URL: srv.URL, Token: "tok-2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(context.Background(), StartRequest{AgentID: "a"}); err != nil || auth != "Bearer tok-2" {
		t.Errorf("auth=%q, %v", auth, err)
	}
}

func TestNew_RejectsBadConfig(t *testing.T) {
	for _, cfg := range []Config{
		{URL: ""}, {URL: "ftp://flow"}, {URL: "https://user:pw@flow"}, {URL: "https://flow", ClientCert: "c.pem"},
		{URL: "https://flow", Token: "t", TokenFile: "f"},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("New(%+v): no error", cfg)
		}
	}
}

func TestSpecFromNil(t *testing.T) {
	if SpecFrom(nil) != nil {
		t.Error("SpecFrom(nil) != nil")
	}
}
