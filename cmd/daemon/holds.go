// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/log"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/Work-Fort/Hive/internal/infra/flow"
	"github.com/Work-Fort/Hive/internal/replace"
)

var holdKeys = []string{"flow-url"}

func addHoldFlags(flags *pflag.FlagSet) {
	flags.String("flow-url", "", "Flow base URL for hold lookups before Hive wakes, starts or replaces an agent's VM, and for the leases of worker attempts (empty: no hold checks and no worker enrollment)")
}

// newHolds returns the Flow hold lookup, or nil without --flow-url. It
// authenticates with Hive's existing outbound identity for Flow
// (--flow-runtime-client-cert/-key/-ca-cert or --flow-runtime-token-file),
// else the one for Nexus (--nexus-client-cert/-key/-ca-cert or
// --nexus-token-file).
func newHolds() (replace.Holds, error) {
	cfg := flowConfig()
	if cfg.URL == "" {
		log.Warn("no --flow-url (HIVE_FLOW_URL) is configured: Hive wakes, starts and replaces agents without checking Flow holds")
		return nil, nil
	}
	client, err := flow.NewHoldClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("init flow hold client: %w", err)
	}
	log.Info("Hive checks Flow holds before it wakes, starts or replaces an agent's VM")
	return client, nil
}

// flowConfig is how Hive reaches Flow's API; its URL is empty without
// --flow-url.
func flowConfig() flow.HoldConfig {
	cfg := flow.HoldConfig{URL: strings.TrimSpace(viper.GetString("flow-url"))}
	identity := func(prefix string) bool {
		cfg.ClientCert = strings.TrimSpace(viper.GetString(prefix + "-client-cert"))
		cfg.ClientKey = strings.TrimSpace(viper.GetString(prefix + "-client-key"))
		cfg.CACert = strings.TrimSpace(viper.GetString(prefix + "-ca-cert"))
		cfg.TokenFile = strings.TrimSpace(viper.GetString(prefix + "-token-file"))
		return cfg.ClientCert != "" || cfg.ClientKey != "" || cfg.CACert != "" || cfg.TokenFile != ""
	}
	if !identity("flow-runtime") {
		identity("nexus")
	}
	return cfg
}
