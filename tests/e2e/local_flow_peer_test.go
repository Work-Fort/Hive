// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

// TestLocalMode_FlowPeer wakes an agent with the Flow URL and key of the seed,
// also after a restart without the seed.
func TestLocalMode_FlowPeer(t *testing.T) {
	stub, stop, sign := startOIDCStubFor(localIssuer, "workfort-local")
	defer stop()
	key := "flk_" + strings.Repeat("4e5f6a7b", 8)
	var good, bad atomic.Int32
	flow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+key && r.URL.Path == "/v1/runtime/agents/sleeper/start" {
			good.Add(1)
		} else {
			bad.Add(1)
		}
		_, _ = w.Write([]byte(`{"status":"started"}`))
	}))
	defer flow.Close()

	dsn, stateDir := freshDB(t), t.TempDir()
	saved := dsn + ".flow-runtime.json"
	if usingPostgres() {
		saved = filepath.Join(stateDir, "hive", "flow-runtime.json")
	}
	peers := func(key string) map[string]any {
		return map[string]any{"flow": map[string]any{"base_url": flow.URL, "key": key}}
	}

	// A malformed key refuses the whole seed and saves nothing.
	refused := writeLocalSeedWithPeers(t, stub+"/jwks", peers(key+"0"))
	out := startLocalDaemonIn(t, stateDir, dsn, "--local-mode", "--seed-file", refused).expectExit()
	if !strings.Contains(out, "peers.flow: key is not a valid flk_ key") || strings.Contains(out, key[4:]) {
		t.Error("malformed key: the error is missing or contains the key")
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("file after a refused seed: %v", err)
	}

	seed := writeLocalSeedWithPeers(t, stub+"/jwks", peers(key))
	wake := func(d *localDaemon) (*client.Wake, error) {
		return client.New(d.url, sign(localSub, "localuser", "", nil)).WakeAgent(ctx(), "sleeper", client.WakeRequest{})
	}
	d := startLocalDaemonIn(t, stateDir, dsn, "--local-mode", "--seed-file", seed)
	d.waitHealthy()
	human := client.New(d.url, sign(localSub, "localuser", "", nil))
	teams, err := human.ListTeams(ctx())
	if err != nil || len(teams) == 0 {
		t.Fatalf("teams = %v, %v", teams, err)
	}
	if _, err := human.CreateAgent(ctx(), "sleeper", "sleeper", teams[0].ID, "", ""); err != nil {
		t.Fatal(err)
	}
	if w, err := wake(d); err != nil || w.Status != "waking" {
		t.Errorf("wake = %+v, %v", w, err)
	}
	d.stop()
	if info, err := os.Stat(saved); err != nil || info.Mode() != 0o600 {
		t.Errorf("saved file = %v, %v, want mode 0600", info, err)
	}

	if err := os.Remove(seed); err != nil {
		t.Fatal(err)
	}
	d = startLocalDaemonIn(t, stateDir, dsn, "--local-mode", "--seed-file", seed)
	d.waitHealthy()
	if w, err := wake(d); err != nil || w.Status != "waking" {
		t.Errorf("wake after a restart = %+v, %v", w, err)
	}
	d.stop()
	if good.Load() != 2 || bad.Load() != 0 {
		t.Errorf("Flow received %d good and %d other requests, want 2 and 0", good.Load(), bad.Load())
	}

	// A file that others can read is not used, but Hive starts.
	if err := os.Chmod(saved, 0o644); err != nil {
		t.Fatal(err)
	}
	d = startLocalDaemonIn(t, stateDir, dsn, "--local-mode", "--seed-file", seed)
	d.waitHealthy()
	if w, err := wake(d); w == nil || w.Status != "runtime_unavailable" {
		t.Errorf("wake with a readable file = %+v, %v", w, err)
	}
	d.stop()
	if good.Load()+bad.Load() != 2 {
		t.Error("the key of a readable file was sent")
	}

	if strings.Contains(d.logs(), key[4:]) {
		t.Error("the daemon logged the key")
	}
	if strings.Contains(dumpDB(t, dsn), key[4:]) {
		t.Error("the database contains the key")
	}
}

// dumpDB returns the content of the whole database, with no daemon running.
func dumpDB(t *testing.T, dsn string) string {
	t.Helper()
	var dump string
	if usingPostgres() {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRow("SELECT schema_to_xml('public', true, false, '')::text").Scan(&dump); err != nil {
			t.Fatal(err)
		}
	} else {
		for _, suffix := range []string{"", "-wal"} {
			b, err := os.ReadFile(dsn + suffix)
			if err != nil && (suffix == "" || !os.IsNotExist(err)) {
				t.Fatal(err)
			}
			dump += string(b)
		}
	}
	if !strings.Contains(dump, "sleeper") {
		t.Fatal("the dump misses the agent")
	}
	return dump
}
