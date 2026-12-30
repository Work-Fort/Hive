// SPDX-License-Identifier: Apache-2.0
package admin

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/policy"
)

var (
	repairFlowKey  = "hvk_" + strings.Repeat("0a1b2c3d", 8)
	repairOtherKey = "hvk_" + strings.Repeat("1b2c3d4e", 8)
	repairOldKey   = "hvk_" + strings.Repeat("2c3d4e5f", 8)
)

// forEachRepairDB runs fn on SQLite and, when HIVE_TEST_POSTGRES_DSN is set, on
// PostgreSQL, in a schema of its own because other packages reset the public one.
func forEachRepairDB(t *testing.T, fn func(t *testing.T, dsn string, store domain.Store)) {
	open := func(t *testing.T, dsn string) {
		store, err := infra.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		fn(t, dsn, store)
	}
	t.Run("sqlite", func(t *testing.T) { open(t, sqlitetest.Path(t)) })
	t.Run("postgres", func(t *testing.T) {
		base := os.Getenv("HIVE_TEST_POSTGRES_DSN")
		if base == "" {
			t.Skip("set HIVE_TEST_POSTGRES_DSN to run PostgreSQL tests")
		}
		db, err := sql.Open("pgx", base)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec("DROP SCHEMA IF EXISTS hive_admin_test CASCADE; CREATE SCHEMA hive_admin_test"); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(base)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("search_path", "hive_admin_test")
		u.RawQuery = q.Encode()
		open(t, u.String())
	})
}

// importOldSeed stores what a seed left before Flow had team:read: one rule for
// all admins.
func importOldSeed(t *testing.T, store domain.Store, admins ...string) {
	t.Helper()
	key := func(id, name, principal, plain string) *domain.APIKey {
		prefix, hash, err := hiveauth.ParseAPIKey(plain)
		if err != nil {
			t.Fatal(err)
		}
		return &domain.APIKey{ID: id, Name: name, Principal: principal, KeyPrefix: prefix, KeyHash: hash, Scopes: []string{"agent:manage"}}
	}
	team := &domain.Team{ID: "tm_local", Name: "local-workers"}
	err := store.ImportLocalSeed(context.Background(), &domain.LocalSeed{
		LocalMode: domain.LocalMode{Issuer: "http://issuer", JWKSURL: "http://keys/jwks", Audience: "aud", HumanSub: "human-sub", WorkerPrefix: "local-worker-", WorkerTeamID: team.ID},
		Team:      team,
		Rules: []domain.PolicyRule{
			{ID: "pr_human", Team: "*", Principals: []string{"human-sub"}, Capabilities: []string{"*"}},
			{ID: "pr_admins", Team: "*", Principals: admins, Capabilities: []string{"agent:manage"}, Description: "admins"},
		},
		Keys: []*domain.APIKey{
			key("ak_flow", "seed:flow:0", "flow", repairFlowKey),
			key("ak_flow_old", "seed:flow:1", "flow", repairOldKey),
			key("ak_other", "seed:other-admin:0", "other-admin", repairOtherKey),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RevokeAPIKey(context.Background(), "ak_flow_old", time.Now()); err != nil {
		t.Fatal(err)
	}
}

func runRepair(dsn string, args ...string) (string, error) {
	cmd, out := NewCmd(), &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs(append([]string{"repair-local-flow-read", "--db", dsn}, args...))
	err := cmd.Execute()
	return out.String(), err
}

type grants struct {
	Policy *domain.PolicySnapshot
	Keys   []*domain.APIKey
}

func readGrants(t *testing.T, store domain.Store) grants {
	t.Helper()
	snap, err := store.GetPolicySnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	keys, err := store.ListAPIKeys(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	return grants{snap, keys}
}

// expectStatus sends real requests with the plaintext key.
func expectStatus(t *testing.T, store domain.Store, key string, want map[string]int) {
	t.Helper()
	for path, code := range want {
		if rr := get(t, store, key, path); rr.Code != code {
			t.Errorf("GET %s = %d, want %d: %s", path, rr.Code, code, rr.Body.String())
		}
	}
}

// expectFullDirectory checks whether key sees a person that it shares no team
// with.
func expectFullDirectory(t *testing.T, store domain.Store, key string, want bool) {
	t.Helper()
	rr := get(t, store, key, principalsPath)
	if got := strings.Contains(rr.Body.String(), "human-sub"); rr.Code != http.StatusOK || got != want {
		t.Errorf("full principal directory = %v (%d), want %v: %s", got, rr.Code, want, rr.Body.String())
	}
}

func get(t *testing.T, store domain.Store, key, path string) *httptest.ResponseRecorder {
	t.Helper()
	prov, err := policy.NewDBProvider(context.Background(), store, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer prov.Close()
	srv := daemon.NewServer(daemon.ServerConfig{
		APIKeyValidator: hiveauth.NewAPIKeyValidator(store), Policy: prov, Health: daemon.NewHealthService(), Store: store,
	})
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer "+key)
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, r)
	return rr
}

const (
	teamsPath      = "/v1/directory/teams"
	principalsPath = "/v1/directory/principals"
)

func TestRepairLocalFlowRead_SharedRule(t *testing.T) {
	forEachRepairDB(t, func(t *testing.T, dsn string, store domain.Store) {
		ctx := context.Background()
		importOldSeed(t, store, "flow", "other-admin")
		// Grants that an operator added.
		for _, r := range []*domain.PolicyRule{
			{ID: "pr_extra", Team: "*", Principals: []string{"flow"}, Capabilities: []string{"task:read"}, Description: "operator"},
			{ID: "pr_team", Team: "team-x", Principals: []string{"flow"}, Capabilities: []string{"role:read"}},
		} {
			if err := store.CreatePolicyRule(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
		expectStatus(t, store, repairFlowKey, map[string]int{teamsPath: 403})
		expectFullDirectory(t, store, repairFlowKey, false)
		before := readGrants(t, store) // after the request, which touched last_used_at

		out, err := runRepair(dsn)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Principal: flow", "ak_flow (seed:flow:0)", "pr_admins", "pr_extra", "+ team:read, directory:read -> scopes", "New policy rule: team *, principals [flow], capabilities [team:read, directory:read]", "Preview only"} {
			if !strings.Contains(out, want) {
				t.Errorf("preview lacks %q:\n%s", want, out)
			}
		}
		if strings.Contains(out, "ak_flow_old") || strings.Contains(out, "ak_other") {
			t.Errorf("preview names a revoked or foreign key:\n%s", out)
		}
		if got := readGrants(t, store); !reflect.DeepEqual(got, before) {
			t.Fatalf("the preview changed the database: %+v", got)
		}

		if out, err := runRepair(dsn, "--apply"); err != nil || !strings.Contains(out, "Applied.") {
			t.Fatalf("apply: %v\n%s", err, out)
		}
		after := readGrants(t, store)
		if after.Policy.Revision != before.Policy.Revision+1 {
			t.Errorf("revision = %d, want %d", after.Policy.Revision, before.Policy.Revision+1)
		}
		added := 0
		old := map[string]domain.PolicyRule{}
		for _, r := range before.Policy.Rules {
			old[r.ID] = r
		}
		for _, r := range after.Policy.Rules {
			if o, ok := old[r.ID]; ok {
				if !reflect.DeepEqual(r, o) {
					t.Errorf("rule changed: %+v, was %+v", r, o)
				}
				continue
			}
			added++
			if r.Team != "*" || !reflect.DeepEqual(r.Principals, []string{"flow"}) || !reflect.DeepEqual(r.Capabilities, []string{"team:read", "directory:read"}) {
				t.Errorf("new rule = %+v", r)
			}
		}
		if added != 1 || len(after.Policy.Rules) != len(old)+1 {
			t.Errorf("%d new rules of %d", added, len(after.Policy.Rules))
		}
		for i, k := range after.Keys {
			want := *before.Keys[i]
			if k.ID == "ak_flow" {
				want.Scopes = []string{"agent:manage", "team:read", "directory:read"}
			}
			if !reflect.DeepEqual(*k, want) {
				t.Errorf("key = %+v, want %+v", *k, want)
			}
		}
		expectStatus(t, store, repairFlowKey, map[string]int{teamsPath: 200, principalsPath: 200})
		expectStatus(t, store, repairOtherKey, map[string]int{teamsPath: 403})
		expectStatus(t, store, repairOldKey, map[string]int{teamsPath: 401})
		expectFullDirectory(t, store, repairFlowKey, true)
		expectFullDirectory(t, store, repairOtherKey, false)

		after = readGrants(t, store) // the requests touched last_used_at
		for _, args := range [][]string{{"--apply"}, {}} {
			if out, err := runRepair(dsn, args...); err != nil || !strings.Contains(out, "Already satisfied") {
				t.Errorf("repeat %v: %v\n%s", args, err, out)
			}
		}
		if got := readGrants(t, store); !reflect.DeepEqual(got, after) {
			t.Errorf("repeating the repair changed the database: %+v", got)
		}
	})
}

func TestRepairLocalFlowRead_OwnRule(t *testing.T) {
	forEachRepairDB(t, func(t *testing.T, dsn string, store domain.Store) {
		importOldSeed(t, store, "flow")
		r, err := store.GetPolicyRule(context.Background(), "pr_admins")
		if err != nil {
			t.Fatal(err)
		}
		r.Capabilities = append(r.Capabilities, "task:read") // an operator's
		if err := store.UpdatePolicyRule(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		if out, err := runRepair(dsn, "--apply"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		got := readGrants(t, store)
		if len(got.Policy.Rules) != 2 {
			t.Errorf("rules = %+v", got.Policy.Rules)
		}
		r, err = store.GetPolicyRule(context.Background(), "pr_admins")
		if err != nil || !reflect.DeepEqual(r.Capabilities, []string{"agent:manage", "task:read", "team:read", "directory:read"}) || r.Description != "admins" {
			t.Errorf("rule = %+v, %v", r, err)
		}
		expectStatus(t, store, repairFlowKey, map[string]int{teamsPath: 200, principalsPath: 200})
	})
}

// A database whose seed or earlier repair already gave Flow team:read gets
// directory:read alone.
func TestRepairLocalFlowRead_OnlyDirectoryMissing(t *testing.T) {
	forEachRepairDB(t, func(t *testing.T, dsn string, store domain.Store) {
		ctx := context.Background()
		importOldSeed(t, store, "flow")
		err := store.ChangePrincipalGrants(ctx, "flow", func(snap *domain.PolicySnapshot, _ []*domain.APIKey) (*domain.GrantChange, error) {
			for _, r := range snap.Rules {
				if r.ID == "pr_admins" {
					r.Capabilities = []string{"agent:manage", "team:read"}
					return &domain.GrantChange{KeyScopes: map[string][]string{"ak_flow": {"agent:manage", "team:read"}}, UpdateRule: &r}, nil
				}
			}
			return nil, errors.New("no pr_admins")
		})
		if err != nil {
			t.Fatal(err)
		}
		expectStatus(t, store, repairFlowKey, map[string]int{teamsPath: 200})
		expectFullDirectory(t, store, repairFlowKey, false)

		out, err := runRepair(dsn, "--apply")
		if err != nil || strings.Count(out, "  + directory:read -> ") != 2 || strings.Contains(out, "+ team:read") {
			t.Fatalf("apply: %v\n%s", err, out)
		}
		r, err := store.GetPolicyRule(ctx, "pr_admins")
		if err != nil || !reflect.DeepEqual(r.Capabilities, []string{"agent:manage", "team:read", "directory:read"}) {
			t.Errorf("rule = %+v, %v", r, err)
		}
		expectFullDirectory(t, store, repairFlowKey, true)
		if out, err := runRepair(dsn, "--apply"); err != nil || !strings.Contains(out, "Already satisfied") {
			t.Errorf("repeat: %v\n%s", err, out)
		}
	})
}

// A group's other members must not get the reads either.
func TestRepairLocalFlowRead_Group(t *testing.T) {
	forEachRepairDB(t, func(t *testing.T, dsn string, store domain.Store) {
		ctx := context.Background()
		importOldSeed(t, store, "group:services")
		if err := store.CreatePolicyGroup(ctx, &domain.PolicyGroup{Name: "services", Members: []string{"flow", "other-admin"}}); err != nil {
			t.Fatal(err)
		}
		if out, err := runRepair(dsn, "--apply"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		expectStatus(t, store, repairFlowKey, map[string]int{teamsPath: 200})
		expectStatus(t, store, repairOtherKey, map[string]int{teamsPath: 403})
	})
}

func TestRepairLocalFlowRead_Refuses(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, want string
		setup      func(t *testing.T, store domain.Store) error
	}{
		{"revoked key", "no active seeded API key", func(t *testing.T, s domain.Store) error {
			importOldSeed(t, s, "flow", "other-admin")
			return s.RevokeAPIKey(ctx, "ak_flow", time.Now())
		}},
		{"only another key of flow", "no active seeded API key", func(t *testing.T, s domain.Store) error {
			importOldSeed(t, s, "flow")
			if err := s.RevokeAPIKey(ctx, "ak_flow", time.Now()); err != nil {
				return err
			}
			return s.CreateAPIKey(ctx, &domain.APIKey{ID: "ak_x", Name: "flow", Principal: "flow", KeyPrefix: "hvk_", KeyHash: "x", Scopes: []string{"agent:manage"}})
		}},
		{"removed rule", "no policy rule gives flow agent:manage", func(t *testing.T, s domain.Store) error {
			importOldSeed(t, s, "flow")
			return s.DeletePolicyRule(ctx, "pr_admins")
		}},
		{"emptied policy", "no policy rule gives flow agent:manage", func(t *testing.T, s domain.Store) error {
			importOldSeed(t, s, "flow")
			_, err := s.ReplacePolicy(ctx, &domain.PolicySnapshot{})
			return err
		}},
		{"not local mode", "not set up by a local-mode seed", func(*testing.T, domain.Store) error { return nil }},
	} {
		t.Run(c.name, func(t *testing.T) {
			forEachRepairDB(t, func(t *testing.T, dsn string, store domain.Store) {
				if err := c.setup(t, store); err != nil {
					t.Fatal(err)
				}
				before := readGrants(t, store)
				for _, args := range [][]string{{}, {"--apply"}} {
					if out, err := runRepair(dsn, args...); err == nil || !strings.Contains(err.Error(), c.want) {
						t.Errorf("%v: %v, want %q\n%s", args, err, c.want, out)
					}
				}
				if got := readGrants(t, store); !reflect.DeepEqual(got, before) {
					t.Errorf("a refused repair changed the database: %+v", got)
				}
			})
		})
	}
	t.Run("deleted key", func(t *testing.T) {
		path := sqlitetest.Path(t)
		store, err := infra.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		importOldSeed(t, store, "flow")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec("DELETE FROM api_keys WHERE principal = 'flow'"); err != nil {
			t.Fatal(err)
		}
		if _, err := runRepair(path, "--apply"); err == nil || !strings.Contains(err.Error(), "no active seeded API key") {
			t.Errorf("err = %v", err)
		}
		if keys, err := store.ListAPIKeys(ctx, "flow"); err != nil || len(keys) != 0 {
			t.Errorf("keys = %+v, %v", keys, err)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "typo.db")
		if _, err := runRepair(path); err == nil {
			t.Error("no error")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("the preview created %s: %v", path, err)
		}
	})
}
