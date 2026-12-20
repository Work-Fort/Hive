// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/metrics"
)

// downStore is a store whose database does not answer.
type downStore struct{ domain.Store }

func (downStore) Ping(context.Context) error { return errors.New("down") }

func scrape(t *testing.T, m *metrics.Metrics) string {
	t.Helper()
	srv := httptest.NewServer(NewMetricsServer("", m).Handler)
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("scrape = %d, %v\n%s", resp.StatusCode, err, body)
	}
	return string(body)
}

// wantLines checks for whole sample lines, or for name prefixes ending in a space.
func wantLines(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if strings.HasSuffix(w, " ") && strings.Contains("\n"+out, "\n"+w) {
			continue
		}
		if !strings.Contains("\n"+out, "\n"+w+"\n") {
			t.Errorf("missing %q", w)
		}
	}
	if t.Failed() {
		t.Logf("scrape:\n%s", out)
	}
}

func metricsEnv(t *testing.T) (*dbPolicyEnv, *metrics.Metrics, *HealthService) {
	t.Helper()
	e := newDBPolicyEnv(t, []string{"root-admin"})
	health := NewHealthService()
	m := metrics.New(metrics.Config{Version: "v1.2.3", Source: e.store, HealthStatus: health.StatusCode})
	prov := NewProvisioningService(e.store, health, 10)
	prov.SetMetrics(m)
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: health, Store: e.store, Provisioning: prov, Metrics: m,
	})
	return e, m, health
}

func TestMetrics_Scrape(t *testing.T) {
	e, m, health := metricsEnv(t)
	ctx := context.Background()

	lease := func(id string, d time.Duration) {
		t.Helper()
		if err := e.store.UpdateAgent(ctx, &domain.Agent{
			ID: id, Name: id, TeamID: e.teamA.ID, AssignedRole: "r", CurrentProject: "p",
			CurrentWorkflowID: "wf", LeaseExpiresAt: time.Now().UTC().Add(d),
		}); err != nil {
			t.Fatal(err)
		}
	}
	lease(e.agentA.ID, time.Hour)
	lease(e.opsName, -time.Hour)
	if n, err := e.store.CountActiveLeases(ctx, time.Now()); err != nil || n != 1 {
		t.Errorf("active leases before the sweep = %d, %v", n, err)
	}
	sw := NewSweeperService(e.store)
	sw.SetMetrics(m)
	if _, err := sw.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateAgentReplacement(ctx, &domain.AgentReplacement{
		ID: "rp_1", AgentID: e.agentA.ID, NexusVMID: "vm1", Source: domain.ReplacementSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	m.ReplacementFailed()

	e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/provisioning", "root-tok", nil)
	e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.opsName, "root-tok", nil)
	e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/agents/"+e.agentA.ID, "", nil)
	e.expect(http.StatusNotFound, http.MethodGet, "/no/such/path", "root-tok", nil)
	e.do("BREW", "/no/such/path", "root-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/teams", "agent-tok", nil)
	health.AddWarning("deep role chain")

	out := scrape(t, m)
	wantLines(t, out,
		`hive_build_info{version="v1.2.3"} 1`,
		"hive_up 1",
		"hive_database_up 1",
		"hive_database_ping_duration_seconds ",
		"hive_health_status 1",
		`hive_http_requests_total{code="200",method="GET",route="/v1/agents/{id}"} 1`,
		`hive_http_requests_total{code="401",method="GET",route="/v1/agents/{id}"} 1`,
		`hive_http_requests_total{code="403",method="GET",route="/v1/teams"} 1`,
		`hive_http_requests_total{code="404",method="GET",route="unmatched"} 1`,
		`hive_http_request_duration_seconds_count{route="/v1/agents/{id}"} 2`,
		`hive_provisioning_requests_total{result="ok"} 1`,
		`hive_provisioning_requests_total{result="error"} 0`,
		"hive_agent_leases_active 1",
		`hive_lease_sweeper_runs_total{result="ok"} 1`,
		`hive_lease_sweeper_runs_total{result="error"} 0`,
		"hive_agent_leases_expired_total 1",
		"hive_replacement_queue_depth 1",
		"hive_replacement_failures_total 1",
		`hive_authz_denials_total{capability="team:read"} 1`,
	)
	if !strings.Contains(out, `method="other",route="unmatched"`) {
		t.Error("unknown method is not labelled other")
	}
	if strings.Contains(out, e.agentA.ID) || strings.Contains(out, "BREW") {
		t.Error("request data became a label")
	}

	// The API listener does not serve metrics.
	e.expect(http.StatusNotFound, http.MethodGet, "/metrics", "root-tok", nil)
}

func TestMetrics_DatabaseDown(t *testing.T) {
	health := NewHealthService()
	health.AddError("database unreachable")
	m := metrics.New(metrics.Config{Source: downStore{}, HealthStatus: health.StatusCode})
	out := scrape(t, m)
	wantLines(t, out, "hive_database_up 0", "hive_health_status 2", "hive_up 1")
	if strings.Contains(out, "hive_agent_leases_active") || strings.Contains(out, "hive_replacement_queue_depth") {
		t.Error("counts are reported without a database")
	}
}

func TestMetrics_ToolDenials(t *testing.T) {
	e, m, _ := metricsEnv(t)
	ctx := contextWithAgentID(context.Background(), e.agentA.ID)
	deps := MCPDeps{Store: e.store, Authz: e.authz, Metrics: m}

	// Filtering the tool list denies nothing.
	e.mcpTools("agent-tok")
	res, err := countToolDenials(m)(makeGetProvisioning(deps))(ctx, mcp.CallToolRequest{})
	if err != nil || !res.IsError {
		t.Fatalf("get_provisioning = %+v, %v", res, err)
	}
	// Denied on the way, but answered in the end.
	_, err = countToolDenials(m)(func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if deps.Authz.CheckPermission(ctx, e.agentA.ID, "task:read", "") == nil {
			t.Error("task:read is granted")
		}
		return mcp.NewToolResultText("ok"), nil
	})(ctx, mcp.CallToolRequest{})
	if err != nil {
		t.Fatal(err)
	}

	out := scrape(t, m)
	wantLines(t, out, `hive_authz_denials_total{capability="role:read"} 1`)
	if strings.Count(out, "\nhive_authz_denials_total{") != 1 {
		t.Errorf("unexpected denials:\n%s", out)
	}
}

func TestInstrument_DenialLabel(t *testing.T) {
	e, m, _ := metricsEnv(t)
	mux := http.NewServeMux()
	handle := func(path string, code int, f func(ctx context.Context)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			f(r.Context())
			w.WriteHeader(code)
		})
	}
	denied := domain.ErrPermissionDenied
	handle("/fallback", 403, func(ctx context.Context) {
		recordDenial(ctx, denied, "first")
		recordDenial(ctx, denied, "second")
	})
	handle("/allowed", 200, func(ctx context.Context) { recordDenial(ctx, denied, "allowed-in-the-end") })
	handle("/probe", 403, func(ctx context.Context) { e.authz.HasCapability(ctx, "policy:admin") })
	handle("/no-capability", 403, func(context.Context) {})
	mux.HandleFunc("/panic", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	mux.HandleFunc("/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush()
	})

	h := instrument(m, mux, mux)
	for _, p := range []string{"/fallback", "/allowed", "/probe", "/no-capability", "/panic", "/stream"} {
		rr := httptest.NewRecorder()
		func() {
			defer func() {
				if v := recover(); (v != nil) != (p == "/panic") {
					t.Errorf("%s: recovered %v", p, v)
				}
			}()
			h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, p, nil))
		}()
		if p == "/stream" && !rr.Flushed {
			t.Error("flush did not reach the connection")
		}
	}
	out := scrape(t, m)
	wantLines(t, out,
		`hive_authz_denials_total{capability="first"} 1`,
		`hive_authz_denials_total{capability="policy:admin"} 1`,
		`hive_authz_denials_total{capability="other"} 1`,
		`hive_http_requests_total{code="500",method="GET",route="/panic"} 1`,
	)
	if strings.Count(out, "\nhive_authz_denials_total{") != 3 {
		t.Errorf("unexpected denials:\n%s", out)
	}
}
