// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestRuntimeEnvNames(t *testing.T) {
	raw, err := os.ReadFile("../daemon/testdata/hive_device_grants_and_runtime_settings.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		RuntimeEnv struct {
			Names []struct{ Name, Result string }
		} `json:"runtime_env"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.RuntimeEnv.Names) == 0 {
		t.Fatal("no vectors")
	}
	names := append(file.RuntimeEnv.Names,
		// AUTH alone doesn't make a name secret-like.
		struct{ Name, Result string }{"ADJUTANT_AUTH_SHARE_DIR", "ok"}, struct{ Name, Result string }{"GIT_AUTHOR_NAME", "ok"},
		struct{ Name, Result string }{"AUTH_TOKEN", "secret"}, struct{ Name, Result string }{"MY_SECRET", "secret"},
		struct{ Name, Result string }{"DB_PASSWORD", "secret"}, struct{ Name, Result string }{"API_KEY", "secret"},
		struct{ Name, Result string }{"GITHUB_PAT", "secret"})
	for _, c := range names {
		e := &RuntimeEnv{Runtime: "r", Env: map[string]string{c.Name: "hunter22"}}
		err := e.Normalize()
		want := map[string]string{"ok": "", "invalid": "invalid variable name", "reserved": "must not be set", "secret": "looks like the name of a secret"}[c.Result]
		if c.Result == "ok" {
			if err != nil {
				t.Errorf("%q: %v", c.Name, err)
			}
			continue
		}
		if want == "" || !errors.Is(err, ErrInvalidRuntimeEnv) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hunter22") {
			t.Errorf("%q: err = %v, want %s", c.Name, err, c.Result)
		}
	}
	err = (&RuntimeEnv{Runtime: "r", Env: map[string]string{"MODE": "hunter22\x00"}}).Normalize()
	if !errors.Is(err, ErrInvalidRuntimeEnv) || strings.Contains(err.Error(), "hunter22") {
		t.Errorf("NUL in a value: %v", err)
	}
}
