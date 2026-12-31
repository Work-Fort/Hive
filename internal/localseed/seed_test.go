// SPDX-License-Identifier: Apache-2.0
package localseed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/log"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/policy"
)

var (
	testKey     = "hvk_" + strings.Repeat("0a1b2c3d", 8)
	testFlowKey = "flk_" + strings.Repeat("4e5f6a7b", 8)
)

func validSeed() map[string]any {
	return map[string]any{
		"schema": Schema, "service": "hive", "unknown": map[string]any{"x": 1},
		"oidc":          map[string]any{"issuer": "http://127.0.0.1:16180", "jwks_url": "http://pylon:18000/jwks", "audience": "workfort-local", "client_id": "x"},
		"human":         map[string]any{"sub": "human-sub", "username": "localuser", "role": "super_admin"},
		"identities":    []any{map[string]any{"username": "flow", "type": "service", "role": "admin", "keys": []any{testKey}}},
		"worker_policy": map[string]any{"principal_prefix": "local-worker-", "role": "local-worker"},
	}
}

func writeSeed(t *testing.T, v any) string {
	t.Helper()
	data, ok := v.(string)
	if !ok {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		data = string(b)
	}
	path := filepath.Join(t.TempDir(), "seed.json")
	if err := os.WriteFile(path, []byte(data), 0o400); err != nil {
		t.Fatal(err)
	}
	return path
}

func openStore(t *testing.T) domain.Store {
	t.Helper()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "hive.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func TestApply_FirstStart(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	logs := captureLog(t)
	if err := Apply(ctx, s, writeSeed(t, validSeed()), flowPath(t)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), testKey[4:]) {
		t.Error("the log contains a key")
	}

	local, err := s.GetLocalMode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if team, err := s.GetTeam(ctx, local.WorkerTeamID); err != nil || team.Name != WorkerTeam {
		t.Errorf("worker team = %+v, %v", team, err)
	}
	id, err := hiveauth.NewAPIKeyValidator(s).Validate(ctx, testKey)
	if err != nil || id.Username != "flow" || !reflect.DeepEqual(id.Scopes, []string{"agent:manage", "team:read", "directory:read"}) {
		t.Errorf("seeded key = %+v, %v", id, err)
	}

	snap, err := s.GetPolicySnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pol := policy.FromSnapshot(snap)
	guard := policy.NewGuard(snap, nil)
	if !guard.IsPrivilegedPrincipal("human-sub") {
		t.Error("the human is not protected")
	}
	if guard.IsPrivilegedPrincipal("flow") || guard.IsPrivilegedPrincipal("local-worker-wi-1") {
		t.Error("flow or a worker is privileged")
	}
	worker := map[string]bool{"role:read": true, "memory:read": true, "memory:write": true, "task:read": true, "task:write": true}
	for c := range policy.KnownCapabilities {
		// "*" doesn't cover the explicit-only capabilities.
		if got := pol.Can("human-sub", "localuser", nil, c, "any-team", ""); got == policy.IsExplicitOnlyCapability(c) {
			t.Errorf("human %s = %v", c, got)
		}
		if pol.Can("other-sub", "localuser", nil, c, "any-team", "") {
			t.Errorf("the human's username grants %s", c)
		}
		if got := pol.Can("flow", "flow", nil, c, "any-team", ""); got != (c == "agent:manage" || c == "team:read" || c == "directory:read") {
			t.Errorf("flow %s = %v", c, got)
		}
		if got := pol.Can("local-worker-wi-1", "local-worker-wi-1", nil, c, WorkerTeam, WorkerTeam); got != worker[c] {
			t.Errorf("worker %s = %v", c, got)
		}
		if pol.Can("local-worker-wi-1", "local-worker-wi-1", nil, c, "other-team", WorkerTeam) {
			t.Errorf("worker has %s on another team", c)
		}
	}
}

// Only the exact Flow service gets team:read and directory:read, in its key and in its rule.
func TestApply_OnlyFlowServiceReadsTeams(t *testing.T) {
	otherKey := "hvk_" + strings.Repeat("1b2c3d4e", 8)
	admin, flow := []string{"agent:manage"}, []string{"agent:manage", "team:read", "directory:read"}
	for _, c := range []struct {
		name, username, typ string
		want                []string
	}{
		{"flow service", "flow", "service", flow},
		{"flow agent", "flow", "agent", admin},
		{"other case", "Flow", "service", admin},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			s := openStore(t)
			m := validSeed()
			m["identities"] = []any{
				map[string]any{"username": "other-admin", "type": "service", "role": "admin", "keys": []any{otherKey}},
				map[string]any{"username": c.username, "type": c.typ, "role": "admin", "keys": []any{testKey}},
			}
			if err := Apply(ctx, s, writeSeed(t, m), flowPath(t)); err != nil {
				t.Fatal(err)
			}
			snap, err := s.GetPolicySnapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, who := range []struct {
				name, key string
				want      []string
			}{{c.username, testKey, c.want}, {"other-admin", otherKey, admin}} {
				if id, err := hiveauth.NewAPIKeyValidator(s).Validate(ctx, who.key); err != nil || id.Username != who.name || !reflect.DeepEqual(id.Scopes, who.want) {
					t.Errorf("key of %s = %+v, %v", who.name, id, err)
				}
				var caps []string
				for _, r := range snap.Rules {
					if slices.Contains(r.Principals, who.name) {
						caps = append(caps, r.Capabilities...)
					}
				}
				if !reflect.DeepEqual(caps, who.want) {
					t.Errorf("rules give %s %v, want %v", who.name, caps, who.want)
				}
			}
		})
	}
}

func TestApply_InitializedDoesNotReadSeed(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	logs := captureLog(t)
	if err := Apply(ctx, s, writeSeed(t, validSeed()), flowPath(t)); err != nil {
		t.Fatal(err)
	}
	// Even a wiped policy must not let a later seed regain access.
	if _, err := s.ReplacePolicy(ctx, &domain.PolicySnapshot{}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/nonexistent/seed.json", writeSeed(t, "garbage"), writeSeed(t, withFlow("http://flow:17200", testFlowKey))} {
		logs.Reset()
		saved := flowPath(t)
		if err := Apply(ctx, s, path, saved); err != nil {
			t.Errorf("Apply(%s) on an initialized database: %v", path, err)
		}
		if !strings.Contains(logs.String(), "seed ignored: already initialized") {
			t.Errorf("log = %q", logs.String())
		}
		expectNoFiles(t, saved)
	}
	if snap, err := s.GetPolicySnapshot(ctx); err != nil || len(snap.Rules) != 0 {
		t.Errorf("the seed was imported again: %+v, %v", snap, err)
	}
}

func TestApply_RejectsBadSeed(t *testing.T) {
	set := func(path string, v any) func(map[string]any) {
		return func(m map[string]any) {
			parts := strings.Split(path, ".")
			for _, p := range parts[:len(parts)-1] {
				m = m[p].(map[string]any)
			}
			if v == nil {
				delete(m, parts[len(parts)-1])
			} else {
				m[parts[len(parts)-1]] = v
			}
		}
	}
	ident := func(name, typ, role string, keys ...any) map[string]any {
		return map[string]any{"username": name, "type": typ, "role": role, "keys": keys}
	}
	flowPeer := func(url, key any) func(map[string]any) {
		return set("peers", map[string]any{"flow": map[string]any{"base_url": url, "key": key}})
	}
	idents := func(list ...any) func(map[string]any) { return set("identities", list) }
	for _, c := range []struct {
		name, want string
		edit       func(map[string]any)
	}{
		{"schema", "schema must be", set("schema", "workfort.local-seed/v2")},
		{"service", "service must be", set("service", "combine")},
		{"issuer", "oidc.issuer", set("oidc.issuer", "pylon")},
		{"jwks url", "oidc.jwks_url", set("oidc.jwks_url", nil)},
		{"audience", "oidc.audience", set("oidc.audience", "")},
		{"no sub", "human.sub", set("human.sub", nil)},
		{"wildcard sub", "human.sub", set("human.sub", "*")},
		{"prefix sub", "human.sub", set("human.sub", "a*")},
		{"group sub", "human.sub", set("human.sub", "group:x")},
		{"worker sub", "human.sub", set("human.sub", "local-worker-x")},
		{"human role", "human.role", set("human.role", "admin")},
		{"no worker prefix", "principal_prefix", set("worker_policy.principal_prefix", "")},
		{"wildcard worker prefix", "principal_prefix", set("worker_policy.principal_prefix", "*")},
		{"worker role", "worker_policy.role", set("worker_policy.role", "admin")},
		{"no identities", "identities is missing", set("identities", nil)},
		{"no role", "identities[0].role is missing", idents(ident("flow", "service", ""))},
		{"keeper named like a worker", "identities[0].username must not start", idents(ident("local-worker-k", "service", "auth-keeper"))},
		{"bad key of an unknown role", "identities[0].keys[0] is not a valid", idents(ident("x", "service", "new-role", testKey[:67]))},
		{"identity type", "identities[0].type", idents(ident("flow", "user", "admin"))},
		{"identity wildcard", "identities[0].username", idents(ident("f*", "service", "admin"))},
		{"identity named like the sub", "identities[0].username is a duplicate", idents(ident("human-sub", "service", "admin"))},
		{"admin worker", "must not start with", idents(ident("local-worker-x", "agent", "admin"))},
		{"short key", "identities[0].keys[0] is not a valid", idents(ident("flow", "service", "admin", testKey[:67]))},
		{"foreign key", "identities[0].keys[0] is not a valid", idents(ident("flow", "service", "admin", "sfk_"+testKey[4:]))},
		{"duplicate key", "identities[1].keys[0] is a duplicate", idents(ident("flow", "service", "admin", testKey), ident("b", "service", "admin", testKey))},
		{"peers type", "wrong JSON type", set("peers", "x")},
		{"flow peer type", "wrong JSON type", set("peers", map[string]any{"flow": testFlowKey})},
		{"empty flow peer", "peers.flow: base_url", flowPeer(nil, nil)},
		{"no flow URL", "peers.flow: base_url", flowPeer(nil, testFlowKey)},
		{"flow URL scheme", "peers.flow: base_url", flowPeer("ftp://flow", testFlowKey)},
		{"flow URL host", "peers.flow: base_url", flowPeer("http://:17200", testFlowKey)},
		{"flow URL credentials", "peers.flow: base_url", flowPeer("http://u:"+testFlowKey+"@flow", testFlowKey)},
		{"flow URL query", "peers.flow: base_url", flowPeer("http://flow?k="+testFlowKey, testFlowKey)},
		{"no flow key", "peers.flow: key", flowPeer("http://flow", nil)},
		{"short flow key", "peers.flow: key", flowPeer("http://flow", testFlowKey[:67])},
		{"uppercase flow key", "peers.flow: key", flowPeer("http://flow", "flk_"+strings.ToUpper(testFlowKey[4:]))},
		{"foreign flow key", "peers.flow: key", flowPeer("http://flow", testKey)},
		{"flow key with newline", "peers.flow: key", flowPeer("http://flow", testFlowKey+"\n")},
		{"wrong type", "wrong JSON type", set("identities", testKey)},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := validSeed()
			c.edit(m)
			expectRejected(t, writeSeed(t, m), c.want)
		})
	}
	t.Run("not JSON", func(t *testing.T) { expectRejected(t, writeSeed(t, `{"x": "`+testKey+`" oops`), "not valid JSON") })
	t.Run("missing", func(t *testing.T) { expectRejected(t, "/nonexistent/seed.json", "there is no seed file") })
	t.Run("directory", func(t *testing.T) { expectRejected(t, t.TempDir(), "not a regular file") })
	for _, mode := range []os.FileMode{0o440, 0o404, 0o420} {
		t.Run(mode.String(), func(t *testing.T) {
			path := writeSeed(t, validSeed())
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			expectRejected(t, path, "must have no access")
		})
	}
}

func expectRejected(t *testing.T, path, want string) {
	t.Helper()
	ctx := context.Background()
	s := openStore(t)
	saved := flowPath(t)
	err := Apply(ctx, s, path, saved)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want %q", err, want)
	}
	expectNoFiles(t, saved)
	if strings.Contains(err.Error(), testKey[4:60]) || strings.Contains(err.Error(), testFlowKey[4:60]) {
		t.Errorf("the error contains a key: %v", err)
	}
	if done, err := s.PolicyInitialized(ctx); err != nil || done {
		t.Errorf("a rejected seed initialized the database: %v, %v", done, err)
	}
}

func TestApply_LocalWorkerIdentity(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	m := validSeed()
	m["identities"] = []any{map[string]any{"username": "helper", "type": "agent", "role": "local-worker", "keys": []any{testKey}}}
	if err := Apply(ctx, s, writeSeed(t, m), flowPath(t)); err != nil {
		t.Fatal(err)
	}
	if a, err := s.GetAgent(ctx, "helper"); err != nil || a.TeamID == "" {
		t.Errorf("agent = %+v, %v", a, err)
	}
	snap, _ := s.GetPolicySnapshot(ctx)
	if !policy.FromSnapshot(snap).Can("helper", "helper", nil, "task:write", WorkerTeam, WorkerTeam) {
		t.Error("helper lacks the worker rights")
	}
}

func TestApply_AuthKeeperIdentity(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	m := validSeed()
	m["identities"] = []any{map[string]any{"username": "auth-keeper", "type": "service", "role": "auth-keeper", "keys": []any{testKey}}}
	if err := Apply(ctx, s, writeSeed(t, m), flowPath(t)); err != nil {
		t.Fatal(err)
	}
	id, err := hiveauth.NewAPIKeyValidator(s).Validate(ctx, testKey)
	if err != nil || id.Username != "auth-keeper" || !reflect.DeepEqual(id.Scopes, []string{"account:keep"}) {
		t.Errorf("seeded key = %+v, %v", id, err)
	}
	if _, err := s.GetAgent(ctx, "auth-keeper"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("the keeper is an agent: %v", err)
	}
	snap, err := s.GetPolicySnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pol := policy.FromSnapshot(snap)
	for c := range policy.KnownCapabilities {
		if pol.Can("auth-keeper", "auth-keeper", nil, c, WorkerTeam, WorkerTeam) {
			t.Errorf("the policy gives the keeper %s", c)
		}
	}
}

// A seed of a newer Pylon still starts this Hive, without access for what it
// does not know.
func TestApply_SkipsUnknownRoles(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	logs := captureLog(t)
	key := func(digit string) string { return "hvk_" + strings.Repeat(digit, 64) }
	m := validSeed()
	m["identities"] = []any{
		map[string]any{"username": "newcomer", "type": "service", "role": "new-role", "keys": []any{key("1")}},
		map[string]any{"username": "boss", "type": "service", "role": "super_admin", "keys": []any{key("2")}},
		map[string]any{"username": "mixed-up", "type": "service", "role": key("3"), "keys": []any{key("4")}},
		map[string]any{"username": "flow", "type": "service", "role": "admin", "keys": []any{testKey}},
	}
	if err := Apply(ctx, s, writeSeed(t, m), flowPath(t)); err != nil {
		t.Fatal(err)
	}
	keys := hiveauth.NewAPIKeyValidator(s)
	if id, err := keys.Validate(ctx, testKey); err != nil || id.Username != "flow" {
		t.Errorf("flow = %+v, %v", id, err)
	}
	for _, d := range []string{"1", "2", "4"} {
		if id, err := keys.Validate(ctx, key(d)); err == nil {
			t.Errorf("key of a skipped identity works: %+v", id)
		}
	}
	snap, err := s.GetPolicySnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"newcomer", "boss", "mixed-up"} {
		if !strings.Contains(logs.String(), name) {
			t.Errorf("the log does not name %s", name)
		}
		for c := range policy.KnownCapabilities {
			if policy.FromSnapshot(snap).Can(name, name, nil, c, WorkerTeam, WorkerTeam) {
				t.Errorf("%s has %s", name, c)
			}
		}
	}
	for _, d := range []string{"1", "2", "3", "4"} {
		if strings.Contains(logs.String(), strings.Repeat(d, 16)) {
			t.Error("the log contains a key")
		}
	}
}
