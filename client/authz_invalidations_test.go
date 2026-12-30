// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
)

func TestClient_WatchAuthzInvalidations(t *testing.T) {
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = r.Header.Get("Authorization") + " " + r.URL.RequestURI()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": connected\n\ndata: {\"epoch\":\"e1\",\"seq\":\"8\",\n"+
			"data: \"kind\":\"AUTHZ_INVALIDATION_KIND_AGENT_ACCESS\",\"agent_id\":\"a\"}\n\n: keepalive\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(60 * time.Millisecond) // longer than the client's timeout
		_, _ = io.WriteString(w, "data: {\"epoch\":\"e1\",\"seq\":\"9\",\"kind\":99,\"later\":1}\n\ndata: {\"epoch\":\"cut")
	}))
	defer srv.Close()
	c := New(srv.URL, "tok", WithHTTPClient(&http.Client{Timeout: 30 * time.Millisecond}))
	s, err := c.WatchAuthzInvalidations(context.Background(), &hivev1.StreamAuthzInvalidationsRequest{Epoch: "e 1", AfterSeq: 7})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Bearer tok /v1/authz/invalidations/stream?after_seq=7&epoch=e+1"; last != want {
		t.Errorf("request %q, want %q", last, want)
	}
	if e, err := s.Next(); err != nil || e.GetSeq() != 8 || e.GetAgentId() != "a" || e.GetKind() != hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_AGENT_ACCESS {
		t.Fatalf("first = %v, %v", e, err)
	}
	// A kind of a newer Hive is delivered: the consumer checks everything.
	if e, err := s.Next(); err != nil || e.GetSeq() != 9 || e.GetKind() != 99 {
		t.Fatalf("second = %v, %v", e, err)
	}
	if e, err := s.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("cut event = %v, %v", e, err)
	}
	_ = s.Close()
}

func TestClient_WatchAuthzInvalidations_Lost(t *testing.T) {
	status := http.StatusForbidden
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusOK {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	var apiErr *APIError
	if _, err := c.WatchAuthzInvalidations(context.Background(), nil); !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Errorf("refused = %v", err)
	}
	status = http.StatusOK
	s, err := c.watchAuthzInvalidations(context.Background(), nil, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Next(); !errors.Is(err, ErrAuthzInvalidationsSilent) {
		t.Errorf("silent = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if s, err = c.WatchAuthzInvalidations(ctx, nil); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := s.Next(); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled = %v", err)
	}
}

func TestClient_CheckAuthz_OwnerLend(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = io.WriteString(w, `{"allowed":true,"reason":"owner_lend"}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	d, err := c.CheckAuthz(context.Background(), AuthzCheckRequest{Capability: "device:use", Principal: "a", OwnerLend: true})
	if err != nil || !d.Allowed || d.Reason != "owner_lend" || body["owner_lend"] != true {
		t.Errorf("%+v, %v, sent %v", d, err, body)
	}
	if _, err := c.CheckAuthz(context.Background(), AuthzCheckRequest{Capability: "device:use"}); err != nil || body["owner_lend"] != nil {
		t.Errorf("%v, sent %v", err, body)
	}
}
