// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flowruntime"
)

// FlowRuntimeClient is the API of Flow's local agent runtime (see
// flowruntime.Client).
type FlowRuntimeClient interface {
	Start(ctx context.Context, req flowruntime.StartRequest) (*flowruntime.Answer, error)
	Stop(ctx context.Context, req flowruntime.StopRequest) (*flowruntime.Answer, error)
}

// FlowRuntime is the AgentRuntime of local mode: Flow's local runtime runs
// the agents and plays Nexus's part (#workfort-product#204). Hive sends the
// agent's stored wake spec and never a secret value.
type FlowRuntime struct {
	// Client calls Flow. Nil: Flow's URL is not configured, and every call
	// is runtime_unavailable.
	Client FlowRuntimeClient
}

var errFlowNotConfigured = errors.New("Flow's agent runtime is not configured: set --flow-runtime-url (HIVE_FLOW_RUNTIME_URL)")

// Start implements AgentRuntime. Flow's statuses map to wake statuses:
// started to waking, already_running, capacity_exceeded (with its retry
// time) and not_wakeable. Anything else, and a transport failure, is
// runtime_unavailable.
func (r FlowRuntime) Start(ctx context.Context, agent *domain.Agent, spec *domain.AgentWakeSpec) (*WakeResult, string, error) {
	if r.specBlocker(nil, spec) == WakeBlockerBackendUnconfigured {
		return nil, "", &WakeError{Status: WakeRuntimeUnavailable, Err: errFlowNotConfigured}
	}
	a, err := r.Client.Start(ctx, flowruntime.StartRequest{AgentID: agent.ID, WakeSpec: flowruntime.SpecFrom(spec)})
	if err != nil {
		return nil, "", &WakeError{Status: WakeRuntimeUnavailable, Err: fmt.Errorf("Flow's agent runtime cannot be reached: %w", err)}
	}
	switch {
	case a.OK() && a.Status == flowruntime.StatusStarted:
		return &WakeResult{Status: WakeWaking, AgentID: agent.ID}, "", nil
	case a.OK() && a.Status == flowruntime.StatusAlreadyRunning:
		return &WakeResult{Status: WakeAlreadyRunning, AgentID: agent.ID}, "", nil
	case a.Status == flowruntime.StatusCapacityExceeded:
		retry := a.RetryAfterSeconds
		if retry <= 0 {
			retry = DefaultRetryAfterSec
		}
		return nil, "", &WakeError{Status: WakeCapacityExceeded, RetryAfterSec: retry, Err: flowAnswerErr("Flow's agent runtime is full", a)}
	case a.Status == flowruntime.StatusNotWakeable:
		return nil, "", &WakeError{Status: WakeNotWakeable, Err: flowAnswerErr("Flow's agent runtime cannot run the agent", a)}
	}
	return nil, "", &WakeError{Status: WakeRuntimeUnavailable, Err: unexpectedFlowAnswer("start", a)}
}

// Stop implements AgentRuntime.
func (r FlowRuntime) Stop(ctx context.Context, agent *domain.Agent) (*StopResult, error) {
	if r.Client == nil {
		return nil, &WakeError{Status: WakeRuntimeUnavailable, Err: errFlowNotConfigured}
	}
	a, err := r.Client.Stop(ctx, flowruntime.StopRequest{AgentID: agent.ID})
	if err != nil {
		return nil, &WakeError{Status: WakeRuntimeUnavailable, Err: fmt.Errorf("Flow's agent runtime cannot be reached: %w", err)}
	}
	if !a.OK() {
		return nil, &WakeError{Status: WakeRuntimeUnavailable, Err: unexpectedFlowAnswer("stop", a)}
	}
	return &StopResult{WasRunning: a.WasRunning}, nil
}

func flowAnswerErr(msg string, a *flowruntime.Answer) error {
	if a.Detail != "" {
		return fmt.Errorf("%s: %s", msg, a.Detail)
	}
	return errors.New(msg)
}

func unexpectedFlowAnswer(op string, a *flowruntime.Answer) error {
	msg := fmt.Sprintf("Flow's agent runtime answered the %s with HTTP %d", op, a.HTTPStatus)
	if a.Status != "" {
		msg += fmt.Sprintf(" and status %q", a.Status)
	}
	switch a.HTTPStatus {
	case http.StatusNotFound:
		msg += " (Flow serves its agent runtime only in local mode)"
	case http.StatusUnauthorized, http.StatusForbidden:
		msg += " (Hive's service identity needs runtime:agents:write in Flow's policy)"
	}
	if a.Detail != "" {
		msg += ": " + a.Detail
	}
	return errors.New(msg)
}
