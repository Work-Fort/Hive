// SPDX-License-Identifier: Apache-2.0
package flow

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func holdServer(t *testing.T, status int, body string, seen *http.Request) *HoldClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = *r.Clone(context.Background())
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := NewHoldClient(HoldConfig{URL: srv.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const heldBody = `{"active":true,"hold":{"hold_id":"hld_1","generation":3,"target":{"kind":"agent","id":"a1"},` +
	`"state":"holding","reason":"stop it","origin":"flow","future_field":1}}`

func TestActiveHold(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   domain.HoldState
	}{
		{"explicit inactive is clear", 200, `{"active":false}`, domain.HoldClear},
		{"held", 200, heldBody, domain.HoldHeld},
		{"missing active is unavailable", 200, `{}`, domain.HoldUnavailable},
		{"active without hold", 200, `{"active":true}`, domain.HoldUnavailable},
		{"another target", 200, strings.Replace(heldBody, `"id":"a1"`, `"id":"a2"`, 1), domain.HoldUnavailable},
		{"malformed", 200, `not json`, domain.HoldUnavailable},
		{"wrong type", 200, `{"active":"no"}`, domain.HoldUnavailable},
		{"404", 404, `{"active":false}`, domain.HoldUnavailable},
		{"401", 401, `{"active":false}`, domain.HoldUnavailable},
		{"403", 403, `{"active":false}`, domain.HoldUnavailable},
		{"500", 500, ``, domain.HoldUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen http.Request
			got := holdServer(t, tc.status, tc.body, &seen).ActiveHold(context.Background(), "a1")
			if got.State != tc.want {
				t.Fatalf("state = %s (%v), want %s", got.State, got.Err, tc.want)
			}
			if seen.URL.Path != "/v1/holds" || seen.URL.Query().Get("target") != "agent:a1" || seen.URL.Query().Get("active") != "true" {
				t.Errorf("request = %s %s", seen.Method, seen.URL)
			}
			if seen.Method != http.MethodGet {
				t.Errorf("method = %s", seen.Method)
			}
			switch got.State {
			case domain.HoldHeld:
				if got.HoldID() != "hld_1" || got.Hold.Generation != 3 || !strings.Contains(got.Describe(), "hld_1") {
					t.Errorf("held result = %+v, %q", got.Hold, got.Describe())
				}
			case domain.HoldUnavailable:
				if got.Err == nil || !strings.Contains(got.Describe(), "unavailable") {
					t.Errorf("unavailable without error: %q", got.Describe())
				}
			}
		})
	}
}

func TestActiveHoldTransportErrorHidesHost(t *testing.T) {
	c, err := NewHoldClient(HoldConfig{URL: "http://127.0.0.1:1", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	got := c.ActiveHold(context.Background(), "a1")
	if got.State != domain.HoldUnavailable || strings.Contains(got.Describe(), "127.0.0.1:1/") {
		t.Fatalf("got %s, %q", got.State, got.Describe())
	}
}

func TestActiveHoldTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	c, err := NewHoldClient(HoldConfig{URL: srv.URL, Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if got := c.ActiveHold(context.Background(), "a1"); got.State != domain.HoldUnavailable {
		t.Fatalf("state = %s", got.State)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("lookup took %s", time.Since(start))
	}
}

func TestActiveHoldToken(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"active":false}`))
	}))
	t.Cleanup(srv.Close)
	tok := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(tok, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := NewHoldClient(HoldConfig{URL: srv.URL, TokenFile: tok})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ActiveHold(context.Background(), "a1"); got.State != domain.HoldClear || auth != "Bearer secret" {
		t.Fatalf("state = %s, auth = %q", got.State, auth)
	}
}

func TestNewHoldClientValidates(t *testing.T) {
	for _, cfg := range []HoldConfig{
		{URL: ""}, {URL: "ftp://x"}, {URL: "https://u:p@x"}, {URL: "https://x", ClientCert: "c"},
	} {
		if _, err := NewHoldClient(cfg); err == nil {
			t.Errorf("NewHoldClient(%+v) accepted", cfg)
		}
	}
}
