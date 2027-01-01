// SPDX-License-Identifier: Apache-2.0

// Package boot has the startup steps that the standalone daemon (cmd/daemon)
// and the embedded module (pkg/embed) share. It reads no flags, environment or
// global configuration.
package boot

import (
	"context"
	"errors"
	"fmt"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/builtinroles"
	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/localseed"
)

// legacyPermissions are the permission names of agent_permissions, which is
// deprecated and non-authoritative now that a policy provider is always active.
var legacyPermissions = []string{
	"role:read", "role:write",
	"memory:read", "memory:write",
	"task:read", "task:write",
	"agent:read", "agent:manage", "agent:configure", "agent:wake", "agent:auto-switch", "profile:resolve", "catalog:report", "usage:read", "team:read", "team:manage", "team:memory:write", "directory:read",
	"device:use", "authz:check", "history:purge", "role:lock", "provisioning:delegate", "agent:worker-enroll", "project:lead:manage",
}

// SeedOptions configures Seed.
type SeedOptions struct {
	LocalMode bool
	// SeedFile is the seed of local mode; empty is localseed.DefaultPath.
	SeedFile string
	// FlowPeerPath is where the seed import saves Flow's runtime settings.
	FlowPeerPath string
}

// Seed brings the contents of a migrated database up to date: permission
// names, the seed of local mode and the built-in roles. It returns what an
// earlier or this start in local mode recorded, nil if there was none.
func Seed(ctx context.Context, store domain.Store, opts SeedOptions) (*domain.LocalMode, error) {
	if err := store.SeedPermissions(ctx, legacyPermissions); err != nil {
		return nil, fmt.Errorf("seed permissions: %w", err)
	}
	if opts.LocalMode {
		seedFile := opts.SeedFile
		if seedFile == "" {
			seedFile = localseed.DefaultPath
		}
		if err := localseed.Apply(ctx, store, seedFile, opts.FlowPeerPath); err != nil {
			return nil, fmt.Errorf("local mode: %w", err)
		}
	}
	// Built-in roles run after the seed import and on every start, so a fort
	// upgrade also upgrades their prompts.
	if err := builtinroles.Ensure(ctx, store, builtinroles.All()); err != nil {
		return nil, fmt.Errorf("built-in roles: %w", err)
	}
	local, err := store.GetLocalMode(ctx)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	return local, nil
}

// LocalOIDC fills the OIDC settings that cfg leaves empty with those of the
// seed of local mode.
func LocalOIDC(cfg *hiveauth.OIDCConfig, local *domain.LocalMode) {
	if cfg.Issuer == "" {
		cfg.Issuer = local.Issuer
	}
	if cfg.JWKSURL == "" {
		cfg.JWKSURL = local.JWKSURL
	}
	if cfg.ClientID == "" && len(cfg.Audiences) == 0 {
		cfg.Audiences = []string{local.Audience}
	}
}

// RegisterChecks registers the health checks of every Hive.
func RegisterChecks(health *daemon.HealthService, store domain.Store, provisioning *daemon.ProvisioningService) {
	// Boot-time check: role depth audit
	health.RegisterBootCheck("role_depth_audit", func(ctx context.Context) daemon.CheckResult {
		provisioning.AuditRoleDepths(ctx)
		return daemon.CheckResult{Severity: daemon.SeverityOK, Message: "role depth audit complete"}
	})
	// Periodic check: database connectivity
	health.RegisterPeriodicCheck("database", func(ctx context.Context) daemon.CheckResult {
		if err := store.Ping(ctx); err != nil {
			return daemon.CheckResult{Severity: daemon.SeverityError, Message: err.Error()}
		}
		return daemon.CheckResult{Severity: daemon.SeverityOK}
	})
}
