// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"path/filepath"
	"testing"

	"github.com/spf13/viper"

	"github.com/Work-Fort/Hive/internal/config"
)

func TestJWKSCacheFile(t *testing.T) {
	const postgres = "postgres://db/hive"
	inState := filepath.Join(config.GlobalPaths.StateDir, "oidc-cache.json")
	for name, tc := range map[string]struct {
		args      []string
		want      string
		stateless bool
	}{
		"SQLite":                  {nil, inState, false},
		"SQLite, no cache":        {[]string{"--jwks-cache-file="}, "", false},
		"SQLite, own file":        {[]string{"--jwks-cache-file=/x/jwks"}, "/x/jwks", false},
		"PostgreSQL":              {[]string{"--db=" + postgres}, "", true},
		"PostgreSQL, own file":    {[]string{"--db=" + postgres, "--jwks-cache-file=/x/jwks"}, "/x/jwks", true},
		"PostgreSQL, local mode":  {[]string{"--db=" + postgres, "--local-mode"}, inState, false},
		"PostgreSQL, long scheme": {[]string{"--db=postgresql://db/hive"}, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			config.InitViper()
			if err := NewCmd("test").ParseFlags(tc.args); err != nil {
				t.Fatal(err)
			}
			if got := jwksCacheFile(); got != tc.want {
				t.Errorf("jwksCacheFile = %q, want %q", got, tc.want)
			}
			if got := Stateless(); got != tc.stateless {
				t.Errorf("Stateless = %v, want %v", got, tc.stateless)
			}
		})
	}
}
