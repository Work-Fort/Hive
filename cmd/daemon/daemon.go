// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/log"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/builtinroles"
	"github.com/Work-Fort/Hive/internal/config"
	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra"
	"github.com/Work-Fort/Hive/internal/localseed"
	"github.com/Work-Fort/Hive/internal/metrics"
	"github.com/Work-Fort/Hive/internal/policy"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/Work-Fort/Hive/web"
)

// NewCmd returns the daemon cobra command.
func NewCmd(version string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "daemon",
		Short: "Start the Hive daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(version)
		},
	}

	flags := cmd.Flags()
	flags.String("bind", "127.0.0.1", "Bind address")
	flags.Int("port", 17000, "Listen port")
	flags.String("db", "", "Database DSN (postgres://... or SQLite file path)")
	flags.Duration("sweeper-interval", 30*time.Second, "Lease sweeper interval")

	// OIDC flags
	flags.String("oidc-issuer", "", "OIDC issuer URL (enables Bearer JWT validation)")
	flags.String("oidc-jwks-url", "", "Fetch OIDC signing keys from this URL and never contact the issuer (requires --oidc-issuer)")
	flags.String("oidc-client-id", "", "Primary OIDC audience / client ID")
	flags.String("oidc-audiences", "", "Comma-separated extra allowed OIDC audiences")
	flags.String("oidc-groups-claim", "groups", "OIDC JWT claim name for groups")
	flags.String("oidc-agent-claim", "type=agent", "OIDC JWT claim=value that marks an agent token; tokens without it are people and never act as an agent (empty: every OIDC token is a person)")
	flags.String("oidc-ca-cert", "", "Path to PEM CA bundle for OIDC discovery/JWKS requests")
	flags.String("jwks-cache-file", "", "Path to disk-cached OIDC discovery & JWKS file")

	// Policy flags
	flags.String("policy-file", "", "DEPRECATED: path to HuJSON policy file (transitional; the DB-backed policy is used when unset)")
	flags.String("bootstrap-admin", "", "Comma-separated immutable super-admin principals (env HIVE_BOOTSTRAP_ADMIN)")
	flags.String("privileged-permissions", strings.Join(policy.DefaultPrivilegedPermissions, ","), "Comma-separated super-admin permissions of other services (<service>:<resource>:<action>, \"*\" matches any part). A shared bundle with one is privileged: only policy:admin may change or assign it")
	flags.Duration("bundles-max-age", hiveDaemon.DefaultBundlesMaxAge, "How long services may use their cached copy of the shared bundles (max_age of GET /v1/policy/shared/bundles)")
	flags.Duration("policy-poll-interval", policy.DefaultDBPollInterval, "How often to check the DB policy revision for out-of-band changes")

	// Local WorkFort mode flags
	flags.Bool("local-mode", false, "Local WorkFort mode: import the seed file on the first start, and refuse to run without a policy")
	flags.String("seed-file", "", "Seed file that --local-mode imports on the first start (default "+localseed.DefaultPath+")")

	// Dedicated mTLS listener flags
	flags.String("mtls-addr", "", "Dedicated mTLS listen address (e.g. :17443)")
	flags.String("mtls-cert", "", "Path to server TLS certificate PEM for mTLS listener")
	flags.String("mtls-key", "", "Path to server TLS private key PEM for mTLS listener")
	flags.String("mtls-client-ca", "", "Path to client CA bundle PEM for mTLS listener")
	flags.String("mtls-san-suffix", "", "Expected DNS SAN suffix on agent/service client certs")

	flags.String("metrics-listen-addr", "", "Listen address of the unauthenticated Prometheus metrics listener, e.g. 127.0.0.1:9464 (default off)")
	flags.String("default-keeper", "", "Deprecated: imported into the database once, then ignored; use hive settings keepers set. Principal that keeps the sign-in of new openai-chatgpt accounts that name no keeper")

	flags.String("default-login-keeper", "", "Deprecated: imported into the database once, then ignored; use hive settings keepers set. Principal the app offers as keeper of claude-acp, agy-acp and github-copilot accounts (env HIVE_DEFAULT_LOGIN_KEEPER); never filled in by Hive")

	flags.String("public-url", "", "Address at which a person opens Hive's pages in the browser, including any path in front of them (env HIVE_PUBLIC_URL); the link of a model issue")

	addNexusFlags(flags)
	addProvisioningFlags(flags)
	addEnrollmentFlags(flags)
	addWakeFlags(flags)
	addHoldFlags(flags)

	bindKeys := append([]string{
		"bind", "port", "db", "sweeper-interval",
		"oidc-issuer", "oidc-jwks-url", "oidc-client-id", "oidc-audiences", "oidc-groups-claim", "oidc-agent-claim", "oidc-ca-cert", "jwks-cache-file",
		"policy-file", "bootstrap-admin", "policy-poll-interval", "privileged-permissions",
		"local-mode", "seed-file", "default-keeper", "default-login-keeper", "public-url",
		"mtls-addr", "mtls-cert", "mtls-key", "mtls-client-ca", "mtls-san-suffix",
	}, slices.Concat(nexusKeys, wakeKeys, holdKeys, provisioningKeys, enrollmentKeys)...)
	for _, k := range bindKeys {
		viper.BindPFlag(k, flags.Lookup(k)) //nolint:errcheck
	}
	viper.BindPFlag(config.MetricsListenAddrKey, flags.Lookup("metrics-listen-addr")) //nolint:errcheck

	return cmd
}

func run(version string) error {
	bind := viper.GetString("bind")
	port := viper.GetInt("port")
	db := viper.GetString("db")
	oidcIssuer := strings.TrimSpace(viper.GetString("oidc-issuer"))
	oidcJWKSURL := strings.TrimSpace(viper.GetString("oidc-jwks-url"))
	oidcClientID := strings.TrimSpace(viper.GetString("oidc-client-id"))
	oidcAudiences := splitList(viper.GetString("oidc-audiences"))
	oidcGroupsClaim := viper.GetString("oidc-groups-claim")
	oidcAgentClaim := viper.GetString("oidc-agent-claim")
	oidcCACert := strings.TrimSpace(viper.GetString("oidc-ca-cert"))
	jwksCacheFile := strings.TrimSpace(viper.GetString("jwks-cache-file"))
	policyFile := strings.TrimSpace(viper.GetString("policy-file"))
	bootstrapAdmins := sortedSet(hiveDaemon.BootstrapAdminSet([]string{viper.GetString("bootstrap-admin")}))
	policyPoll := viper.GetDuration("policy-poll-interval")
	mtlsAddr := strings.TrimSpace(viper.GetString("mtls-addr"))
	mtlsCert := strings.TrimSpace(viper.GetString("mtls-cert"))
	mtlsKey := strings.TrimSpace(viper.GetString("mtls-key"))
	mtlsClientCA := strings.TrimSpace(viper.GetString("mtls-client-ca"))
	metricsAddr := strings.TrimSpace(viper.GetString(config.MetricsListenAddrKey))
	mtlsSANSuffix := strings.TrimSpace(viper.GetString("mtls-san-suffix"))

	seedFile := strings.TrimSpace(viper.GetString("seed-file"))
	localMode, err := parseLocalMode(viper.GetString("local-mode"), seedFile, policyFile, bootstrapAdmins)
	if err != nil {
		return err
	}

	publicURL, err := hiveDaemon.ValidatePublicURL(viper.GetString("public-url"))
	if err != nil {
		return err
	}

	health := hiveDaemon.NewHealthService()

	// Database
	dsn := db
	if dsn == "" {
		dsn = filepath.Join(config.GlobalPaths.StateDir, "hive.db")
	}

	store, err := infra.Open(dsn)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer store.Close()

	// Seed legacy permission names (agent_permissions is deprecated and
	// non-authoritative now that a policy provider is always active).
	permNames := []string{
		"role:read", "role:write",
		"memory:read", "memory:write",
		"task:read", "task:write",
		"agent:read", "agent:manage", "agent:configure", "agent:wake", "agent:auto-switch", "profile:resolve", "catalog:report", "usage:read", "team:read", "team:manage", "team:memory:write", "directory:read",
		"device:use", "authz:check", "history:purge", "role:lock", "provisioning:delegate", "agent:worker-enroll", "project:lead:manage",
	}
	if err := store.SeedPermissions(context.Background(), permNames); err != nil {
		return fmt.Errorf("seed permissions: %w", err)
	}

	flowPeerPath := localseed.FlowPeerPath(dsn, config.GlobalPaths.StateDir)
	if localMode {
		if seedFile == "" {
			seedFile = localseed.DefaultPath
		}
		if err := localseed.Apply(context.Background(), store, seedFile, flowPeerPath); err != nil {
			return fmt.Errorf("local mode: %w", err)
		}
	}
	// Built-in roles run after the seed import and on every start, so a fort
	// upgrade also upgrades their prompts.
	if err := builtinroles.Ensure(context.Background(), store, builtinroles.All()); err != nil {
		return fmt.Errorf("built-in roles: %w", err)
	}
	local, err := store.GetLocalMode(context.Background())
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	// The seeded user's sub stays reserved without --local-mode, because the
	// rule that names it stays in the policy.
	var localHumanSub string
	var localWorkers *domain.LocalMode
	if local != nil {
		localHumanSub = local.HumanSub
		if localMode {
			localWorkers = local
			if oidcIssuer == "" {
				oidcIssuer = local.Issuer
			}
			if oidcJWKSURL == "" {
				oidcJWKSURL = local.JWKSURL
			}
			if oidcClientID == "" && len(oidcAudiences) == 0 {
				oidcAudiences = []string{local.Audience}
			}
		}
	}
	if oidcJWKSURL != "" && oidcIssuer == "" {
		return errors.New("--oidc-jwks-url requires --oidc-issuer")
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	defer rootCancel()

	// OIDC validator (optional)
	var oidcValidator hiveauth.Validator
	if oidcIssuer != "" {
		prov, err := hiveauth.NewOIDCProvider(rootCtx, hiveauth.OIDCConfig{
			Issuer:      oidcIssuer,
			JWKSURL:     oidcJWKSURL,
			ClientID:    oidcClientID,
			Audiences:   oidcAudiences,
			GroupsClaim: oidcGroupsClaim,
			AgentClaim:  oidcAgentClaim,
			CACertPath:  oidcCACert,
			CacheFile:   jwksCacheFile,
		})
		if err != nil {
			return fmt.Errorf("init oidc provider: %w", err)
		}
		defer prov.Close()
		oidcValidator = prov
	}

	// Authorization policy (Decision 0047): the DB-backed policy is the
	// default authority with default deny on REST and MCP. --policy-file is a
	// deprecated transitional override.
	var policyProvider policy.Provider
	var policyReloader *policy.Reloader
	var dbPolicy *policy.DBProvider
	if policyFile != "" {
		log.Warn("--policy-file is deprecated: import it with 'hive policy import' and restart without --policy-file; runtime policy edits are disabled while it is set", "path", policyFile)
		policyReloader, err = policy.NewReloader(rootCtx, policyFile, 100*time.Millisecond)
		if err != nil {
			return fmt.Errorf("load policy file: %w", err)
		}
		defer policyReloader.Close()
		policyReloader.OnChange(func() {
			if err := store.RecordPolicyChange(rootCtx); err != nil {
				log.Error("announce the changed policy file to watching services", "err", err)
			}
		})
		policyProvider = policyReloader
	} else {
		dbPolicy, err = policy.NewDBProvider(rootCtx, store, policyPoll)
		if err != nil {
			return fmt.Errorf("load db policy: %w", err)
		}
		defer dbPolicy.Close()
		policyProvider = dbPolicy
		if snap := dbPolicy.Snapshot(); snap != nil && len(snap.Rules) == 0 && len(bootstrapAdmins) == 0 {
			log.Warn("DB policy has no rules and no --bootstrap-admin is configured: every REST and MCP request will be denied; set --bootstrap-admin or run 'hive policy import --db <dsn>'")
		}
	}
	if len(bootstrapAdmins) > 0 {
		log.Info("bootstrap super-admins configured", "count", len(bootstrapAdmins))
	}

	var mtlsCfg *hiveauth.MTLSConfig
	if mtlsAddr != "" {
		if mtlsCert == "" || mtlsKey == "" || mtlsClientCA == "" {
			return errors.New("--mtls-addr requires --mtls-cert, --mtls-key, and --mtls-client-ca")
		}
		mtlsCfg = &hiveauth.MTLSConfig{
			Addr:         mtlsAddr,
			CertFile:     mtlsCert,
			KeyFile:      mtlsKey,
			ClientCAFile: mtlsClientCA,
			SANSuffix:    mtlsSANSuffix,
		}
	}

	// Provisioning
	maxRoleDepth := viper.GetInt("max-role-depth")
	provisioning := hiveDaemon.NewProvisioningService(store, health, maxRoleDepth)
	provisioning.SetMemoryShare(viper.GetFloat64("memory-budget-share"))

	var mtr *metrics.Metrics // nil: off
	if metricsAddr != "" {
		mtr = metrics.New(metrics.Config{Version: version, Source: store, HealthStatus: health.StatusCode})
		provisioning.SetMetrics(mtr)
	}

	sweeperInterval := viper.GetDuration("sweeper-interval")
	if sweeperInterval <= 0 {
		sweeperInterval = 30 * time.Second
	}

	// Boot-time check: role depth audit
	health.RegisterBootCheck("role_depth_audit", func(ctx context.Context) hiveDaemon.CheckResult {
		provisioning.AuditRoleDepths(ctx)
		return hiveDaemon.CheckResult{Severity: hiveDaemon.SeverityOK, Message: "role depth audit complete"}
	})

	// Periodic check: database connectivity
	health.RegisterPeriodicCheck("database", func(ctx context.Context) hiveDaemon.CheckResult {
		if err := store.Ping(ctx); err != nil {
			return hiveDaemon.CheckResult{Severity: hiveDaemon.SeverityError, Message: err.Error()}
		}
		return hiveDaemon.CheckResult{Severity: hiveDaemon.SeverityOK}
	})

	apiKeyValidator := hiveauth.NewAPIKeyValidator(store)

	runtimeImages := replace.NewRuntimeImageCatalog(store)
	if err := importRuntimeImages(rootCtx, runtimeImages); err != nil {
		return err
	}
	runtimeEnvs := replace.NewRuntimeEnvCatalog(store)
	if err := importRuntimeEnv(rootCtx, runtimeEnvs); err != nil {
		return err
	}
	if err := importKeeperSettings(rootCtx, store); err != nil {
		return err
	}
	authShare, err := nexusAuthShare()
	if err != nil {
		return err
	}
	provisioning.Profiles().SetAuthShare(authShare)
	replacements, err := newReplacements(rootCtx, store, provisioning.Profiles(), runtimeImages, runtimeEnvs)
	if err != nil {
		return err
	}
	wake, err := newWake(store, provisioning.Profiles(), replacements, localMode, flowPeerPath)
	if err != nil {
		return err
	}
	provisioning.SetWake(wake)
	holds, err := newHolds()
	if err != nil {
		return err
	}
	if holds != nil {
		// Reports only: a failing lookup never stops boot.
		health.RegisterPeriodicCheck(hiveDaemon.FlowHoldsCheckName, hiveDaemon.FlowHoldsCheck(holds))
	}
	// Set before either service runs.
	for _, svc := range []*replace.Service{replacements, wake} {
		if svc != nil {
			svc.Holds = holds
		}
	}
	rollouts := hiveDaemon.NewRollouts(store, provisioning.Profiles(), replacements, holds)
	if replacements != nil {
		replacements.OnRollBack(rollouts.RolledBack)
		replacements.OnFailed(mtr.ReplacementFailed)
	}

	privileged := splitList(viper.GetString("privileged-permissions"))
	if privileged == nil {
		privileged = []string{} // an explicit empty list keeps only Hive's own
	}
	bundleRules, err := policy.NewBundleRules(privileged)
	if err != nil {
		return fmt.Errorf("--privileged-permissions: %w", err)
	}

	limits, err := provisioningLimits()
	if err != nil {
		return err
	}
	drives, err := nexusDrives()
	if err != nil {
		return err
	}

	enrollment, nodeCA, err := newEnrollment(store, localMode, config.GlobalPaths.StateDir, mtlsSANSuffix)
	if err != nil {
		return err
	}
	if mtlsCfg != nil {
		mtlsCfg.NodeCAPEM = nodeCA
	}

	mainSrv, mtlsSrv, err := hiveDaemon.NewServers(hiveDaemon.ServerConfig{
		Bind:               bind,
		Port:               port,
		Version:            version,
		OIDCValidator:      oidcValidator,
		APIKeyValidator:    apiKeyValidator,
		MTLSConfig:         mtlsCfg,
		Policy:             policyProvider,
		BootstrapAdmins:    bootstrapAdmins,
		BundleRules:        bundleRules,
		BundlesMaxAge:      viper.GetDuration("bundles-max-age"),
		LocalHumanSub:      localHumanSub,
		LocalWorkers:       localWorkers,
		Health:             health,
		Store:              store,
		Provisioning:       provisioning,
		UIAssets:           web.Assets(),
		Replacements:       replacements,
		RuntimeImages:      runtimeImages,
		RuntimeEnv:         runtimeEnvs,
		Wake:               wake,
		Rollouts:           rollouts,
		Metrics:            mtr,
		PublicURL:          publicURL,
		OIDCIssuer:         oidcIssuer,
		Drives:             drives,
		ProvisioningLimits: limits,
		Enrollment:         enrollment,
	})
	if err != nil {
		return err
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)

	errCh := make(chan error, 3)
	go func() {
		if err := hiveDaemon.ListenAndServe(mainSrv); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	if mtlsSrv != nil {
		go func() {
			if err := hiveDaemon.ListenAndServe(mtlsSrv); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	var metricsSrv *http.Server
	if mtr != nil {
		metricsSrv = hiveDaemon.NewMetricsServer(metricsAddr, mtr)
		go func() {
			log.Info("metrics listener starting", "addr", metricsAddr)
			if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("metrics listener: %w", err)
			}
		}()
	}

	// Start periodic health checks and lease sweeper
	go health.StartPeriodic(rootCtx, 30*time.Second)
	sweeper := hiveDaemon.NewSweeperService(store)
	sweeper.SetMetrics(mtr)
	go sweeper.Start(rootCtx, sweeperInterval)
	enrollmentDone := make(chan struct{})
	go func() {
		defer close(enrollmentDone)
		enrollment.Run(rootCtx)
	}()
	defer func() {
		rootCancel()
		<-enrollmentDone
	}()
	rolloutsDone := make(chan struct{})
	go func() {
		defer close(rolloutsDone)
		rollouts.Run(rootCtx)
	}()
	defer func() {
		rootCancel()
		<-rolloutsDone
	}()
	if replacements != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			replacements.Run(rootCtx)
		}()
		// Let the worker stop before the store closes. It resumes on restart.
		defer func() {
			rootCancel()
			<-done
		}()
	}

	for {
		select {
		case sig := <-sigCh:
			if sig == syscall.SIGHUP {
				var reloadErr error
				switch {
				case policyReloader != nil:
					reloadErr = policyReloader.Reload()
				case dbPolicy != nil:
					reloadErr = dbPolicy.Refresh(rootCtx)
				}
				if reloadErr != nil {
					log.Warn("SIGHUP policy reload failed; keeping previous policy", "err", reloadErr)
				} else {
					log.Info("SIGHUP policy reload complete")
				}
				continue
			}
			log.Info("received signal, shutting down", "signal", sig)
			goto shutdown
		case err := <-errCh:
			return fmt.Errorf("server error: %w", err)
		}
	}

shutdown:
	rootCancel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := mainSrv.Shutdown(ctx); err != nil {
		log.Error("http shutdown", "err", err)
	}
	if mtlsSrv != nil {
		if err := mtlsSrv.Shutdown(ctx); err != nil {
			log.Error("mtls http shutdown", "err", err)
		}
	}
	if metricsSrv != nil {
		if err := metricsSrv.Shutdown(ctx); err != nil {
			log.Error("metrics http shutdown", "err", err)
		}
	}

	return nil
}

// parseLocalMode refuses an unclear value and options that contradict each
// other, because the daemon would start without what local mode guarantees.
func parseLocalMode(raw, seedFile, policyFile string, bootstrapAdmins []string) (bool, error) {
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return false, errors.New("--local-mode must be true or false")
	}
	switch {
	case !enabled && seedFile != "":
		return false, errors.New("--seed-file requires --local-mode")
	case enabled && policyFile != "":
		return false, errors.New("--local-mode cannot be combined with --policy-file, which would override the seeded policy")
	case enabled && len(bootstrapAdmins) > 0:
		return false, errors.New("--local-mode cannot be combined with --bootstrap-admin, which would override the seeded policy")
	}
	return enabled, nil
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func sortedSet(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
