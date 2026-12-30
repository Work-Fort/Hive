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

	const json = `{"Adjutant-ACP":{"Sharkfin":"localhost/ACP:v1","allot":"localhost/acp-allot:v1"}}`
	check := func(form string) {
		t.Helper()
		m, err := runtimeImages()
		if err != nil || len(m) != 1 || m["adjutant-acp"]["sharkfin"] != "localhost/ACP:v1" || m["adjutant-acp"]["allot"] != "localhost/acp-allot:v1" {
			t.Errorf("%s: %v, %v", form, m, err)
		}
	}
	set("runtime-images", json)
	check("JSON string")
	for form, file := range map[string]string{
		"config file map":    "runtime-images:\n  Adjutant-ACP:\n    Sharkfin: localhost/ACP:v1\n    allot: localhost/acp-allot:v1\n",
		"config file string": "runtime-images: '" + json + "'\n",
	} {
		viper.Reset()
		viper.SetConfigType("yaml")
		viper.SetDefault("runtime-images", "")
		if err := viper.ReadConfig(strings.NewReader(file)); err != nil {
			t.Fatal(err)
		}
		check(form)
	}
	for _, v := range []any{
		"nope", `{"a":"img:v1"}`, map[string]any{"a": "img:v1"}, map[string]any{"a": map[string]any{"b": 1}},
		`{"a":{}}`, `{"a":{"b":""}}`, `{"a":{"b":"c","d":"c"}}`,
	} {
		set("runtime-images", v)
		if _, err := runtimeImages(); err == nil {
			t.Errorf("accepted images %v", v)
		}
	}
	set("runtime-env", `{"Adjutant-ACP":{"MixedCase":"v"}}`)
	if l, err := runtimeEnv(); err != nil || len(l) != 1 || l[0].Runtime != "adjutant-acp" || l[0].Env["MixedCase"] != "v" {
		t.Errorf("env = %v, %v", l, err)
	}
	for _, v := range []string{`{"a":{"K":hunter22}}`, `{"a":{"K=":"hunter22"}}`, `{"a":{"hunter22!":"x"}}`, `{"a":{"API_KEY":"hunter22"}}`} {
		set("runtime-env", v)
		if _, err := runtimeEnv(); err == nil || strings.Contains(err.Error(), "hunter22") {
			t.Errorf("%s: err = %v", v, err)
		}
	}
	for _, k := range []string{"ADJUTANT_AGENT_NAME", "adjutant_Agent_name"} {
		set("runtime-env", `{"adjutant-acp":{"OK":"v","`+k+`":"hunter22"}}`)
		if _, err := runtimeEnv(); err == nil || !strings.Contains(err.Error(), k+" must not be set") || strings.Contains(err.Error(), "hunter22") {
			t.Errorf("%s: err = %v", k, err)
		}
	}
	viper.Reset()
	if m, err := runtimeImages(); err != nil || len(m) != 0 {
		t.Errorf("unset = %v, %v", m, err)
	}
}

func TestNexusAuthShare(t *testing.T) {
	t.Cleanup(viper.Reset)
	for v, ok := range map[string]bool{"": true, " workfort-auth ": true, "workfort-auth/claude": false, "../auth": false} {
		viper.Reset()
		viper.Set("nexus-auth-share", v)
		share, err := nexusAuthShare()
		if (err == nil) != ok || (ok && share != strings.TrimSpace(v)) {
			t.Errorf("%q: %q, %v", v, share, err)
		}
	}
}
