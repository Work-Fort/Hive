// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/charmbracelet/log"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flowruntime"
	"github.com/Work-Fort/Hive/internal/localseed"
	"github.com/Work-Fort/Hive/internal/replace"
)

// Wake backends: the agent runtime that wakes persistent agents.
const (
	wakeBackendNexus = "nexus"
	wakeBackendFlow  = "flow"
)

var wakeKeys = []string{
	"wake-backend", "flow-runtime-url", "flow-runtime-client-cert", "flow-runtime-client-key", "flow-runtime-ca-cert",
	"flow-runtime-token-file",
}

func addWakeFlags(flags *pflag.FlagSet) {
	flags.String("wake-backend", "", "Agent runtime that wakes persistent agents: nexus or flow (default flow with --local-mode, else nexus)")
	flags.String("flow-runtime-url", "", "Flow base URL for its local agent runtime; required with --wake-backend flow, unless the --local-mode seed named it")
	flags.String("flow-runtime-client-cert", "", "Path to Hive's client certificate PEM for Flow mTLS")
	flags.String("flow-runtime-client-key", "", "Path to Hive's client private key PEM for Flow mTLS")
	flags.String("flow-runtime-ca-cert", "", "Path to CA bundle PEM for verifying Flow")
	flags.String("flow-runtime-token-file", "", "Path to a file with Hive's Bearer token for Flow")
}

// wakeBackend returns the configured wake backend: --wake-backend, else flow
// in local mode and nexus otherwise. explicit reports whether
// --wake-backend chose it.
func wakeBackend(localMode bool) (backend string, explicit bool, err error) {
	switch b := strings.ToLower(strings.TrimSpace(viper.GetString("wake-backend"))); b {
	case "":
		if localMode {
			return wakeBackendFlow, false, nil
		}
		return wakeBackendNexus, false, nil
	case wakeBackendNexus, wakeBackendFlow:
		return b, true, nil
	default:
		return "", false, fmt.Errorf("--wake-backend must be %s or %s, not %q", wakeBackendNexus, wakeBackendFlow, b)
	}
}

// newWake returns the service that wakes persistent agents. With the nexus
// backend that is the replacement service (nil without --nexus-url); with
// the flow backend a service that wakes agents through Flow's local agent
// runtime, and restarts them through it when a profile change asks for that.
//
// --flow-runtime-url says where that is, or else, in local mode, the file
// that the seed import saved at flowPeerPath. --wake-backend flow requires one
// of them; when only --local-mode chose flow, Hive starts without (so that
// existing local forts keep starting) and answers every wake with
// runtime_unavailable. It does the same if the saved file is unusable.
func newWake(store domain.Store, profiles *hiveDaemon.ProfileService, replacements *replace.Service, localMode bool, flowPeerPath string) (*replace.Service, error) {
	backend, explicit, err := wakeBackend(localMode)
	if err != nil {
		return nil, err
	}
	if backend == wakeBackendNexus {
		return replacements, nil
	}
	unavailable := replace.New(replace.Config{Store: store, Runtime: replace.FlowRuntime{}, Timing: replace.DefaultTiming()})
	cfg := flowruntime.Config{
		URL:        strings.TrimSpace(viper.GetString("flow-runtime-url")),
		ClientCert: strings.TrimSpace(viper.GetString("flow-runtime-client-cert")),
		ClientKey:  strings.TrimSpace(viper.GetString("flow-runtime-client-key")),
		CACert:     strings.TrimSpace(viper.GetString("flow-runtime-ca-cert")),
		TokenFile:  strings.TrimSpace(viper.GetString("flow-runtime-token-file")),
	}
	if cfg.URL == "" && localMode {
		peer, err := localseed.LoadFlowPeer(flowPeerPath)
		switch {
		case err == nil:
			// The saved key goes only to the saved URL, and credentials from
			// flags replace it.
			cfg.URL = peer.BaseURL
			if cfg.ClientCert == "" && cfg.ClientKey == "" && cfg.TokenFile == "" {
				cfg.Token = peer.Key
			}
		case !errors.Is(err, fs.ErrNotExist):
			log.Warn("the Flow runtime settings saved from the seed are unusable; every wake answers runtime_unavailable", "path", flowPeerPath, "err", err)
			return unavailable, nil
		}
	}
	if cfg.URL == "" && explicit {
		return nil, errors.New("--wake-backend flow requires --flow-runtime-url (HIVE_FLOW_RUNTIME_URL)")
	}
	if cfg.URL == "" {
		log.Warn("local mode wakes persistent agents through Flow's local agent runtime, but neither --flow-runtime-url (HIVE_FLOW_RUNTIME_URL) nor the imported seed names it; every wake answers runtime_unavailable")
		return unavailable, nil
	}
	client, err := flowruntime.New(cfg)
	if err != nil {
		return nil, fmt.Errorf("init flow runtime client: %w", err)
	}
	log.Info("persistent agents wake and restart through Flow's local agent runtime")
	svc := replace.New(replace.Config{
		Store: store, Runtime: replace.FlowRuntime{Client: client}, Timing: replace.DefaultTiming(),
	})
	if profiles != nil {
		// svc.Holds is set later, before anything runs.
		profiles.OnFlowRestart(hiveDaemon.RestartThroughFlow(svc), svc.RestartHoldSkip)
	}
	return svc, nil
}
