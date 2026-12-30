// SPDX-License-Identifier: Apache-2.0
package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/localseed"
	"github.com/Work-Fort/Hive/internal/policy"
)

// Of the seeded admins only the Flow service may read the team directory.
func TestLocalSeed_FlowReadsDirectories(t *testing.T) {
	flowKey, otherKey := "hvk_"+strings.Repeat("0a1b2c3d", 8), "hvk_"+strings.Repeat("1b2c3d4e", 8)
	ident := func(name, typ, key string) map[string]any {
		return map[string]any{"username": name, "type": typ, "role": "admin", "keys": []string{key}}
	}
	for _, c := range []struct {
		name      string
		flowType  string
		flowTeams int
	}{
		{"service", "service", http.StatusOK},
		{"agent named flow", "agent", http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			seed, err := json.Marshal(map[string]any{
				"schema": localseed.Schema, "service": "hive",
				"oidc":          map[string]any{"issuer": "http://127.0.0.1:1", "jwks_url": "http://127.0.0.1:1/jwks", "audience": "workfort-local"},
				"human":         map[string]any{"sub": "human-sub", "username": "localuser", "role": "super_admin"},
				"identities":    []any{ident("flow", c.flowType, flowKey), ident("other-admin", "service", otherKey)},
				"worker_policy": map[string]any{"principal_prefix": "local-worker-", "role": "local-worker"},
			})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "seed.json")
			if err := os.WriteFile(path, seed, 0o400); err != nil {
				t.Fatal(err)
			}
			store, err := sqlite.Open(sqlitetest.Path(t))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err := localseed.Apply(ctx, store, path, filepath.Join(t.TempDir(), "flow.json")); err != nil {
				t.Fatal(err)
			}
			prov, err := policy.NewDBProvider(ctx, store, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer prov.Close()
			srv := daemon.NewServer(daemon.ServerConfig{
				APIKeyValidator: hiveauth.NewAPIKeyValidator(store), Policy: prov, Health: daemon.NewHealthService(), Store: store, LocalHumanSub: "human-sub",
			})
			for _, r := range []struct {
				who, key, path string
				want           int
			}{
				{"flow", flowKey, "/v1/directory/teams", c.flowTeams},
				{"flow", flowKey, "/v1/directory/principals", http.StatusOK},
				{"other-admin", otherKey, "/v1/directory/teams", http.StatusForbidden},
				{"other-admin", otherKey, "/v1/directory/principals", http.StatusOK},
			} {
				req := httptest.NewRequest(http.MethodGet, r.path, nil)
				req.Header.Set("Authorization", "Bearer "+r.key)
				rr := httptest.NewRecorder()
				srv.Handler.ServeHTTP(rr, req)
				if rr.Code != r.want {
					t.Errorf("%s: GET %s = %d, want %d: %s", r.who, r.path, rr.Code, r.want, rr.Body.String())
				}
				// Only the Flow service sees people it shares no team with.
				if strings.HasSuffix(r.path, "/principals") {
					full := r.who == "flow" && c.flowType == "service"
					if got := strings.Contains(rr.Body.String(), "human-sub"); got != full {
						t.Errorf("%s: full principal directory = %v, want %v: %s", r.who, got, full, rr.Body.String())
					}
				}
			}
		})
	}
}
