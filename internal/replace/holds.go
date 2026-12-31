// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Holds looks up an agent's open hold in Flow (see flow.HoldClient). Hive
// never stores, creates or releases a hold.
type Holds interface {
	ActiveHold(ctx context.Context, agentID string) domain.HoldResult
}

// Wake statuses of a wake that a hold kept from happening.
const (
	// WakeHeld is a wake refused because Flow or Nexus holds the agent.
	WakeHeld = "held"
	// WakeHoldUnavailable is a wake deferred because Flow could not say
	// whether the agent is held.
	WakeHoldUnavailable = "hold_unavailable"
)

// Hold check outcomes in results and audit entries.
const (
	HoldCheckHeld        = domain.HoldCheckHeld
	HoldCheckUnavailable = domain.HoldCheckUnavailable
	// HoldCheckNexusHeld is a direct Nexus hold of the agent's VM.
	HoldCheckNexusHeld = domain.HoldCheckNexusHeld
	// HoldCheckPaused is a pause of the agent, its team or the Fort.
	HoldCheckPaused = domain.HoldCheckPaused
)

// HoldBlock says why an agent may not be woken, started or changed now.
type HoldBlock struct {
	// Check is one of the HoldCheck* outcomes.
	Check string
	// HoldID is the hold's ID, when one is known.
	HoldID string
	// Detail is a human-readable account, without secrets.
	Detail string
}

func (b *HoldBlock) Error() string { return b.Detail }

// Held reports whether a hold is known to be open (from Flow or Nexus), as
// opposed to a lookup that failed.
func (b *HoldBlock) Held() bool { return b.Check != HoldCheckUnavailable }

// WakeStatus is the wake status of the block.
func (b *HoldBlock) WakeStatus() string {
	if b.Held() {
		return WakeHeld
	}
	return WakeHoldUnavailable
}

func asHoldBlock(err error) (*HoldBlock, bool) {
	var b *HoldBlock
	ok := errors.As(err, &b)
	return b, ok
}

// checkPause returns a *HoldBlock while the agent is paused, also through its
// team or the Fort, and when that can't be read.
func (s *Service) checkPause(ctx context.Context, agentID string) error {
	p, err := s.Store.GetAgentPause(ctx, agentID)
	if err != nil {
		s.log().Warn("pause check failed; deferring", "agent_id", agentID, "err", err)
		return &HoldBlock{Check: HoldCheckUnavailable, Detail: "Hive could not read whether the agent is paused"}
	}
	if p.Paused {
		return &HoldBlock{Check: HoldCheckPaused, Detail: p.Describe()}
	}
	return nil
}

// checkHold checks that the agent is not paused and asks Flow whether it is
// held, right before Hive mutates or starts its VM. Of Flow's answers, only an
// explicit "active": false lets it pass; anything else is a *HoldBlock. Without
// a configured Flow only a pause blocks. what
// names the step, for the log.
func (s *Service) checkHold(ctx context.Context, agentID, what string) error {
	if err := s.checkPause(ctx, agentID); err != nil {
		return err
	}
	if s.Holds == nil {
		return nil
	}
	res := s.Holds.ActiveHold(ctx, agentID)
	switch res.State {
	case domain.HoldClear:
		return nil
	case domain.HoldHeld:
		return &HoldBlock{Check: HoldCheckHeld, HoldID: res.HoldID(), Detail: res.Describe()}
	}
	s.log().Warn("hold check: Flow could not say whether the agent is held; deferring", "agent_id", agentID, "step", what, "err", res.Err)
	return &HoldBlock{Check: HoldCheckUnavailable, Detail: res.Describe()}
}

// nexusHeld returns a *HoldBlock when Nexus holds vm.
func nexusHeld(vm *domain.VM) error {
	if vm == nil || !vm.Held() {
		return nil
	}
	detail := fmt.Sprintf("Nexus holds VM %s", vm.ID)
	if vm.Hold.HoldID != "" {
		detail += " (hold " + vm.Hold.HoldID + ")"
	}
	return &HoldBlock{Check: HoldCheckNexusHeld, HoldID: vm.Hold.HoldID, Detail: detail}
}

// nexusRefusal turns a Nexus refusal because of a VM hold into a *HoldBlock;
// other errors are returned as they are.
func nexusRefusal(err error, what string) error {
	if err == nil || !domain.IsHoldRefusal(err) {
		return err
	}
	return &HoldBlock{Check: HoldCheckNexusHeld, Detail: fmt.Sprintf("Nexus refused to %s because the VM is held: %v", what, err)}
}

// deferReplacement ends r without changing the agent further, because of a
// hold or a hold lookup that failed. cancelDrain cancels the agent's drain
// before it was stopped, but only when no hold is known to be open: a held
// agent must not take new work. note says what state the agent is left in.
func (s *Service) deferReplacement(ctx context.Context, r *domain.AgentReplacement, b *HoldBlock, cancelDrain bool, note string) error {
	if r.Source == domain.ReplacementSourceRecovery {
		note += " Recovery was not finished; recover the agent again once the hold is released."
	}
	if cancelDrain && !b.Held() {
		if err := s.mut().CancelDrain(ctx, r.NexusVMID); err != nil {
			s.log().Error("ALERT replacement: cancel drain failed, the agent may stay idle", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
			note += " Cancelling the drain failed, so the agent may stay idle."
		} else {
			note += " The drain was cancelled."
		}
	}
	label := "held"
	if !b.Held() {
		label = "hold lookup unavailable"
	}
	s.log().Info("audit", "actor", r.Actor, "action", "agent.replacement.deferred", "replacement_id", r.ID,
		"agent_id", r.AgentID, "nexus_vm_id", r.NexusVMID, "state", string(r.State), "hold_check", b.Check, "hold_id", b.HoldID,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano))
	r.HoldCheck, r.HoldID = b.Check, b.HoldID
	return s.finish(ctx, r, domain.ReplacementFailed, fmt.Sprintf("Deferred (%s): %s. %s", label, b.Detail, note))
}

// RestartHoldSkip checks the pauses and asks Flow whether a change that fans out to many agents (a team
// profile change) may restart agent now. It returns nil when the agent may
// be restarted, or when Hive would not restart it anyway (no VM of its own
// where Nexus runs the agents, switched off, or replacements off), and otherwise the skip to report. Each agent is checked on its own: one agent's hold or failed
// lookup never affects another.
func (s *Service) RestartHoldSkip(ctx context.Context, agent *domain.Agent) *domain.HoldSkip {
	if s == nil || !agent.Switch.Enabled {
		return nil
	}
	if agent.NexusVMID == "" && !s.RestartsThroughFlow() {
		return nil
	}
	b, ok := asHoldBlock(s.checkHold(ctx, agent.ID, "profile change"))
	if !ok {
		return nil
	}
	return &domain.HoldSkip{AgentID: agent.ID, AgentName: agent.Name, Check: b.Check, HoldID: b.HoldID, Detail: b.Detail}
}
