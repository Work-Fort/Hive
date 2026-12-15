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
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/log"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/config"
	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/infra"
	"github.com/Work-Fort/Hive/internal/policy"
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
	flags.String("oidc-client-id", "", "Primary OIDC audience / client ID")
	flags.String("oidc-audiences", "", "Comma-separated extra allowed OIDC audiences")
	flags.String("oidc-groups-claim", "groups", "OIDC JWT claim name for groups")
	flags.String("oidc-ca-cert", "", "Path to PEM CA bundle for OIDC discovery/JWKS requests")
	flags.String("jwks-cache-file", "", "Path to disk-cached OIDC discovery & JWKS file")

	// Policy flags
	flags.String("policy-file", "", "DEPRECATED: path to HuJSON policy file (transitional; the DB-backed policy is used when unset)")
	flags.String("bootstrap-admin", "", "Comma-separated immutable super-admin principals (env HIVE_BOOTSTRAP_ADMIN)")
	flags.Duration("policy-poll-interval", policy.DefaultDBPollInterval, "How often to check the DB policy revision for out-of-band changes")

	// Dedicated mTLS listener flags
	flags.String("mtls-addr", "", "Dedicated mTLS listen address (e.g. :17443)")
	flags.String("mtls-cert", "", "Path to server TLS certificate PEM for mTLS listener")
	flags.String("mtls-key", "", "Path to server TLS private key PEM for mTLS listener")
	flags.String("mtls-client-ca", "", "Path to client CA bundle PEM for mTLS listener")
	flags.String("mtls-san-suffix", "", "Expected DNS SAN suffix on agent/service client certs")

	addNexusFlags(flags)

	bindKeys := append([]string{
		"bind", "port", "db", "sweeper-interval",
		"oidc-issuer", "oidc-client-id", "oidc-audiences", "oidc-groups-claim", "oidc-ca-cert", "jwks-cache-file",
		"policy-file", "bootstrap-admin", "policy-poll-interval",
		"mtls-addr", "mtls-cert", "mtls-key", "mtls-client-ca", "mtls-san-suffix",
	}, nexusKeys...)
	for _, k := range bindKeys {
		viper.BindPFlag(k, flags.Lookup(k)) //nolint:errcheck
	}

	return cmd
}

func run(version string) error {
	bind := viper.GetString("bind")
	port := viper.GetInt("port")
	db := viper.GetString("db")
	oidcIssuer := strings.TrimSpace(viper.GetString("oidc-issuer"))
	oidcClientID := strings.TrimSpace(viper.GetString("oidc-client-id"))
	oidcAudiencesRaw := viper.GetString("oidc-audiences")
	oidcGroupsClaim := viper.GetString("oidc-groups-claim")
	oidcCACert := strings.TrimSpace(viper.GetString("oidc-ca-cert"))
	jwksCacheFile := strings.TrimSpace(viper.GetString("jwks-cache-file"))
	policyFile := strings.TrimSpace(viper.GetString("policy-file"))
	bootstrapAdmins := sortedSet(hiveDaemon.BootstrapAdminSet([]string{viper.GetString("bootstrap-admin")}))
	policyPoll := viper.GetDuration("policy-poll-interval")
	mtlsAddr := strings.TrimSpace(viper.GetString("mtls-addr"))
	mtlsCert := strings.TrimSpace(viper.GetString("mtls-cert"))
	mtlsKey := strings.TrimSpace(viper.GetString("mtls-key"))
	mtlsClientCA := strings.TrimSpace(viper.GetString("mtls-client-ca"))
	mtlsSANSuffix := strings.TrimSpace(viper.GetString("mtls-san-suffix"))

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
		"agent:read", "agent:manage", "agent:configure", "team:read", "team:manage", "team:memory:write",
	}
	if err := store.SeedPermissions(context.Background(), permNames); err != nil {
		return fmt.Errorf("seed permissions: %w", err)
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())
	defer rootCancel()

	// OIDC validator (optional)
	var oidcValidator hiveauth.Validator
	if oidcIssuer != "" {
		var audiences []string
		for _, part := range strings.Split(oidcAudiencesRaw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				audiences = append(audiences, p)
			}
		}
		prov, err := hiveauth.NewOIDCProvider(rootCtx, hiveauth.OIDCConfig{
			Issuer:      oidcIssuer,
			ClientID:    oidcClientID,
			Audiences:   audiences,
			GroupsClaim: oidcGroupsClaim,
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

	replacements, err := newReplacements(rootCtx, store, provisioning.Profiles())
	if err != nil {
		return err
	}

	mainSrv, mtlsSrv, err := hiveDaemon.NewServers(hiveDaemon.ServerConfig{
		Bind:            bind,
		Port:            port,
		Version:         version,
		OIDCValidator:   oidcValidator,
		APIKeyValidator: apiKeyValidator,
		MTLSConfig:      mtlsCfg,
		Policy:          policyProvider,
		BootstrapAdmins: bootstrapAdmins,
		Health:          health,
		Store:           store,
		Provisioning:    provisioning,
		UIAssets:        web.Assets(),
		Replacements:    replacements,
	})
	if err != nil {
		return err
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)

	errCh := make(chan error, 2)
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

	// Start periodic health checks and lease sweeper
	go health.StartPeriodic(rootCtx, 30*time.Second)
	sweeper := hiveDaemon.NewSweeperService(store)
	go sweeper.Start(rootCtx, sweeperInterval)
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

	return nil
}

func sortedSet(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
