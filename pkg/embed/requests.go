// SPDX-License-Identifier: Apache-2.0
package embed

import (
	"context"
	"net/http"
	"sync"
)

// requests counts the requests in progress, so that Close can wait for them
// before it closes the database.
type requests struct {
	mu      sync.Mutex
	active  int
	closing bool
	drained chan struct{} // closed when closing and none is active

	// streamCtx ends when closing starts, and abortCtx when Close gives up
	// waiting.
	streamCtx, abortCtx context.Context
	endStreams, abort   context.CancelFunc
}

func newRequests() *requests {
	r := &requests{drained: make(chan struct{})}
	r.streamCtx, r.endStreams = context.WithCancel(context.Background())
	r.abortCtx, r.abort = context.WithCancel(context.Background())
	return r
}

func (r *requests) begin() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing {
		return false
	}
	r.active++
	return true
}

func (r *requests) end() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active--; r.closing && r.active == 0 {
		close(r.drained)
	}
}

// close refuses new requests and waits for those in progress. When ctx ends
// first it cancels them and returns the error of ctx.
func (r *requests) close(ctx context.Context) error {
	defer r.abort()
	r.mu.Lock()
	r.closing = true
	if r.active == 0 {
		close(r.drained)
	}
	r.mu.Unlock()
	r.endStreams()
	select {
	case <-r.drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// track wraps next. It returns nil for nil.
func (r *requests) track(next http.Handler) http.Handler {
	if next == nil {
		return nil
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !r.begin() {
			http.Error(w, "Hive is shutting down", http.StatusServiceUnavailable)
			return
		}
		defer r.end()
		until := r.abortCtx
		if req.Method == http.MethodGet && req.URL.Path == "/mcp" {
			// The listening stream of MCP ends only with its request.
			until = r.streamCtx
		}
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		defer context.AfterFunc(until, cancel)()
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}
