// SPDX-License-Identifier: Apache-2.0
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

const (
	EnvPrefix           = "HIVE"
	ConfigFileName      = "config"
	ConfigType          = "yaml"
	DefaultBind         = "127.0.0.1"
	DefaultPort         = 17000
	DefaultMaxRoleDepth = 10

	// MetricsListenAddrKey is the config key of the metrics listener's address.
	MetricsListenAddrKey = "metrics.listen_addr"
)

// Paths holds XDG-compliant directory paths.
type Paths struct {
	ConfigDir string
	StateDir  string
}

var GlobalPaths *Paths

func init() {
	GlobalPaths = GetPaths()
}

// GetPaths returns XDG-compliant directory paths.
func GetPaths() *Paths {
	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to get home directory: %v\n", err)
			os.Exit(1)
		}
		configHome = filepath.Join(home, ".config")
	}

	stateHome := os.Getenv("XDG_STATE_HOME")
	if stateHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: failed to get home directory: %v\n", err)
			os.Exit(1)
		}
		stateHome = filepath.Join(home, ".local", "state")
	}

	return &Paths{
		ConfigDir: filepath.Join(configHome, "hive"),
		StateDir:  filepath.Join(stateHome, "hive"),
	}
}

// InitDirs creates all necessary directories.
func InitDirs() error {
	dirs := []string{
		GlobalPaths.ConfigDir,
		GlobalPaths.StateDir,
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}
	return nil
}

// InitViper sets up viper defaults and config file search paths.
func InitViper() {
	viper.SetDefault("bind", DefaultBind)
	viper.SetDefault("port", DefaultPort)
	viper.SetDefault("log-level", "debug")
	viper.SetDefault("db", "")
	viper.SetDefault("max-role-depth", DefaultMaxRoleDepth)
	viper.SetDefault("memory-budget-share", 0.25)

	// OIDC authentication
	viper.SetDefault("oidc-issuer", "")
	viper.SetDefault("oidc-jwks-url", "")
	viper.SetDefault("oidc-client-id", "")
	viper.SetDefault("oidc-audiences", "")
	viper.SetDefault("oidc-groups-claim", "groups")
	viper.SetDefault("oidc-agent-claim", "type=agent")
	viper.SetDefault("oidc-ca-cert", "")
	viper.SetDefault("jwks-cache-file", filepath.Join(GlobalPaths.StateDir, "oidc-cache.json"))

	// HuJSON authorization policy
	viper.SetDefault("policy-file", "")
	viper.SetDefault("bootstrap-admin", "")

	// Local WorkFort mode
	viper.SetDefault("local-mode", false)
	viper.SetDefault("seed-file", "")

	// Dedicated mTLS listener
	viper.SetDefault("mtls-addr", "")
	viper.SetDefault("mtls-cert", "")
	viper.SetDefault("mtls-key", "")
	viper.SetDefault("mtls-client-ca", "")
	viper.SetDefault("mtls-san-suffix", "")

	// Prometheus metrics listener (off without an address)
	viper.SetDefault(MetricsListenAddrKey, "")

	// Agent replacement through Nexus (disabled without nexus-url)
	viper.SetDefault("nexus-url", "")
	viper.SetDefault("nexus-client-cert", "")
	viper.SetDefault("nexus-client-key", "")
	viper.SetDefault("nexus-ca-cert", "")
	viper.SetDefault("nexus-token-file", "")
	viper.SetDefault("nexus-auth-share", "")
	viper.SetDefault("runtime-images", "")
	viper.SetDefault("runtime-env", "")

	// Client / CLI defaults (mcp-bridge, export, import, admin)
	viper.SetDefault("url", "")
	viper.SetDefault("identity", "")
	viper.SetDefault("token", "")
	viper.SetDefault("token-file", "")
	viper.SetDefault("credentials-file", "")
	viper.SetDefault("client-cert", "")
	viper.SetDefault("client-key", "")
	viper.SetDefault("ca-cert", "")

	viper.SetConfigName(ConfigFileName)
	viper.SetConfigType(ConfigType)
	viper.AddConfigPath(GlobalPaths.ConfigDir)

	viper.SetEnvPrefix(EnvPrefix)
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	viper.AutomaticEnv()
	// The key replacer does not cover the dot of a nested key.
	viper.BindEnv(MetricsListenAddrKey, "HIVE_METRICS_LISTEN_ADDR") //nolint:errcheck
}

// LoadConfig reads the config file if present.
func LoadConfig() error {
	if err := viper.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); ok {
			return nil
		}
		return fmt.Errorf("read config: %w", err)
	}
	return nil
}

// BindFlags binds cobra flags to viper.
func BindFlags(flags *pflag.FlagSet) error {
	flagsToBind := []string{"log-level"}
	for _, name := range flagsToBind {
		if err := viper.BindPFlag(name, flags.Lookup(name)); err != nil {
			return fmt.Errorf("bind flag %s: %w", name, err)
		}
	}
	return nil
}
