// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// hiveBin is the path to the compiled hive binary, set by TestMain.
var hiveBin string

// TestMain compiles the hive binary once with -race before running any tests.
// All tests in the package share the same binary.
func TestMain(m *testing.M) {
	scrubHiveClientEnv()

	// Resolve the repository root relative to this file's location.
	// tests/e2e/ is two levels below the repo root.
	repoRoot, err := filepath.Abs("../../")
	if err != nil {
		panic("resolve repo root: " + err.Error())
	}

	// Build into a temp dir so we don't dirty the working tree.
	tmpDir, err := os.MkdirTemp("", "hive-e2e-*")
	if err != nil {
		panic("create temp dir: " + err.Error())
	}
	defer os.RemoveAll(tmpDir)

	hiveBin = filepath.Join(tmpDir, "hive")

	cmd := exec.Command("go", "build", "-race", "-o", hiveBin, ".")
	cmd.Dir = repoRoot
	cmd.Stdout = os.Stderr // build output goes to stderr so test runner shows it
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		// Print a clear message and exit — don't try to run tests against a
		// missing binary.
		os.Stderr.WriteString("FATAL: failed to build hive binary: " + err.Error() + "\n")
		os.Exit(1)
	}

	os.Exit(m.Run())
}

// hiveClientEnvVars are the client-side variables the hive CLI reads to
// pick a daemon, a TLS identity and credentials. A host that has them set
// (for example a cluster VM provisioned with Step B mTLS) would otherwise
// leak them into every spawned CLI process and make tests dial the live
// Hive instead of the per-test harness daemon. HIVE_DB is intentionally
// kept: it selects the e2e backend.
var hiveClientEnvVars = []string{
	"HIVE_CLIENT_CERT",
	"HIVE_CLIENT_KEY",
	"HIVE_CA_CERT",
	"HIVE_URL",
	"HIVE_BIND",
	"HIVE_PORT",
	"HIVE_TOKEN",
	"HIVE_TOKEN_FILE",
	"HIVE_CREDENTIALS_FILE",
	"HIVE_IDENTITY",
}

// scrubHiveClientEnv removes hiveClientEnvVars from the process
// environment so os.Environ() — inherited by every exec.Command the
// suite spawns — never carries host credentials. Tests that need one of
// these set it explicitly on cmd.Env (or via t.Setenv).
func scrubHiveClientEnv() {
	for _, k := range hiveClientEnvVars {
		_ = os.Unsetenv(k)
	}
}
