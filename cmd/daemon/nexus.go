// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/log"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/replace"
)

var nexusKeys = []string{
	"nexus-url", "nexus-client-cert", "nexus-client-key", "nexus-ca-cert", "nexus-token-file", "nexus-auth-share", "runtime-images", "runtime-env",
}

func addNexusFlags(flags *pflag.FlagSet) {
	flags.String("nexus-url", "", "Nexus base URL; enables graceful agent replacement and switching agents off and on")
	flags.String("nexus-client-cert", "", "Path to Hive's client certificate PEM for Nexus mTLS")
	flags.String("nexus-client-key", "", "Path to Hive's client private key PEM for Nexus mTLS")
	flags.String("nexus-ca-cert", "", "Path to CA bundle PEM for verifying Nexus")
	flags.String("nexus-token-file", "", "Path to a file with Hive's Bearer token for Nexus")
	flags.String("nexus-auth-share", "", "Nexus share whose folders are the accounts' shared logins, e.g. workfort-auth; lets Hive attach <share>/<credential_ref> when an agent switches account (empty: never change a VM's shares)")
	flags.String("runtime-images", "", `Deprecated: imported into the database once, while it lists no runtime images, then ignored; use hive runtime-images set|delete. JSON object of runtime to variant to image, e.g. {"adjutant-acp":{"sharkfin":"localhost/adjutant-acp-sharkfin:v1"}}`)
	flags.String("runtime-env", "", `JSON object of runtime to the VM environment variables it needs, e.g. {"adjutant-acp":{"KEY":"value"}}`)
}

// runtimeImages reads runtime-images: a JSON string, or a map in the config file.
func runtimeImages() (replace.Images, error) {
	v := viper.Get("runtime-images")
	raw, ok := v.(string)
	if !ok {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, errors.New("runtime-images must map a runtime to an object of variant to image")
		}
		raw = string(b)
	}
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var m map[string]map[string]string
	if json.Unmarshal([]byte(raw), &m) != nil {
		return nil, errors.New("runtime-images must map a runtime to an object of variant to image")
	}
	images, err := replace.NewImages(m)
	if err != nil {
		return nil, fmt.Errorf("runtime-images: %w", err)
	}
	return images, nil
}

// importRuntimeImages imports the deprecated --runtime-images flag into the
// database once: while the database lists no runtime images. Afterwards the
// flag is ignored.
func importRuntimeImages(ctx context.Context, catalog *replace.RuntimeImageCatalog) error {
	images, err := runtimeImages()
	if err != nil {
		return err
	}
	if len(images) == 0 {
		return nil
	}
	imported, err := catalog.Import(ctx, images)
	if err != nil {
		return fmt.Errorf("import --runtime-images: %w", err)
	}
	if imported {
		log.Warn("imported --runtime-images into the database; the flag is now ignored and can be removed (change runtime images with hive runtime-images set|delete)", "runtimes", len(images))
		return nil
	}
	log.Warn("--runtime-images is ignored: the database already lists the runtime images (change them with hive runtime-images set|delete); remove the flag")
	return nil
}

// runtimeEnv reads runtime-env. It is always a JSON string, because the config
// file reader lowercases map keys. Errors never quote the values.
func runtimeEnv() (map[string]map[string]string, error) {
	raw := strings.TrimSpace(viper.GetString("runtime-env"))
	if raw == "" {
		return nil, nil
	}
	var env map[string]map[string]string
	if json.Unmarshal([]byte(raw), &env) != nil {
		return nil, errors.New("runtime-env must be a JSON object of runtime to an object of string values")
	}
	for runtime, vars := range env {
		for k := range vars {
			if k == "" || strings.ContainsAny(k, "=\x00") {
				return nil, fmt.Errorf("runtime-env: invalid variable name %q for runtime %q", k, runtime)
			}
			if strings.EqualFold(k, replace.AgentNameEnv) {
				return nil, fmt.Errorf("runtime-env: %s must not be set (runtime %q): it identifies the agent of each VM", replace.AgentNameEnv, runtime)
			}
		}
	}
	return env, nil
}

// nexusAuthShare reads nexus-auth-share.
func nexusAuthShare() (string, error) {
	share := strings.TrimSpace(viper.GetString("nexus-auth-share"))
	if err := domain.ValidateAuthShare(share); err != nil {
		return "", fmt.Errorf("nexus-auth-share %w", err)
	}
	return share, nil
}

// newNexusClient returns the client of --nexus-url, nil without one.
func newNexusClient() (*nexus.Client, error) {
	url := strings.TrimSpace(viper.GetString("nexus-url"))
	if url == "" {
		return nil, nil
	}
	client, err := nexus.New(nexus.Config{
		URL:        url,
		ClientCert: strings.TrimSpace(viper.GetString("nexus-client-cert")),
		ClientKey:  strings.TrimSpace(viper.GetString("nexus-client-key")),
		CACert:     strings.TrimSpace(viper.GetString("nexus-ca-cert")),
		TokenFile:  strings.TrimSpace(viper.GetString("nexus-token-file")),
	})
	if err != nil {
		return nil, fmt.Errorf("init nexus client: %w", err)
	}
	return client, nil
}

// newReplacements builds the replacement service, or returns nil without a
// nexus-url. Profile changes with apply_immediately then only raise
// restart_requested_revision.
func newReplacements(ctx context.Context, store domain.Store, profiles *hiveDaemon.ProfileService, catalog *replace.RuntimeImageCatalog) (*replace.Service, error) {
	if strings.TrimSpace(viper.GetString("nexus-url")) == "" {
		if open, err := store.ListOpenReplacements(ctx); err == nil && len(open) > 0 {
			log.Warn("agent replacements are unfinished, but no --nexus-url is configured; their VMs may be stopped", "count", len(open))
		}
		if ids, err := store.ListSwitchingAgents(ctx); err == nil && len(ids) > 0 {
			log.Warn("agents are being switched on or off, but no --nexus-url is configured; their VMs may be stopped", "count", len(ids))
		}
		return nil, nil
	}
	client, err := newNexusClient()
	if err != nil {
		return nil, err
	}
	env, err := runtimeEnv()
	if err != nil {
		return nil, err
	}
	authShare, err := nexusAuthShare()
	if err != nil {
		return nil, err
	}
	svc := replace.New(replace.Config{
		Store: store, VMs: client, Resolve: profiles.Resolve, Compute: profiles.Compute, RestoreProfile: profiles.RestoreAgentProfile,
		Catalog: catalog, Env: env,
		Node: func(nodeURL string) (replace.WakeVMs, error) {
			node, err := client.ForNode(nodeURL)
			if err != nil {
				return nil, err
			}
			return node, nil
		},
		CredentialSource: hiveDaemon.CredentialSourceFromInventory(store),
		AuthShare:        authShare,
		NewID:            func() string { return hiveDaemon.NewID("rp") },
		Timing:           replace.DefaultTiming(),
	})
	profiles.OnRestart(hiveDaemon.ReplaceOnRestart(store, svc))
	// svc.Holds is set later, before anything runs.
	profiles.OnRestartHold(svc.RestartHoldSkip)
	profiles.OnPreflight(func(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error {
		return svc.PreflightCredential(ctx, agent, prof)
	})
	profiles.OnStagingWarning(svc.StagingWarning)
	profiles.OnObserveApplied(svc.ObserveApplied)
	return svc, nil
}
