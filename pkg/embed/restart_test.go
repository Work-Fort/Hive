// SPDX-License-Identifier: Apache-2.0
package embed_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/pkg/embed"
)

// A host may start Hive again on the same file right after Close, while
// requests were canceled midway and 'hive admin' uses the database.
func TestEmbedRapidRestartSQLite(t *testing.T) {
	cfg := testConfig(t, migratedDSN(t), "admin")
	cfg.PolicyPollInterval, cfg.SweeperInterval = time.Millisecond, time.Millisecond
	key := issueKey(t, cfg.DatabaseDSN, "admin")
	for i := range 10 {
		m, err := embed.Start(t.Context(), cfg)
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				for ctx.Err() == nil {
					r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/teams", nil)
					r.Header.Set("Authorization", "Bearer "+key)
					m.Handler().ServeHTTP(httptest.NewRecorder(), r)
				}
			})
		}
		issueKey(t, cfg.DatabaseDSN, fmt.Sprintf("cli-%d", i))
		cancel()
		closeModule(t, m)
		wg.Wait()
	}
	wantNoGoroutines(t)
}
