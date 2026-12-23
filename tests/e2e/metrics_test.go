// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestMetricsListener sets the listener's address by flag and by environment.
func TestMetricsListener(t *testing.T) {
	for _, via := range []string{"flag", "env"} {
		t.Run(via, func(t *testing.T) {
			// Pick the API and metrics ports together so they differ.
			ports, err := freePorts(2)
			if err != nil {
				t.Fatal(err)
			}
			addr := fmt.Sprintf("127.0.0.1:%d", ports[1])
			opts := harnessOptions{Port: ports[0]}
			if via == "flag" {
				opts.ExtraArgs = []string{"--metrics-listen-addr", addr}
			} else {
				t.Setenv("HIVE_METRICS_LISTEN_ADDR", addr)
			}
			h := newHarnessWithOpts(t, opts)
			if _, err := h.Client.Health(ctx()); err != nil {
				t.Fatal(err)
			}

			// The metrics listener may start after the API listener.
			var resp *http.Response
			for range 50 {
				if resp, err = http.Get("http://" + addr + "/metrics"); err == nil {
					break
				}
				time.Sleep(pollInterval)
			}
			if err != nil {
				t.Fatalf("scrape: %v", err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("scrape = %d, %v", resp.StatusCode, err)
			}
			for _, want := range []string{
				"hive_build_info{version=", "hive_up 1\n", "hive_database_up 1\n", "hive_health_status 0\n",
				"hive_agent_leases_active 0\n", "hive_replacement_queue_depth 0\n", `route="/v1/health"`,
			} {
				if !strings.Contains(string(body), want) {
					t.Errorf("missing %q in\n%s", want, body)
				}
			}
		})
	}
}
