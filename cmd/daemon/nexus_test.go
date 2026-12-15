// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestRuntimeConfig(t *testing.T) {
	t.Cleanup(viper.Reset)
	set := func(key string, v any) { viper.Reset(); viper.Set(key, v) }

	for _, v := range []any{`{"adjutant-acp":"localhost/acp:v1"}`, map[string]any{"adjutant-acp": "localhost/acp:v1"}} {
		set("runtime-images", v)
		if m, err := runtimeImages(); err != nil || len(m) != 1 || m["adjutant-acp"] != "localhost/acp:v1" {
			t.Errorf("%v: %v, %v", v, m, err)
		}
	}
	for _, v := range []string{"nope", `{"a":""}`, `{"":"b"}`, `{"a":"b c"}`} {
		set("runtime-images", v)
		if _, err := runtimeImages(); err == nil {
			t.Errorf("accepted images %s", v)
		}
	}
	set("runtime-env", `{"adjutant-acp":{"MixedCase":"v"}}`)
	if m, err := runtimeEnv(); err != nil || m["adjutant-acp"]["MixedCase"] != "v" {
		t.Errorf("env = %v, %v", m, err)
	}
	for _, v := range []string{`{"a":{"K":hunter22}}`, `{"a":{"K=":"hunter22"}}`} {
		set("runtime-env", v)
		if _, err := runtimeEnv(); err == nil || strings.Contains(err.Error(), "hunter22") {
			t.Errorf("%s: err = %v", v, err)
		}
	}
	viper.Reset()
	if m, err := runtimeImages(); err != nil || len(m) != 0 {
		t.Errorf("unset = %v, %v", m, err)
	}
}
