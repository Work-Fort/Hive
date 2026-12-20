// SPDX-License-Identifier: Apache-2.0

// Package metrics holds Hive's Prometheus metrics. Every recording method is a
// no-op on a nil *Metrics, so callers need not know whether metrics are on.
package metrics

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/charmbracelet/log"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	// scrapeTimeout bounds all database work of one scrape. It stays below
	// Prometheus' default scrape timeout (10s), so that an unresponsive
	// database still yields hive_database_up 0.
	scrapeTimeout = 5 * time.Second
	// maxScrapes bounds concurrent scrapes: the listener has no
	// authentication and each scrape queries the database.
	maxScrapes = 4

	resultOK    = "ok"
	resultError = "error"
)

// Source is the state that is read at scrape time.
type Source interface {
	Ping(ctx context.Context) error
	// CountActiveLeases counts agents whose lease has not expired at now.
	CountActiveLeases(ctx context.Context, now time.Time) (int, error)
	// CountOpenReplacements counts unfinished agent replacements.
	CountOpenReplacements(ctx context.Context) (int, error)
}

// Config configures New.
type Config struct {
	Version string
	Source  Source
	// HealthStatus returns 0 (ok), 1 (degraded) or 2 (down).
	HealthStatus func() int
}

// Metrics records events and serves them together with the scraped state.
type Metrics struct {
	registry *prometheus.Registry

	httpRequests        *prometheus.CounterVec
	httpDuration        *prometheus.HistogramVec
	provisioning        *prometheus.CounterVec
	sweeperRuns         *prometheus.CounterVec
	expiredLeases       prometheus.Counter
	replacementFailures prometheus.Counter
	authzDenials        *prometheus.CounterVec
}

// New creates the metrics in a registry of their own.
func New(cfg Config) *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "hive_http_requests_total",
			Help: "HTTP requests by route template, method and status code.",
		}, []string{"route", "method", "code"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "hive_http_request_duration_seconds",
			Help:    "HTTP request duration by route template.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route"}),
		provisioning: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "hive_provisioning_requests_total",
			Help: "Agent provisioning resolutions over REST and MCP by result (ok or error).",
		}, []string{"result"}),
		sweeperRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "hive_lease_sweeper_runs_total",
			Help: "Lease sweeper runs by result (ok or error).",
		}, []string{"result"}),
		expiredLeases: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "hive_agent_leases_expired_total",
			Help: "Expired agent leases released by the sweeper.",
		}),
		replacementFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "hive_replacement_failures_total",
			Help: "Agent replacements that ended as failed.",
		}),
		authzDenials: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "hive_authz_denials_total",
			Help: "Requests and MCP tool calls refused by authorization, by missing capability.",
		}, []string{"capability"}),
	}
	// Export the fixed label values from the start, so that rates see the
	// first event.
	for _, result := range []string{resultOK, resultError} {
		m.provisioning.WithLabelValues(result)
		m.sweeperRuns.WithLabelValues(result)
	}

	buildInfo := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "hive_build_info",
		Help:        "Always 1; the version label is the running version.",
		ConstLabels: prometheus.Labels{"version": cfg.Version},
	})
	buildInfo.Set(1)
	up := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "hive_up",
		Help: "Always 1 while the daemon runs.",
	})
	up.Set(1)

	m.registry.MustRegister(
		buildInfo, up,
		m.httpRequests, m.httpDuration, m.provisioning, m.sweeperRuns,
		m.expiredLeases, m.replacementFailures, m.authzDenials,
		&stateCollector{source: cfg.Source, healthStatus: cfg.HealthStatus},
	)
	return m
}

// Handler serves GET /metrics, without authentication.
func (m *Metrics) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{MaxRequestsInFlight: maxScrapes}))
	return mux
}

// HTTPRequest records a finished request. route must be a route template and
// method a known HTTP method, or the number of series is unbounded.
func (m *Metrics) HTTPRequest(route, method string, code int, d time.Duration) {
	if m == nil {
		return
	}
	m.httpRequests.WithLabelValues(route, method, strconv.Itoa(code)).Inc()
	m.httpDuration.WithLabelValues(route).Observe(d.Seconds())
}

// Provisioning records a resolved or failed provisioning.
func (m *Metrics) Provisioning(err error) {
	if m == nil {
		return
	}
	m.provisioning.WithLabelValues(result(err)).Inc()
}

// LeaseSweep records a sweeper run that released expired leases.
func (m *Metrics) LeaseSweep(expired int, err error) {
	if m == nil {
		return
	}
	m.sweeperRuns.WithLabelValues(result(err)).Inc()
	m.expiredLeases.Add(float64(expired))
}

// ReplacementFailed records a replacement that ended as failed.
func (m *Metrics) ReplacementFailed() {
	if m == nil {
		return
	}
	m.replacementFailures.Inc()
}

// AuthzDenied records a refused request. capability must come from code, not
// from the request.
func (m *Metrics) AuthzDenied(capability string) {
	if m == nil {
		return
	}
	m.authzDenials.WithLabelValues(capability).Inc()
}

func result(err error) string {
	if err != nil {
		return resultError
	}
	return resultOK
}

var (
	databaseUpDesc = prometheus.NewDesc("hive_database_up",
		"1 if the database answered a ping during this scrape, else 0.", nil, nil)
	databasePingDesc = prometheus.NewDesc("hive_database_ping_duration_seconds",
		"Duration of this scrape's database ping, including a failed one.", nil, nil)
	healthStatusDesc = prometheus.NewDesc("hive_health_status",
		"Health service status: 0 ok, 1 degraded, 2 down.", nil, nil)
	activeLeasesDesc = prometheus.NewDesc("hive_agent_leases_active",
		"Agents with an unexpired lease.", nil, nil)
	replacementQueueDesc = prometheus.NewDesc("hive_replacement_queue_depth",
		"Unfinished agent replacements, including the one in progress.", nil, nil)
)

// stateCollector reads the current state on every scrape.
type stateCollector struct {
	source       Source
	healthStatus func() int
}

func (c *stateCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{databaseUpDesc, databasePingDesc, healthStatusDesc, activeLeasesDesc, replacementQueueDesc} {
		ch <- d
	}
}

func (c *stateCollector) Collect(ch chan<- prometheus.Metric) {
	gauge := func(d *prometheus.Desc, v float64) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v)
	}
	gauge(healthStatusDesc, float64(c.healthStatus()))

	ctx, cancel := context.WithTimeout(context.Background(), scrapeTimeout)
	defer cancel()
	start := time.Now()
	err := c.source.Ping(ctx)
	gauge(databasePingDesc, time.Since(start).Seconds())
	if err != nil {
		log.Warn("metrics: database ping failed", "err", err)
		gauge(databaseUpDesc, 0)
		return
	}
	gauge(databaseUpDesc, 1)

	// A count that fails is left out: 0 would look like an idle Hive, and an
	// error would fail the whole scrape.
	if n, err := c.source.CountActiveLeases(ctx, time.Now().UTC()); err != nil {
		log.Warn("metrics: counting active leases failed", "err", err)
	} else {
		gauge(activeLeasesDesc, float64(n))
	}
	if n, err := c.source.CountOpenReplacements(ctx); err != nil {
		log.Warn("metrics: counting replacements failed", "err", err)
	} else {
		gauge(replacementQueueDesc, float64(n))
	}
}
