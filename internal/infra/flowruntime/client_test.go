// SPDX-License-Identifier: Apache-2.0
package flowruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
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
	a, err := c.Start(context.Background(), domain.RuntimeStartRequest{AgentID: "a/b"})
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tok-1" || path != "/v1/runtime/agents/a%2Fb/start" {
		t.Errorf("auth=%q path=%q", auth, path)
	}
	if a.OK() || a.HTTPStatus != 503 || a.Status != domain.RuntimeCapacityExceeded || a.RetryAfterSeconds != 9 || a.Detail != "full" {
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
	if _, err := c.Start(context.Background(), domain.RuntimeStartRequest{AgentID: "a"}); err != nil || auth != "Bearer tok-2" {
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

func TestSpecFromDrivesIsAnArray(t *testing.T) {
	if s := SpecFrom(&domain.AgentWakeSpec{}); s.Drives == nil {
		t.Error("drives = nil, want []")
	}
	w := &domain.AgentWakeSpec{Drives: []domain.WakeDrive{{ID: "ws"}, {ID: "cache", ReadOnly: true}}}
	if s := SpecFrom(w); len(s.Drives) != 2 || s.Drives[1] != (domain.WakeDrive{ID: "cache", ReadOnly: true}) {
		t.Errorf("drives = %+v", s.Drives)
	}
}

// Answers are read as workfort.flow.v1 RuntimeAgentResponse: an int32 may
// be a string, unknown fields are ignored, and a problem body gives detail.
func TestClient_ReadsWireAnswers(t *testing.T) {
	for _, c := range []struct {
		body       string
		status     string
		retryAfter int
		detail     string
	}{
		{`{"status":"capacity_exceeded","retry_after_seconds":"5","container_id":"c1","newer":{"x":1}}`, domain.RuntimeCapacityExceeded, 5, ""},
		{`{"title":"Conflict","status":409,"detail":"agent is busy"}`, "", 0, "agent is busy"},
		{`not json`, "", 0, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(c.body))
		}))
		cl, err := New(Config{URL: srv.URL, Token: "t"})
		if err != nil {
			t.Fatal(err)
		}
		a, err := cl.Start(context.Background(), domain.RuntimeStartRequest{AgentID: "a"})
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if a.Status != c.status || a.RetryAfterSeconds != c.retryAfter || a.Detail != c.detail {
			t.Errorf("%s: answer = %+v", c.body, a)
		}
	}
}

func TestSpecFromAllowRoot(t *testing.T) {
	b, err := json.Marshal(SpecFrom(&domain.AgentWakeSpec{}))
	if err != nil || strings.Contains(string(b), "allow_root") {
		t.Errorf("spec without allow_root = %s, %v", b, err)
	}
	s := SpecFrom(&domain.AgentWakeSpec{AllowRoot: true, AllowRootReason: "starts as root"})
	if !s.AllowRoot || s.AllowRootReason != "starts as root" {
		t.Errorf("spec = %+v", s)
	}
	b, err = json.Marshal(s)
	if err != nil || !strings.Contains(string(b), `"allow_root":true,"allow_root_reason":"starts as root"`) {
		t.Errorf("spec with allow_root = %s, %v", b, err)
	}
}

func TestStopWasRunning(t *testing.T) {
	yes, no := true, false
	for body, want := range map[string]*bool{
		`{"status":"stopped","was_running":true}`:  &yes,
		`{"status":"stopped","was_running":false}`: &no,
		`{"status":"stopped"}`:                     nil,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
		c, err := New(Config{URL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		a, err := c.Stop(context.Background(), domain.RuntimeStopRequest{AgentID: "a"})
		srv.Close()
		if err != nil || (a.WasRunning == nil) != (want == nil) || (want != nil && *a.WasRunning != *want) {
			t.Errorf("%s: answer = %+v, %v", body, a, err)
		}
	}
}
