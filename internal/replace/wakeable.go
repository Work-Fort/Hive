// SPDX-License-Identifier: Apache-2.0
package replace

import "github.com/Work-Fort/Hive/internal/domain"

// Wake blockers: why POST /v1/agents/{id}/wake could not bring an agent back
// after its VM stops. Provisioning reports one as wake_blocker, so that an
// agent's runner sleeps only when Hive can wake it again (#workfort#3173).
const (
	// WakeBlockerSwitchedOff: the agent is switched off or being switched.
	WakeBlockerSwitchedOff = "switched_off"
	// WakeBlockerNoWakeSpec: the agent has no wake spec.
	WakeBlockerNoWakeSpec = "no_wake_spec"
	// WakeBlockerNoNodeURL: with the nexus backend, the spec has no node_url.
	WakeBlockerNoNodeURL = "no_node_url"
	// WakeBlockerBackendUnconfigured: the wake backend cannot be reached at
	// all: Hive has no --nexus-url (nexus) or no Flow runtime URL (flow).
	WakeBlockerBackendUnconfigured = "backend_unconfigured"
	// WakeBlockerSpecNotWakeable: the spec cannot be used, e.g. it names the
	// bare login-folder parent share, or (nexus) it has no state drive.
	WakeBlockerSpecNotWakeable = "spec_not_wakeable"
)

// specBlocker is implemented by agent runtimes that can tell beforehand
// whether a wake from spec could reach them. spec is never nil.
type specBlocker interface {
	specBlocker(s *Service, spec *domain.AgentWakeSpec) string
}

// switchBlocker returns WakeBlockerSwitchedOff unless the agent is switched
// on and settled. Wake answers disabled or locked for the same states.
func switchBlocker(agent *domain.Agent) string {
	if !agent.Switch.Enabled || !agent.Switch.Step.Settled() {
		return WakeBlockerSwitchedOff
	}
	return ""
}

// runtimeBlocker returns why the agent runtime could not start an agent from
// spec, or "". Wake runs the same checks (see nexusRuntime.Start,
// FlowRuntime.Start and recreate), so the two cannot drift.
func (s *Service) runtimeBlocker(spec *domain.AgentWakeSpec) string {
	if b, ok := s.agentRuntime().(specBlocker); ok {
		if blocker := b.specBlocker(s, spec); blocker != "" {
			return blocker
		}
	}
	if s.CheckWakeShares(spec) != nil {
		return WakeBlockerSpecNotWakeable
	}
	return ""
}

func (nexusRuntime) specBlocker(s *Service, spec *domain.AgentWakeSpec) string {
	switch {
	case spec.NodeURL == "":
		return WakeBlockerNoNodeURL
	case s.Node == nil:
		return WakeBlockerBackendUnconfigured
	}
	return ""
}

func (r FlowRuntime) specBlocker(_ *Service, _ *domain.AgentWakeSpec) string {
	if r.Client == nil {
		return WakeBlockerBackendUnconfigured
	}
	return ""
}

// WakeBlocker returns why POST /v1/agents/{id}/wake could not bring the agent
// back after its VM stops, or "" when it could. spec is the agent's wake
// spec, nil without one. A nil Service is the nexus backend without
// --nexus-url. Holds are left out: they are temporary.
//
// It is stricter than a wake in one point: with the nexus backend a spec
// without a state drive recreates a VM without the agent's state, so the
// agent must not sleep on it.
func (s *Service) WakeBlocker(agent *domain.Agent, spec *domain.AgentWakeSpec) string {
	if s == nil {
		s = &Service{}
	}
	if b := switchBlocker(agent); b != "" {
		return b
	}
	if spec == nil {
		return WakeBlockerNoWakeSpec
	}
	if b := s.runtimeBlocker(spec); b != "" {
		return b
	}
	if _, ok := s.agentRuntime().(nexusRuntime); ok && spec.StateDrive == "" {
		return WakeBlockerSpecNotWakeable
	}
	return ""
}
