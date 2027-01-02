// SPDX-License-Identifier: Apache-2.0

// Package embed runs Hive inside another Go program, such as the single-binary
// Fort. It opens no listeners, handles no signals and keeps no state outside
// the Module, so that several modules can run in one process.
//
// Agent replacement through Nexus and certificate enrollment are only in the
// standalone daemon.
package embed

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/boot"
	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra"
	"github.com/Work-Fort/Hive/internal/infra/attachmentfs"
	"github.com/Work-Fort/Hive/internal/infra/flow"
	"github.com/Work-Fort/Hive/internal/infra/flowruntime"
	"github.com/Work-Fort/Hive/internal/infra/s3"
	"github.com/Work-Fort/Hive/internal/localseed"
	"github.com/Work-Fort/Hive/internal/metrics"
	"github.com/Work-Fort/Hive/internal/policy"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/Work-Fort/Hive/internal/rollout"
	"github.com/Work-Fort/Hive/web"
)

const (
	moduleName   = "hive"
	modulePrefix = "/hive"
)

// Module is a running Hive.
type Module struct {
	log        *slog.Logger
	store      domain.Store
	oidc       *hiveauth.OIDCProvider // nil without OIDC
	holds      *flow.HoldClient       // nil without FlowURL
	objects    *s3.Storage            // nil without AttachmentStorage
	files      *attachmentfs.Storage  // nil without AttachmentsInFS
	policy     *policy.DBProvider
	metrics    *metrics.Metrics // nil when off
	handlers   *daemon.Handlers
	requests   *requests
	main, mtls http.Handler

	stop    context.CancelFunc // ends the workers
	workers sync.WaitGroup

	closeOnce sync.Once
	closeErr  error
}

// Start opens and migrates the database and starts Hive's background work. ctx
// bounds only Start; Close ends the module.
func Start(ctx context.Context, cfg Config) (*Module, error) {
	m, err := start(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("hive: %w", err)
	}
	return m, nil
}

func start(ctx context.Context, cfg Config) (_ *Module, err error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	if cfg.DataDir != "" {
		if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
			return nil, fmt.Errorf("create data directory: %w", err)
		}
	}

	runCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	m := &Module{log: cfg.Logger, stop: stop, requests: newRequests()}
	defer func() {
		if err != nil {
			// No worker runs yet.
			err = errors.Join(err, m.release())
		}
	}()

	store, err := infra.Open(cfg.DatabaseDSN)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	m.store = store
	flowPeerPath := localseed.FlowPeerPath(cfg.DatabaseDSN, cfg.DataDir)
	local, err := boot.Seed(ctx, m.store, boot.SeedOptions{LocalMode: cfg.LocalMode, SeedFile: cfg.SeedFile, FlowPeerPath: flowPeerPath})
	if err != nil {
		return nil, err
	}
	keepers := domain.KeeperSettings{DefaultKeeper: cfg.DefaultKeeper, DefaultLoginKeeper: cfg.DefaultLoginKeeper}.Trimmed()
	if keepers != (domain.KeeperSettings{}) {
		if _, err := m.store.ImportKeeperSettings(ctx, keepers, "DefaultKeeper"); err != nil {
			return nil, fmt.Errorf("import the default keepers: %w", err)
		}
	}

	oidcCfg := hiveauth.OIDCConfig{
		Issuer:      strings.TrimSpace(cfg.OIDCIssuer),
		JWKSURL:     strings.TrimSpace(cfg.OIDCJWKSURL),
		ClientID:    strings.TrimSpace(cfg.OIDCClientID),
		Audiences:   cfg.OIDCAudiences,
		GroupsClaim: cfg.OIDCGroupsClaim,
		AgentClaim:  cfg.OIDCAgentClaim,
		CACertPath:  cfg.OIDCCACert,
		CacheFile:   cfg.JWKSCacheFile,

		RefreshInterval: cfg.jwksRefresh,
	}
	// The seeded user's sub stays reserved without LocalMode, because the rule
	// that names it stays in the policy.
	var localHumanSub string
	var localWorkers *domain.LocalMode
	if local != nil {
		localHumanSub = local.HumanSub
		if cfg.LocalMode {
			localWorkers = local
			boot.LocalOIDC(&oidcCfg, local)
		}
	}
	if oidcCfg.JWKSURL != "" && oidcCfg.Issuer == "" {
		return nil, errors.New("OIDCJWKSURL requires OIDCIssuer")
	}
	var oidcValidator hiveauth.Validator
	if oidcCfg.Issuer != "" {
		if m.oidc, err = hiveauth.NewOIDCProvider(runCtx, oidcCfg); err != nil {
			return nil, fmt.Errorf("init oidc provider: %w", err)
		}
		oidcValidator = m.oidc
	}

	if m.policy, err = policy.NewDBProvider(runCtx, m.store, cfg.PolicyPollInterval); err != nil {
		return nil, fmt.Errorf("load db policy: %w", err)
	}
	admins := slices.Sorted(maps.Keys(daemon.BootstrapAdminSet(cfg.BootstrapAdmins)))
	if len(m.policy.Snapshot().Rules) == 0 && len(admins) == 0 {
		m.log.Warn("the policy has no rules and there are no BootstrapAdmins: every REST and MCP request will be denied")
	}
	bundleRules, err := policy.NewBundleRules(cfg.PrivilegedPermissions)
	if err != nil {
		return nil, fmt.Errorf("PrivilegedPermissions: %w", err)
	}

	health := daemon.NewHealthService()
	provisioning := daemon.NewProvisioningService(m.store, health, cfg.MaxRoleDepth)
	provisioning.SetMemoryShare(cfg.MemoryBudgetShare)
	if cfg.MetricsEnabled {
		m.metrics = metrics.New(metrics.Config{Version: cfg.Version, Source: m.store, HealthStatus: health.StatusCode})
		provisioning.SetMetrics(m.metrics)
	}
	boot.RegisterChecks(health, m.store, provisioning)

	// Without Nexus there are no replacements. Agents wake through Flow's local
	// agent runtime in local mode, as with the standalone daemon.
	var wake *replace.Service
	if cfg.LocalMode {
		if wake, err = boot.FlowWake(m.store, provisioning.Profiles(), flowruntime.Config{}, true, false, flowPeerPath); err != nil {
			return nil, err
		}
		provisioning.SetWake(wake)
	}
	var rolloutHolds rollout.Holds
	if cfg.FlowURL != "" {
		if m.holds, err = flow.NewHoldClient(flow.HoldConfig{URL: cfg.FlowURL, TokenFile: cfg.FlowTokenFile}); err != nil {
			return nil, fmt.Errorf("init flow hold client: %w", err)
		}
		health.RegisterPeriodicCheck(daemon.FlowHoldsCheckName, daemon.FlowHoldsCheck(m.holds))
		rolloutHolds = m.holds
		if wake != nil {
			wake.Holds = m.holds
		}
	}
	rollouts := daemon.NewRollouts(m.store, provisioning.Profiles(), nil, rolloutHolds)

	var enrollOpts daemon.EnrollmentOptions
	if cfg.LocalMode {
		enrollOpts.Local = boot.LocalKeyDir(filepath.Join(cfg.DataDir, "agent-keys"))
	}
	enrollment := daemon.NewEnrollmentService(m.store, enrollOpts)

	var attachments *daemon.AttachmentObjects
	if st := cfg.AttachmentStorage; st != nil {
		if m.objects, err = s3.New(s3.Config{
			Endpoint: st.Endpoint, Region: st.Region, Bucket: st.Bucket,
			AccessKeyID: st.AccessKeyID, SecretAccessKey: st.SecretAccessKey, SessionToken: st.SessionToken,
			Prefix: st.FortPrefix, PresignTTL: st.PresignTTL, IfNoneMatch: st.IfNoneMatch,
		}); err != nil {
			return nil, fmt.Errorf("AttachmentStorage: %w", err)
		}
		attachments = daemon.NewAttachmentObjects(m.objects, cfg.AttachmentQuota)
	}
	if cfg.AttachmentBackend == AttachmentsInFS {
		if m.files, err = attachmentfs.New(cfg.AttachmentDir); err != nil {
			return nil, err
		}
		attachments = daemon.NewAttachmentFiles(m.files)
	}

	var assets fs.FS
	if !cfg.DisableUI {
		if assets = cfg.UIAssets; assets == nil {
			assets = web.Assets()
		}
	}
	var mtlsCfg *hiveauth.MTLSConfig
	if cfg.MTLS != nil {
		mtlsCfg = &hiveauth.MTLSConfig{
			CertFile:     cfg.MTLS.CertFile,
			KeyFile:      cfg.MTLS.KeyFile,
			ClientCAFile: cfg.MTLS.ClientCAFile,
			SANSuffix:    cfg.MTLS.SANSuffix,
		}
	}
	m.handlers, err = daemon.NewHandlers(daemon.ServerConfig{
		Version:         cfg.Version,
		OIDCValidator:   oidcValidator,
		APIKeyValidator: hiveauth.NewAPIKeyValidator(m.store),
		MTLSConfig:      mtlsCfg,
		Policy:          m.policy,
		BootstrapAdmins: admins,
		BundleRules:     bundleRules,
		BundlesMaxAge:   cfg.BundlesMaxAge,
		LocalHumanSub:   localHumanSub,
		LocalWorkers:    localWorkers,
		Health:          health,
		Store:           m.store,
		Provisioning:    provisioning,
		UIAssets:        assets,
		Wake:            wake,
		Rollouts:        rollouts,
		Metrics:         m.metrics,
		PublicURL:       cfg.PublicURL,
		OIDCIssuer:      oidcCfg.Issuer,
		Enrollment:      enrollment,

		AttachmentObjects: attachments,
	})
	if err != nil {
		return nil, err
	}
	m.main, m.mtls = m.requests.track(m.handlers.Main), m.requests.track(m.handlers.MTLS)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sweeper := daemon.NewSweeperService(m.store)
	sweeper.SetMetrics(m.metrics)
	m.workers.Go(func() { health.StartPeriodic(runCtx, healthInterval) })
	m.workers.Go(func() { sweeper.Start(runCtx, cfg.SweeperInterval) })
	m.workers.Go(func() { attachments.Run(runCtx, m.store, cfg.SweeperInterval) })
	m.workers.Go(func() { enrollment.Run(runCtx) })
	m.workers.Go(func() { rollouts.Run(runCtx) })
	m.log.Info("Hive started", "version", cfg.Version)
	return m, nil
}

// Name returns "hive".
func (m *Module) Name() string { return moduleName }

// Prefix returns "/hive", the path below which the host mounts Handler. The
// host strips it: Handler serves /v1/..., /ui/... and /mcp.
func (m *Module) Prefix() string { return modulePrefix }

// Handler serves REST, MCP, health and the UI, and authenticates requests with
// OIDC tokens and API keys.
func (m *Module) Handler() http.Handler { return m.main }

// MTLSHandler serves the same routes and authenticates requests with client
// certificates. Its server needs MTLSTLSConfig. Nil without Config.MTLS.
func (m *Module) MTLSHandler() http.Handler { return m.mtls }

// MTLSTLSConfig returns the TLS configuration for the server of MTLSHandler,
// which verifies client certificates. Nil without Config.MTLS.
func (m *Module) MTLSTLSConfig() *tls.Config { return m.handlers.MTLSConfig }

// MetricsHandler serves GET /metrics without authentication, so the host must
// not expose it publicly. Nil unless Config.MetricsEnabled.
func (m *Module) MetricsHandler() http.Handler {
	if m.metrics == nil {
		return nil
	}
	return m.requests.track(m.metrics.Handler())
}

// ReloadPolicy reads the policy from the database now. On an error the
// previous one stays active.
func (m *Module) ReloadPolicy(ctx context.Context) error { return m.policy.Refresh(ctx) }

// Close ends the module: it refuses new requests, ends event streams, waits for
// requests in progress and background work, and closes the database. When ctx
// ends first, it stops waiting, closes the database and returns the error of
// ctx. Later calls return the result of the first.
//
// Call it before or while the host's http.Server shuts down, which waits for
// open event streams.
func (m *Module) Close(ctx context.Context) error {
	m.closeOnce.Do(func() {
		m.handlers.CloseStreams()
		err := m.requests.close(ctx)
		m.stop()
		done := make(chan struct{})
		go func() {
			defer close(done)
			m.workers.Wait()
			m.policy.Close()
			m.oidc.Close()
			m.holds.Close()
			m.objects.Close()
			m.files.Close()
		}()
		select {
		case <-done:
		case <-ctx.Done():
			err = ctx.Err()
		}
		if err = errors.Join(err, m.store.Close()); err != nil {
			m.closeErr = fmt.Errorf("hive: close: %w", err)
			m.log.Error("Hive stopped with an error", "err", err)
			return
		}
		m.log.Info("Hive stopped")
	})
	return m.closeErr
}

// release frees what a failed Start opened.
func (m *Module) release() error {
	m.stop()
	m.policy.Close()
	m.oidc.Close()
	m.holds.Close()
	m.objects.Close()
	m.files.Close()
	if m.store == nil {
		return nil
	}
	return m.store.Close()
}
