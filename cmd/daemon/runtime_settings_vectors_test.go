// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/log"
	"github.com/spf13/viper"
	"google.golang.org/protobuf/proto"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/postgres"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
	"github.com/Work-Fort/Hive/internal/replace"
)

type settingStep struct {
	Do       string
	Runtime  string
	Body     json.RawMessage
	Status   int
	Answer   json.RawMessage
	Setting  json.RawMessage
	OK       bool
	Imported bool
	Error    *struct{ Reason, Name string }
	Audit    *struct {
		Action, Runtime string
		Names           []string
	}
}

type settingSequence struct {
	ID    string
	Steps []settingStep
}

// forEachSettingStore runs fn on SQLite and, when HIVE_TEST_POSTGRES_DSN is
// set, on PostgreSQL, whose public schema is dropped first.
func forEachSettingStore(t *testing.T, fn func(t *testing.T, store domain.Store)) {
	t.Run("sqlite", func(t *testing.T) {
		store, err := sqlite.Open(sqlitetest.Path(t))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		fn(t, store)
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("HIVE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("set HIVE_TEST_POSTGRES_DSN to run PostgreSQL tests")
		}
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec("DROP SCHEMA public CASCADE; CREATE SCHEMA public")
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		store, err := postgres.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.Close() })
		fn(t, store)
	})
}

// TestRuntimeSettingVectors runs the sequences of Proto's
// contract-tests/hive_device_grants_and_runtime_settings.json: the starts
// through the imports of the daemon, the calls through one running server.
func TestRuntimeSettingVectors(t *testing.T) {
	raw, err := os.ReadFile("../../internal/daemon/testdata/hive_device_grants_and_runtime_settings.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		RuntimeEnv struct{ Sequences []settingSequence } `json:"runtime_env"`
		Keepers    struct{ Sequences []settingSequence }
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.RuntimeEnv.Sequences) == 0 || len(file.Keepers.Sequences) == 0 {
		t.Fatal("no vectors")
	}
	run := func(kind string, seqs []settingSequence) {
		for _, seq := range seqs {
			t.Run(kind+"/"+seq.ID, func(t *testing.T) {
				forEachSettingStore(t, func(t *testing.T, store domain.Store) {
					r := newSettingRunner(t, store, kind == "keepers")
					for i, s := range seq.Steps {
						r.step(i, s)
					}
				})
			})
		}
	}
	run("runtime-env", file.RuntimeEnv.Sequences)
	run("keepers", file.Keepers.Sequences)
}

type settingRunner struct {
	*testing.T
	store   domain.Store
	catalog *replace.RuntimeEnvCatalog
	srv     *http.Server
	log     *bytes.Buffer
	keepers bool
}

func newSettingRunner(t *testing.T, store domain.Store, keepers bool) *settingRunner {
	r := &settingRunner{T: t, store: store, catalog: replace.NewRuntimeEnvCatalog(store), log: &bytes.Buffer{}, keepers: keepers}
	log.SetOutput(r.log)
	t.Cleanup(func() { log.SetOutput(os.Stderr); viper.Reset() })
	r.srv = hiveDaemon.NewServer(hiveDaemon.ServerConfig{Store: store, Health: hiveDaemon.NewHealthService(), RuntimeEnv: r.catalog})
	return r
}

func (r *settingRunner) call(method, path string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	r.srv.Handler.ServeHTTP(rr, req)
	return rr
}

// same compares two ProtoJSON bodies as messages of the type of m.
func (r *settingRunner) same(i int, m proto.Message, got, want []byte) {
	r.Helper()
	g, w := m.ProtoReflect().New().Interface(), m.ProtoReflect().New().Interface()
	if err := wire.Unmarshal(got, g); err != nil {
		r.Fatalf("step %d: %v", i, err)
	}
	if err := wire.Unmarshal(want, w); err != nil {
		r.Fatal(err)
	}
	if !proto.Equal(g, w) {
		r.Errorf("step %d: got %s, want %s", i, got, want)
	}
}

func (r *settingRunner) step(i int, s settingStep) {
	r.Helper()
	r.log.Reset()
	reply := "" // the error answer
	switch s.Do {
	case "start":
		reply = r.start(i, s)
	case "list":
		r.same(i, &hivev1.ListRuntimeEnvResponse{}, r.call(http.MethodGet, "/v1/runtime-env", nil).Body.Bytes(), s.Body)
	case "get":
		r.same(i, &hivev1.KeeperSettings{}, r.call(http.MethodGet, "/v1/settings/keepers", nil).Body.Bytes(), s.Body)
	case "put", "delete":
		path, answer := "/v1/runtime-env/"+url.PathEscape(s.Runtime), proto.Message(&hivev1.RuntimeEnv{})
		if r.keepers {
			path, answer = "/v1/settings/keepers", &hivev1.KeeperSettings{}
		}
		rr := r.call(map[string]string{"put": http.MethodPut, "delete": http.MethodDelete}[s.Do], path, s.Body)
		if rr.Code != s.Status {
			r.Errorf("step %d: %d %s, want %d", i, rr.Code, rr.Body, s.Status)
		}
		if s.Status == http.StatusOK {
			r.same(i, answer, rr.Body.Bytes(), s.Answer)
		} else {
			reply = rr.Body.String()
		}
	default:
		r.Fatalf("step %d: unknown %q", i, s.Do)
	}
	if s.Error != nil {
		word := map[string]string{"reserved": "must not be set", "secret": "looks like the name of a secret", "invalid": "invalid variable name",
			"body": "the body is not a valid", "runtime": "runtime"}[s.Error.Reason]
		if word == "" || !strings.Contains(reply, word) || !strings.Contains(reply, s.Error.Name) {
			r.Errorf("step %d: error %q, want %+v", i, reply, *s.Error)
		}
	}
	if !r.keepers {
		if out := reply + r.log.String(); strings.Contains(out, "example-value") {
			r.Errorf("step %d: a value is in the error or the log: %s", i, out)
		}
		r.audit(i, s)
	}
}

func (r *settingRunner) audit(i int, s settingStep) {
	r.Helper()
	logged := r.log.String()
	if s.Audit == nil {
		if strings.Contains(logged, "action=runtime_env.") {
			r.Errorf("step %d: audited: %s", i, logged)
		}
		return
	}
	if !strings.Contains(logged, "action=runtime_env."+s.Audit.Action) || !strings.Contains(logged, "runtime="+s.Audit.Runtime) {
		r.Errorf("step %d: audit = %s", i, logged)
	}
	for _, n := range s.Audit.Names {
		if !strings.Contains(logged, n) {
			r.Errorf("step %d: audit lacks %s: %s", i, n, logged)
		}
	}
}

// start imports the settings as a start of the daemon does.
func (r *settingRunner) start(i int, s settingStep) string {
	r.Helper()
	viper.Reset()
	ctx := context.Background()
	var err error
	if r.keepers {
		var set map[string]string
		if err := json.Unmarshal(s.Setting, &set); err != nil {
			r.Fatal(err)
		}
		viper.Set("default-keeper", set["default_keeper"])
		viper.Set("default-login-keeper", set["default_login_keeper"])
		err = importKeeperSettings(ctx, r.store)
	} else {
		if string(s.Setting) != "null" {
			viper.Set("runtime-env", string(s.Setting))
		}
		err = importRuntimeEnv(ctx, r.catalog)
	}
	if (err == nil) != s.OK {
		r.Errorf("step %d: start = %v, want ok %v", i, err, s.OK)
	}
	logged := r.log.String()
	if got := strings.Contains(logged, "imported --"); got != s.Imported {
		r.Errorf("step %d: imported = %v, want %v (%s)", i, got, s.Imported, logged)
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// A second Hive that starts at the same time imports nothing.
func TestImportRuntimeEnv_Once(t *testing.T) {
	forEachSettingStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		results := make(chan bool, 4)
		for range cap(results) {
			go func() {
				ok, err := store.ImportRuntimeEnv(ctx, []*domain.RuntimeEnv{{Runtime: "adjutant-acp", Env: map[string]string{"MODE": "a"}}})
				if err != nil {
					t.Error(err)
				}
				results <- ok
			}()
		}
		var got []bool
		for range cap(results) {
			got = append(got, <-results)
		}
		if n := len(slices.DeleteFunc(got, func(ok bool) bool { return !ok })); n != 1 {
			t.Errorf("%d imports", n)
		}
	})
}
