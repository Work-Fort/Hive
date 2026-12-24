// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	// restartHolder holds the agent's replacement lock during a restart
	// through Flow.
	restartHolder = "hive:restart"
	// startAttempts bounds how often a restart asks Flow to start the agent
	// it stopped.
	startAttempts = 3
	// flowRestartTimeout bounds a restart once it began, shorter than the
	// lock's lifetime.
	flowRestartTimeout = 5 * time.Minute
)

// Outcomes of a restart through Flow.
const (
	// RestartRestarted: the agent ran, was stopped and started again.
	RestartRestarted = "restarted"
	// RestartAsleep: the agent did not run and was left asleep.
	RestartAsleep = "asleep"
	// RestartUnconfirmed: Flow stopped the agent without saying whether it
	// ran, so Hive did not start it.
	RestartUnconfirmed = "unconfirmed"
	// RestartHeld: a hold, or a failed hold lookup, kept Hive from stopping
	// the agent.
	RestartHeld = "held"
	// RestartSwitchedOff: the agent is switched off and was left alone.
	RestartSwitchedOff = "switched_off"
)

// RestartResult is what a restart through Flow did.
type RestartResult struct {
	// Outcome is one of the Restart* outcomes.
	Outcome   string
	AgentName string
	// Hold is set for RestartHeld.
	Hold *domain.HoldSkip
}

// RestartsThroughFlow reports whether the service runs agents through a
// configured Flow runtime, and so can restart them with RestartThroughFlow.
func (s *Service) RestartsThroughFlow() bool {
	if s == nil {
		return false
	}
	rt, ok := s.Runtime.(FlowRuntime)
	return ok && rt.Client != nil
}

// RestartThroughFlow restarts a local agent so that it runs its current
// profile: Flow stops it, and starts it again on a new container only if it
// ran. A sleeping agent stays asleep; its next wake brings the new container.
//
// The hold is checked before the stop, so that a held agent is never stopped.
// After a stop only the start is retried: a second stop would answer that the
// agent did not run and leave it down. Errors wrap ErrAgentRestartFailed, or
// ErrReplacementLocked when something else is changing the agent.
func (s *Service) RestartThroughFlow(ctx context.Context, agentID, actor string) (res *RestartResult, err error) {
	defer func() { s.auditRestart(agentID, actor, res, err) }()
	if !s.RestartsThroughFlow() {
		return nil, fmt.Errorf("%w: %w", domain.ErrAgentRestartFailed, errFlowNotConfigured)
	}
	if lock, err := s.Store.AcquireReplacementLock(ctx, agentID, restartHolder, "restarting the agent", s.Timing.LockTTL); err != nil {
		if errors.Is(err, domain.ErrReplacementLocked) && lock != nil {
			return nil, fmt.Errorf("%w: held by %s until %s", domain.ErrReplacementLocked, lock.Holder, lock.ExpiresAt.UTC().Format(time.RFC3339))
		}
		return nil, err
	}
	defer func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		if rerr := s.Store.ReleaseReplacementLock(rctx, agentID, restartHolder, false); rerr != nil && !errors.Is(rerr, domain.ErrReplacementLocked) {
			s.log().Warn("restart: release lock (it expires by itself)", "agent_id", agentID, "err", rerr)
		}
	}()

	// Read everything the start needs before the stop.
	agent, err := s.Store.GetAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if switchBlocker(agent) != "" {
		return &RestartResult{Outcome: RestartSwitchedOff, AgentName: agent.Name}, nil
	}
	spec, err := s.Store.GetAgentWakeSpec(ctx, agent.ID)
	if errors.Is(err, domain.ErrNotFound) {
		spec, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	if b, ok := asHoldBlock(s.checkHold(ctx, agent.ID, "restart")); ok {
		return &RestartResult{Outcome: RestartHeld, AgentName: agent.Name, Hold: &domain.HoldSkip{
			AgentID: agent.ID, AgentName: agent.Name, Check: b.Check, HoldID: b.HoldID, Detail: b.Detail,
		}}, nil
	}

	// From here on a caller that goes away must not leave the agent down.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flowRestartTimeout)
	defer cancel()
	rt := s.agentRuntime()
	stopped, err := rt.Stop(ctx, agent)
	if err != nil {
		return nil, fmt.Errorf("%w: Flow did not confirm that it stopped agent %s, so Hive did not start it again; check whether it runs: %w",
			domain.ErrAgentRestartFailed, agent.Name, err)
	}
	switch {
	case stopped.WasRunning == nil:
		return &RestartResult{Outcome: RestartUnconfirmed, AgentName: agent.Name}, nil
	case !*stopped.WasRunning:
		return &RestartResult{Outcome: RestartAsleep, AgentName: agent.Name}, nil
	}
	for attempt := 1; ; attempt++ {
		_, _, err = rt.Start(ctx, agent, spec)
		if err == nil {
			return &RestartResult{Outcome: RestartRestarted, AgentName: agent.Name}, nil
		}
		var we *WakeError
		if attempt == startAttempts || (errors.As(err, &we) && we.Status == WakeNotWakeable) {
			break
		}
		s.log().Warn("restart: Flow did not start the stopped agent; retrying", "agent_id", agent.ID, "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(s.Timing.StartRetry):
		}
	}
	return nil, fmt.Errorf("%w: agent %s is stopped, and Flow did not start it again: %w", domain.ErrAgentRestartFailed, agent.Name, err)
}

func (s *Service) auditRestart(agentID, actor string, res *RestartResult, err error) {
	kv := []any{"actor", actor, "action", "agent.restart", "agent_id", agentID, "timestamp", time.Now().UTC().Format(time.RFC3339Nano)}
	if err != nil {
		s.log().Warn("audit", append(kv, "outcome", "error", "error", scrubValues(err.Error(), nil))...)
		return
	}
	kv = append(kv, "outcome", res.Outcome)
	if res.Hold != nil {
		kv = append(kv, "hold_check", res.Hold.Check, "hold_id", res.Hold.HoldID)
	}
	s.log().Info("audit", kv...)
}
