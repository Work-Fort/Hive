// SPDX-License-Identifier: Apache-2.0
package boot

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flowruntime"
	"github.com/Work-Fort/Hive/internal/localseed"
	"github.com/Work-Fort/Hive/internal/replace"
)

// FlowWake returns the service that wakes persistent agents through Flow's
// local agent runtime, and restarts them through it when a profile change asks
// for that.
//
// cfg says where that is, or else, in local mode, the file that the seed import
// saved at flowPeerPath. With required, one of them must; otherwise every wake
// answers runtime_unavailable, as it does if the saved file is unusable.
func FlowWake(store domain.Store, profiles *daemon.ProfileService, cfg flowruntime.Config, localMode, required bool, flowPeerPath string) (*replace.Service, error) {
	unavailable := replace.New(replace.Config{Store: store, Runtime: replace.FlowRuntime{}, Timing: replace.DefaultTiming()})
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
	if cfg.URL == "" && required {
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
		profiles.OnFlowRestart(daemon.RestartThroughFlow(svc), svc.RestartHoldSkip)
	}
	return svc, nil
}
