// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_DeviceGrantsAndAuthzCheck(t *testing.T) {
	var last string
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		last = r.Method + " " + r.URL.EscapedPath()
		lastBody = nil
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		switch {
		case r.URL.Path == "/v1/authz/check":
			_, _ = w.Write([]byte(`{"allowed":false,"reason":"not_granted"}`))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(`{"owner":"sub-kim","kind":"android","serial":"R/1","grants":[{"kind":"agent","id":"dev","created_by":"kim","created_at":"2026-12-19T10:00:00Z"}]}`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()
	const path = "/v1/me/devices/android/R%2F1/grants"

	g, err := c.GetDeviceGrants(ctx, "android", "R/1")
	if err != nil || last != "GET "+path || g.Owner != "sub-kim" || len(g.Grants) != 1 || g.Grants[0].CreatedAt.IsZero() {
		t.Fatalf("get = %+v, %v (%s)", g, err, last)
	}
	if _, err := c.PutDeviceGrants(ctx, "android", "R/1", []DeviceGrant{{Kind: "team", ID: "mobile", CreatedBy: "ignored"}}); err != nil || last != "PUT "+path {
		t.Fatalf("put = %v (%s)", err, last)
	}
	grants, _ := lastBody["grants"].([]any)
	if e, _ := grants[0].(map[string]any); len(grants) != 1 || e["kind"] != "team" || e["id"] != "mobile" || e["created_by"] != nil {
		t.Errorf("put body = %v", lastBody)
	}
	if err := c.DeleteDeviceGrants(ctx, "android", "R/1"); err != nil || last != "DELETE "+path {
		t.Fatalf("delete = %v (%s)", err, last)
	}

	dec, err := c.CheckAuthz(ctx, AuthzCheckRequest{Capability: "device:use", Principal: "dev",
		Resource: &AuthzResource{Type: "device", Kind: "android", Serial: "R/1", Owner: "sub-kim"}})
	if err != nil || dec.Allowed || dec.Reason != "not_granted" || last != "POST /v1/authz/check" {
		t.Fatalf("check = %+v, %v", dec, err)
	}
	if r, _ := lastBody["resource"].(map[string]any); lastBody["principal"] != "dev" || r["owner"] != "sub-kim" || r["team"] != nil {
		t.Errorf("check body = %v", lastBody)
	}

	// Empty session grants are sent, and differ from none.
	if _, sent := lastBody["session_grants"]; sent {
		t.Errorf("check body without session grants = %v", lastBody)
	}
	for _, s := range []struct {
		grants SessionDeviceGrants
		want   string
	}{
		{SessionDeviceGrants{}, `{}`},
		{SessionDeviceGrants{AgentIDs: []string{"dev"}, TeamIDs: []string{"tm-1"}}, `{"agent_ids":["dev"],"team_ids":["tm-1"]}`},
	} {
		if _, err := c.CheckAuthz(ctx, AuthzCheckRequest{Capability: "device:use", Principal: "dev", SessionGrants: &s.grants}); err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(lastBody["session_grants"]); string(got) != s.want {
			t.Errorf("session_grants = %s, want %s", got, s.want)
		}
	}
}

func TestClient_ListMyDeviceGrants(t *testing.T) {
	answer := `{}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/me/devices/grants" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")

	got, err := c.ListMyDeviceGrants(context.Background())
	if err != nil || len(got.GetDevices()) != 0 {
		t.Fatalf("empty = %v, %v", got, err)
	}
	answer = `{"devices":[{"owner":"sub-kim","kind":"android","serial":"R1","grants":[{"kind":"agent","id":"dev","created_by":"kim","created_at":"2026-12-19T10:00:00Z"}]}]}`
	got, err = c.ListMyDeviceGrants(context.Background())
	if err != nil || len(got.GetDevices()) != 1 {
		t.Fatalf("list = %v, %v", got, err)
	}
	d := got.GetDevices()[0]
	if d.GetSerial() != "R1" || len(d.GetGrants()) != 1 || d.GetGrants()[0].GetId() != "dev" || !d.GetGrants()[0].GetCreatedAt().IsValid() {
		t.Errorf("device = %v", d)
	}
}
