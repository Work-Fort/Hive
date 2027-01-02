// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"path/filepath"
	"strings"

	"github.com/spf13/viper"

	"github.com/Work-Fort/Hive/internal/config"
	"github.com/Work-Fort/Hive/internal/infra"
)

// Stateless reports whether the daemon keeps nothing on the local disk: it uses
// PostgreSQL and is not in local mode, which keeps agents' keys in the state
// directory.
func Stateless() bool {
	return infra.IsPostgres(viper.GetString("db")) && !viper.GetBool("local-mode")
}

// jwksCacheFile returns the path of the OIDC signing key cache; empty is no
// cache. Without a setting that is a file in the state directory, or no cache
// if the daemon is stateless.
func jwksCacheFile() string {
	if viper.IsSet("jwks-cache-file") || Stateless() {
		return strings.TrimSpace(viper.GetString("jwks-cache-file"))
	}
	return filepath.Join(config.GlobalPaths.StateDir, "oidc-cache.json")
}
