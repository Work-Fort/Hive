// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReportAppliedProfile(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + string(b)
		_, _ = w.Write([]byte(`{"agent_id":"a1","applied_profile_revision":7,"applied_runtime":"adjutant-native",` +
			`"applied_at":"2026-12-18T14:40:00Z","profile_revision":7,"in_sync":true}`))
	}))
	defer srv.Close()
	a, err := New(srv.URL, "tok").ReportAppliedProfile(context.Background(),
		AppliedProfileReport{AppliedProfileRevision: 7, Runtime: "adjutant-native", Model: "m"})
	want := `PUT /v1/agents/me/applied-profile {"applied_profile_revision":7,"runtime":"adjutant-native","model":"m"}`
	if err != nil || got != want {
		t.Fatalf("request = %q, %v; want %q", got, err, want)
	}
	if a.AgentID != "a1" || a.AppliedProfileRevision != 7 || !a.InSync || a.AppliedAt.IsZero() || a.AppliedRuntime != "adjutant-native" {
		t.Errorf("applied = %+v", a)
	}
}
