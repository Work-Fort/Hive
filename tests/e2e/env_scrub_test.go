// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"os"
	"testing"
)

// TestMain_ScrubsHiveClientEnv guards against host HIVE_* client
// variables leaking into CLI subprocesses (see scrubHiveClientEnv).
func TestMain_ScrubsHiveClientEnv(t *testing.T) {
	for _, k := range hiveClientEnvVars {
		if v, ok := os.LookupEnv(k); ok {
			t.Errorf("%s still set in test process environment (len=%d); TestMain must scrub it", k, len(v))
		}
	}
}
