// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

// With PostgreSQL the daemon needs no writable directory.
func TestStatelessDaemonWritesNoFiles(t *testing.T) {
	if !usingPostgres() {
		t.Skip("needs PostgreSQL (HIVE_DB)")
	}
	issuer, stop, sign := startOIDCStubFor("", "hive")
	defer stop()
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(root, 0o555); err != nil {
		t.Fatal(err)
	}
	dsn := freshDB(t)
	var env []string
	for _, name := range []string{"HOME", "TMPDIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		env = append(env, name+"="+root)
	}
	d := startLocalDaemonEnv(t, root, dsn, env,
		"--oidc-issuer", issuer, "--oidc-audiences", "hive", "--bootstrap-admin", "admin")
	d.waitHealthy()
	if _, err := client.New(d.url, sign("sub-admin", "admin", "", nil)).ListTeams(ctx()); err != nil {
		t.Errorf("list teams: %v", err)
	}
	d.stop()

	if entries, err := os.ReadDir(root); err != nil || len(entries) > 0 {
		t.Errorf("files of the daemon: %v, %v", entries, err)
	}
	out := d.out.String()
	if !strings.Contains(out, `"level":"info"`) {
		t.Errorf("no log on stderr:\n%s", out)
	}
	if strings.Contains(out, "disk cache") {
		t.Errorf("the daemon used a disk cache:\n%s", out)
	}
}
