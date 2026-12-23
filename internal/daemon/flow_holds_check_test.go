// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/infra/flow"
)

func fakeFlowHolds(t *testing.T, status int, body string) (*flow.HoldClient, *http.Request) {
	t.Helper()
	seen := new(http.Request)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = *r.Clone(context.Background())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c, err := flow.NewHoldClient(flow.HoldConfig{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c, seen
}

func TestFlowHoldsCheck(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   CheckSeverity
		msg    string
	}{
		{"200 clear", 200, `{"active":false}`, SeverityOK, "can read holds"},
		{"200 held", 200, `{"active":true,"hold":{"hold_id":"hld_1","target":{"kind":"agent","id":"` + FlowHoldsProbeAgent + `"}}}`, SeverityOK, "can read holds"},
		{"403", 403, `{}`, SeverityError, "agent_control:read"},
		{"401", 401, `{}`, SeverityError, "HTTP 401"},
		{"404", 404, `{}`, SeverityError, "HTTP 404"},
		{"500", 500, ``, SeverityWarning, "HTTP 500"},
		{"503", 503, ``, SeverityWarning, "HTTP 503"},
		{"200 malformed", 200, `not json`, SeverityWarning, "malformed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, seen := fakeFlowHolds(t, tc.status, tc.body)
			got := FlowHoldsCheck(c)(context.Background())
			if got.Severity != tc.want || !strings.Contains(got.Message, tc.msg) {
				t.Fatalf("got %s %q, want %s containing %q", got.Severity, got.Message, tc.want, tc.msg)
			}
			if seen.Method != http.MethodGet || seen.URL.Path != "/v1/holds" ||
				seen.URL.Query().Get("active") != "true" || seen.URL.Query().Get("target") != "agent:"+FlowHoldsProbeAgent {
				t.Fatalf("request = %s %s", seen.Method, seen.URL)
			}
		})
	}
}

func TestFlowHoldsCheckUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, err := flow.NewHoldClient(flow.HoldConfig{URL: url})
	if err != nil {
		t.Fatal(err)
	}
	got := FlowHoldsCheck(c)(context.Background())
	if got.Severity != SeverityWarning || !strings.Contains(got.Message, "unavailable") {
		t.Fatalf("got %s %q, want a warning", got.Severity, got.Message)
	}
	if strings.Contains(got.Message, strings.TrimPrefix(url, "http://")) {
		t.Fatalf("message names Flow's host: %q", got.Message)
	}
}

func TestFlowHoldsCheckInHealthReport(t *testing.T) {
	c, _ := fakeFlowHolds(t, 403, `{}`)
	h := NewHealthService()
	h.RegisterPeriodicCheck(FlowHoldsCheckName, FlowHoldsCheck(c))
	rep := h.Report()
	if rep.Status != string(StatusUnhealthy) || len(rep.Checks) != 1 || rep.Checks[0].Name != FlowHoldsCheckName {
		t.Fatalf("report = %+v", rep)
	}
}
