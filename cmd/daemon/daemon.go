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
	flags.String("policy-file", "", "Path to HuJSON authorization policy file")

	// Dedicated mTLS listener flags
	flags.String("mtls-addr", "", "Dedicated mTLS listen address (e.g. :17443)")
	flags.String("mtls-cert", "", "Path to server TLS certificate PEM for mTLS listener")
	flags.String("mtls-key", "", "Path to server TLS private key PEM for mTLS listener")
	flags.String("mtls-client-ca", "", "Path to client CA bundle PEM for mTLS listener")
	flags.String("mtls-san-suffix", "", "Expected DNS SAN suffix on agent/service client certs")

	bindKeys := []string{
		"bind", "port", "db", "sweeper-interval",
		"oidc-issuer", "oidc-client-id", "oidc-audiences", "oidc-groups-claim", "oidc-ca-cert", "jwks-cache-file",
		"policy-file",
		"mtls-addr", "mtls-cert", "mtls-key", "mtls-client-ca", "mtls-san-suffix",
	}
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

	// Seed permissions (used by DB RBAC fallback when --policy-file is unset).
	permNames := []string{
		"role:read", "role:write",
		"memory:read", "memory:write",
		"task:read", "task:write",
		"agent:manage", "team:manage",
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

	// HuJSON policy reloader (optional; when set, policy is the sole authz authority)
	var policyReloader *policy.Reloader
	if policyFile != "" {
		policyReloader, err = policy.NewReloader(rootCtx, policyFile, 100*time.Millisecond)
		if err != nil {
			return fmt.Errorf("load policy file: %w", err)
		}
		defer policyReloader.Close()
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

	mainSrv, mtlsSrv, err := hiveDaemon.NewServers(hiveDaemon.ServerConfig{
		Bind:            bind,
		Port:            port,
		Version:         version,
		OIDCValidator:   oidcValidator,
		APIKeyValidator: apiKeyValidator,
		MTLSConfig:      mtlsCfg,
		Policy:          policyReloader,
		Health:          health,
		Store:           store,
		Provisioning:    provisioning,
		UIAssets:        web.Assets(),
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

	for {
		select {
		case sig := <-sigCh:
			if sig == syscall.SIGHUP {
				if policyReloader != nil {
					if err := policyReloader.Reload(); err != nil {
						log.Warn("SIGHUP policy reload failed; keeping previous policy", "err", err)
					} else {
						log.Info("SIGHUP policy reload complete")
					}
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
