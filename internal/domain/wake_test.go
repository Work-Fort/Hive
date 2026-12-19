// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func validWakeSpec() *AgentWakeSpec {
	return &AgentWakeSpec{AgentID: "dev", NodeURL: "https://node-1:8377/", Cores: 2, MemoryGiB: 4, Tags: []string{"agent", " agent", ""},
		Env: map[string]string{"LOG_LEVEL": "secret-ish-value"}}
}

func TestAgentWakeSpecNormalize(t *testing.T) {
	s := validWakeSpec()
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if s.NodeURL != "https://node-1:8377" || s.StoppedTTLSec != DefaultWakeStoppedTTLSec || !slices.Equal(s.Tags, []string{"agent"}) {
		t.Errorf("spec = %+v", s)
	}
	if s.Name("dev") != "dev" {
		t.Errorf("name = %q", s.Name("dev"))
	}

	// node_url is optional: only the Nexus backend needs it.
	local := validWakeSpec()
	local.NodeURL = "  "
	if err := local.Normalize(); err != nil || local.NodeURL != "" {
		t.Errorf("spec without node_url: %v, %q", err, local.NodeURL)
	}

	for name, change := range map[string]func(*AgentWakeSpec){
		"bad scheme":    func(s *AgentWakeSpec) { s.NodeURL = "ftp://node" },
		"credentials":   func(s *AgentWakeSpec) { s.NodeURL = "https://u:p@node" },
		"no cores":      func(s *AgentWakeSpec) { s.Cores = 0 },
		"no memory":     func(s *AgentWakeSpec) { s.MemoryGiB = -1 },
		"no agent tag":  func(s *AgentWakeSpec) { s.Tags = []string{"dev"} },
		"do-not-reap":   func(s *AgentWakeSpec) { s.Tags = []string{"agent", "do-not-reap"} },
		"bad env key":   func(s *AgentWakeSpec) { s.Env = map[string]string{"A=B": "secret-ish-value"} },
		"reserved env":  func(s *AgentWakeSpec) { s.Env = map[string]string{"adjutant_agent_name": "secret-ish-value"} },
		"bad restart":   func(s *AgentWakeSpec) { s.RestartPolicy = "sometimes" },
		"negative ttl":  func(s *AgentWakeSpec) { s.StoppedTTLSec = -1 },
		"same drives":   func(s *AgentWakeSpec) { s.StateDrive, s.SecretsDrive = "d", "d" },
		"bad drive":     func(s *AgentWakeSpec) { s.StateDrive = "../x" },
		"bad root size": func(s *AgentWakeSpec) { s.RootSize = "big" },
		"bad share":     func(s *AgentWakeSpec) { s.Shares = []string{"a b"} },
		"negative idle": func(s *AgentWakeSpec) { s.MaxIdleMinutes = -5 },
	} {
		s := validWakeSpec()
		change(s)
		err := s.Normalize()
		if !errors.Is(err, ErrInvalidWakeSpec) {
			t.Errorf("%s: err = %v", name, err)
		} else if strings.Contains(err.Error(), "secret-ish-value") {
			t.Errorf("%s: error echoes an env value: %v", name, err)
		}
	}
}
