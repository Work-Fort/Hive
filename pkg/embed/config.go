// SPDX-License-Identifier: Apache-2.0
package embed

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/policy"
)

const (
	defaultGroupsClaim     = "groups"
	defaultAgentClaim      = "type=agent"
	defaultSweeperInterval = 30 * time.Second
	healthInterval         = 30 * time.Second
)

// Config configures a Module. Hive reads nothing else: no flags, environment
// variables or config files.
type Config struct {
	// Version is reported by /ui/health and the metrics.
	Version string
	// DatabaseDSN is a postgres:// DSN or the path of a SQLite file. Every
	// module needs a database of its own. Empty: hive.db in DataDir.
	DatabaseDSN string
	// DataDir is Hive's own state directory, created if needed. It holds the
	// default database and JWKS cache, and in local mode agents' keys and
	// Flow's runtime settings. Required in local mode or without DatabaseDSN.
	DataDir string
	// FortID identifies the fort in the module's log lines.
	FortID string
	// PublicURL is the address at which a person opens Hive's pages, including
	// any path in front of them.
	PublicURL string

	// OIDCIssuer enables OIDC bearer tokens.
	OIDCIssuer string
	// OIDCJWKSURL is where to fetch the signing keys; the issuer is then never
	// contacted. It requires OIDCIssuer.
	OIDCJWKSURL   string
	OIDCClientID  string
	OIDCAudiences []string
	// OIDCGroupsClaim is the claim with a person's groups; empty is "groups".
	OIDCGroupsClaim string
	// OIDCAgentClaim is the claim=value that marks an agent's token; empty is
	// "type=agent".
	OIDCAgentClaim string
	// OIDCCACert is the path of a PEM CA bundle for the issuer.
	OIDCCACert string
	// JWKSCacheFile keeps the signing keys across restarts. Empty:
	// oidc-cache.json in DataDir, or no cache without DataDir.
	JWKSCacheFile string

	// BootstrapAdmins are immutable super-admin principals.
	BootstrapAdmins []string
	// PolicyPollInterval is how often to look for policy changes that other
	// processes made; zero is 5s, negative is never.
	PolicyPollInterval time.Duration
	// PrivilegedPermissions are the super-admin permissions of other services.
	// Nil: policy.DefaultPrivilegedPermissions. Empty: only Hive's own.
	PrivilegedPermissions []string
	// BundlesMaxAge is how long services may cache the shared bundles; zero is
	// the default.
	BundlesMaxAge time.Duration

	// LocalMode imports SeedFile on the first start and refuses to run without
	// a policy. It excludes BootstrapAdmins.
	LocalMode bool
	// SeedFile is the seed of LocalMode; empty is the default path.
	SeedFile string

	// SweeperInterval is how often expired leases are released; zero is 30s.
	SweeperInterval time.Duration
	// MaxRoleDepth bounds the role hierarchy; zero is the default.
	MaxRoleDepth int
	// MemoryBudgetShare is the share (0, 1] of the context window for memory
	// loaded at start; zero is the default.
	MemoryBudgetShare float64
	// MetricsEnabled turns MetricsHandler on.
	MetricsEnabled bool
	// DefaultKeeper and DefaultLoginKeeper are imported into the database
	// once, and then ignored.
	DefaultKeeper      string
	DefaultLoginKeeper string

	// Logger gets the module's lifecycle messages; nil is slog.Default(). Hive's
	// services log to the default logger of github.com/charmbracelet/log, which
	// the module never changes.
	Logger *slog.Logger

	// UIAssets are the files of the web UI; nil is the UI compiled into Hive
	// (build tag ui). DisableUI serves none.
	UIAssets  fs.FS
	DisableUI bool

	// FlowURL is Flow's base URL, for looking up holds before Hive wakes or
	// restarts an agent. Empty: no hold checks.
	FlowURL string
	// FlowTokenFile is the path of a file with Hive's bearer token for FlowURL.
	FlowTokenFile string

	// MTLS enables MTLSHandler.
	MTLS *MTLSConfig
}

// MTLSConfig configures the handler for agents and services that authenticate
// with client certificates. The files are read again when they change.
type MTLSConfig struct {
	CertFile     string
	KeyFile      string
	ClientCAFile string
	// SANSuffix is the DNS suffix of client certificates; the label before it
	// is the principal. Empty: the common name is.
	SANSuffix string
}

// normalize checks cfg and fills in the defaults.
func (cfg *Config) normalize() error {
	if cfg.DatabaseDSN == "" {
		if cfg.DataDir == "" {
			return errors.New("DatabaseDSN or DataDir is required")
		}
		cfg.DatabaseDSN = filepath.Join(cfg.DataDir, "hive.db")
	}
	switch {
	case cfg.LocalMode && cfg.DataDir == "":
		return errors.New("LocalMode requires DataDir")
	case cfg.LocalMode && len(daemon.BootstrapAdminSet(cfg.BootstrapAdmins)) > 0:
		return errors.New("LocalMode cannot be combined with BootstrapAdmins, which would override the seeded policy")
	case !cfg.LocalMode && cfg.SeedFile != "":
		return errors.New("SeedFile requires LocalMode")
	}
	var err error
	if cfg.PublicURL, err = daemon.ValidatePublicURL(cfg.PublicURL); err != nil {
		return fmt.Errorf("PublicURL: %w", err)
	}
	if cfg.OIDCGroupsClaim == "" {
		cfg.OIDCGroupsClaim = defaultGroupsClaim
	}
	if cfg.OIDCAgentClaim == "" {
		cfg.OIDCAgentClaim = defaultAgentClaim
	}
	if cfg.JWKSCacheFile == "" && cfg.DataDir != "" {
		cfg.JWKSCacheFile = filepath.Join(cfg.DataDir, "oidc-cache.json")
	}
	if cfg.PolicyPollInterval == 0 {
		cfg.PolicyPollInterval = policy.DefaultDBPollInterval
	}
	if cfg.SweeperInterval <= 0 {
		cfg.SweeperInterval = defaultSweeperInterval
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	cfg.Logger = cfg.Logger.With("module", moduleName)
	if cfg.FortID != "" {
		cfg.Logger = cfg.Logger.With("fort_id", cfg.FortID)
	}
	return nil
}
