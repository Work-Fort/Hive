// SPDX-License-Identifier: Apache-2.0
package embed

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/Work-Fort/Hive/internal/boot"
	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra"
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
	// With PostgreSQL outside local mode it is ignored and never created.
	DataDir string
	// NoLocalDisk makes Start fail for every setting that could write to the
	// local disk: DataDir, JWKSCacheFile, LocalMode, a SQLite file and
	// AttachmentsInFS. Set it where Hive must not touch the host's disk.
	NoLocalDisk bool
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
	// oidc-cache.json in DataDir, or no cache without DataDir or with
	// PostgreSQL outside local mode.
	JWKSCacheFile string
	// jwksRefresh is how often to fetch the signing keys; zero is the default.
	// Only tests set it.
	jwksRefresh time.Duration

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

	// AttachmentBackend is where new files attached to documents are kept:
	// AttachmentsInDB, AttachmentsInFS or AttachmentsInS3. Empty: AttachmentsInS3
	// with AttachmentStorage, otherwise AttachmentsInDB. Files that are in the
	// database already stay there and work with every backend; those in the other
	// two need their backend.
	AttachmentBackend string
	// AttachmentDir is the directory of AttachmentsInFS, created if needed.
	// Empty: attachments in DataDir; with PostgreSQL outside local mode, which
	// ignores DataDir, it is required.
	AttachmentDir string
	// AttachmentStorage is the S3-compatible object storage of AttachmentsInS3,
	// such as Cloudflare R2. Clients transfer the files directly: their bytes
	// pass neither through the module nor to DataDir.
	AttachmentStorage *AttachmentStorageConfig
	// AttachmentQuota limits the bytes in AttachmentStorage, which it requires.
	// Nil: no limit but those of each document.
	AttachmentQuota AttachmentQuota

	// MTLS enables MTLSHandler.
	MTLS *MTLSConfig
}

// The values of Config.AttachmentBackend.
const (
	AttachmentsInDB = boot.AttachmentsInDB // in the database
	AttachmentsInFS = boot.AttachmentsInFS // in files below AttachmentDir
	AttachmentsInS3 = boot.AttachmentsInS3 // in AttachmentStorage
)

// AttachmentStorageConfig is an S3-compatible object storage. Browsers also need
// a CORS rule of the bucket, which allows PUT with the headers Content-Type and
// If-None-Match, and GET, from the origin of the Fort.
type AttachmentStorageConfig struct {
	// Endpoint is the base URL of the storage, without the bucket. Clients must
	// reach it too.
	Endpoint string
	// Region is the signing region; empty is "auto", that of R2.
	Region string
	Bucket string

	AccessKeyID     string
	SecretAccessKey string
	// SessionToken is that of temporary credentials.
	SessionToken string

	// FortPrefix is the start of every key and must differ between Forts that
	// share a bucket. Hive's keys are <FortPrefix>/hive/pending/<upload ID> and
	// <FortPrefix>/hive/blobs/<attachment ID>.
	FortPrefix string
	// PresignTTL is how long the URLs for clients work; zero is 15 minutes.
	PresignTTL time.Duration
	// IfNoneMatch has the storage refuse a second upload to the same URL. It
	// must support "If-None-Match: *" for PUT, as R2 does.
	IfNoneMatch bool
}

// ErrAttachmentQuota is what AttachmentQuota.Reserve returns, possibly
// wrapped, when there is no room.
var ErrAttachmentQuota = domain.ErrAttachmentQuota

// AttachmentQuota reserves and counts the bytes in AttachmentStorage. Its
// methods are called concurrently, and again after a failure or a crash:
// Reserve, Commit and Release must have no further effect when repeated for
// the same upload, and Release must accept an upload that was never reserved.
type AttachmentQuota interface {
	// Reserve atomically sets bytes aside for an upload, or returns
	// ErrAttachmentQuota. Any other error is a temporary failure.
	Reserve(ctx context.Context, uploadID string, bytes int64) error
	// Commit turns the reservation of an upload into used bytes.
	Commit(ctx context.Context, uploadID string, bytes int64) error
	// Release gives back the reservation of an upload that was abandoned.
	Release(ctx context.Context, uploadID string) error
	// Delete gives back the used bytes of an attachment, after its object was
	// deleted. A call repeated after a crash can't be told from a new one:
	// implement AttachmentQuotaDeleter too to avoid that.
	Delete(ctx context.Context, bytes int64) error
}

// AttachmentQuotaDeleter is an optional extension of AttachmentQuota. When
// Config.AttachmentQuota implements it, its DeleteObject is called instead of
// Delete, with an ID that is unique to the deleted attachment and the same in
// every retry, so that the bytes can be given back exactly once.
type AttachmentQuotaDeleter = domain.AttachmentQuotaDeleter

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

// checkNoLocalDisk refuses the settings that need the local disk. The errors
// don't contain the DSN, which may have a password.
func (cfg *Config) checkNoLocalDisk() error {
	switch {
	case cfg.LocalMode:
		return errors.New("NoLocalDisk cannot be combined with LocalMode")
	case cfg.DataDir != "":
		return errors.New("NoLocalDisk cannot be combined with DataDir")
	case cfg.JWKSCacheFile != "":
		return errors.New("NoLocalDisk cannot be combined with JWKSCacheFile")
	case cfg.DatabaseDSN != ":memory:" && !infra.IsPostgres(cfg.DatabaseDSN):
		return errors.New("NoLocalDisk requires a postgres:// DatabaseDSN")
	case cfg.AttachmentBackend == AttachmentsInFS:
		return errors.New("NoLocalDisk cannot be combined with the AttachmentBackend fs")
	case cfg.AttachmentDir != "":
		return errors.New("NoLocalDisk cannot be combined with AttachmentDir")
	}
	return nil
}

// normalizeAttachments checks where attachments are kept. DataDir must be
// final.
func (cfg *Config) normalizeAttachments() error {
	backend, err := boot.AttachmentBackend(cfg.AttachmentBackend, cfg.AttachmentStorage != nil)
	if err != nil {
		return fmt.Errorf("AttachmentBackend: %w", err)
	}
	cfg.AttachmentBackend = backend
	if backend != AttachmentsInFS {
		if cfg.AttachmentDir != "" {
			return errors.New("AttachmentDir requires the AttachmentBackend fs")
		}
		return nil
	}
	if cfg.AttachmentDir == "" {
		if cfg.DataDir == "" {
			return errors.New("the AttachmentBackend fs requires AttachmentDir, or a DataDir that is in use")
		}
		cfg.AttachmentDir = filepath.Join(cfg.DataDir, "attachments")
	}
	return nil
}

// normalize checks cfg and fills in the defaults.
func (cfg *Config) normalize() error {
	if cfg.NoLocalDisk {
		if err := cfg.checkNoLocalDisk(); err != nil {
			return err
		}
	}
	// With PostgreSQL only local mode keeps files.
	if infra.IsPostgres(cfg.DatabaseDSN) && !cfg.LocalMode {
		cfg.DataDir = ""
	}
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
	case cfg.AttachmentQuota != nil && cfg.AttachmentStorage == nil:
		return errors.New("AttachmentQuota requires AttachmentStorage")
	case !cfg.LocalMode && cfg.SeedFile != "":
		return errors.New("SeedFile requires LocalMode")
	}
	err := cfg.normalizeAttachments()
	if err != nil {
		return err
	}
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
