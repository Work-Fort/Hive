// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/metrics"
)

const (
	// routeUnmatched labels requests that match no route.
	routeUnmatched = "unmatched"
	// labelOther replaces unknown HTTP methods, and the capability of refusals
	// that are not about one (for example not being an account's keeper).
	labelOther = "other"
)

// NewMetricsServer creates the server of the metrics listener. It serves only
// GET /metrics and has no authentication.
func NewMetricsServer(addr string, m *metrics.Metrics) *http.Server {
	return &http.Server{
		Addr:         addr,
		Handler:      m.Handler(),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
}

// instrument records the requests that next serves. It wraps the auth
// middleware, so that rejected requests count too; mux gives the route.
func instrument(m *metrics.Metrics, mux *http.ServeMux, next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		route := routeLabel(mux, r)
		ctx, denial := withDenialRecorder(r.Context())
		sw := &statusWriter{ResponseWriter: w}
		finished := false
		defer func() {
			code := sw.code
			if code == 0 {
				code = http.StatusOK
				if !finished { // the handler panicked
					code = http.StatusInternalServerError
				}
			}
			m.HTTPRequest(route, methodLabel(r.Method), code, time.Since(start))
			if code == http.StatusForbidden {
				m.AuthzDenied(denial.label())
			}
		}()
		next.ServeHTTP(sw, r.WithContext(ctx))
		finished = true
	})
}

// routeLabel returns the template of the route that serves r, such as
// /v1/agents/{id}.
func routeLabel(mux *http.ServeMux, r *http.Request) string {
	_, pattern := mux.Handler(r)
	if pattern == "" {
		return routeUnmatched
	}
	if _, path, ok := strings.Cut(pattern, " "); ok {
		return path
	}
	return pattern
}

func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return method
	}
	return labelOther
}

// statusWriter remembers the status code of a response.
type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.code == 0 && (code >= 200 || code == http.StatusSwitchingProtocols) {
		w.code = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Flush keeps MCP event streams working: mcp-go asserts http.Flusher.
func (w *statusWriter) Flush() {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap supports http.ResponseController.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// denialRecorder remembers which capability a request lacked. A failed check
// alone is no denial: many handlers then try another rule. So it only counts
// once the request or tool call is refused.
type denialRecorder struct {
	mu sync.Mutex
	// denied is the first failed check, which is the one handlers report
	// when their other rules fail too.
	denied string
	// probed is the first capability that HasCapability found missing.
	probed string
}

type denialRecorderKey struct{}

func withDenialRecorder(ctx context.Context) (context.Context, *denialRecorder) {
	d := &denialRecorder{}
	return context.WithValue(ctx, denialRecorderKey{}, d), d
}

// recordDenial notes capability if err is a denial and ctx has a recorder.
func recordDenial(ctx context.Context, err error, capability string) {
	if !errors.Is(err, domain.ErrPermissionDenied) {
		return
	}
	if d, _ := ctx.Value(denialRecorderKey{}).(*denialRecorder); d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.denied == "" {
			d.denied = capability
		}
	}
}

// recordProbe notes a capability that HasCapability found missing.
func recordProbe(ctx context.Context, capability string) {
	if d, _ := ctx.Value(denialRecorderKey{}).(*denialRecorder); d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.probed == "" {
			d.probed = capability
		}
	}
}

func (d *denialRecorder) label() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case d.denied != "":
		return d.denied
	case d.probed != "":
		return d.probed
	}
	return labelOther
}

func (d *denialRecorder) hasDenial() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.denied != ""
}

// countToolDenials counts MCP tool calls that fail for a missing capability.
// Their HTTP status is 200.
func countToolDenials(m *metrics.Metrics) server.ToolHandlerMiddleware {
	return func(next server.ToolHandlerFunc) server.ToolHandlerFunc {
		return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			ctx, denial := withDenialRecorder(ctx)
			res, err := next(ctx, req)
			if denial.hasDenial() && (err != nil || res != nil && res.IsError) {
				m.AuthzDenied(denial.label())
			}
			return res, err
		}
	}
}
