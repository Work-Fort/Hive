// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// recordApplied stores that the agent runs revision rev with runtime and the
// harness and model of prof (nil: no profile). This is the fallback for
// Adjutant releases that do not report it themselves
// (PUT /v1/agents/me/applied-profile). Failures are only logged: the
// replacement or switch is done either way.
func (s *Service) recordApplied(ctx context.Context, agentID string, rev int64, runtime string, prof *domain.ResolvedProfile) {
	a := &domain.AppliedProfile{AgentID: agentID, Revision: rev, Runtime: runtime, AppliedAt: time.Now().UTC()}
	// prof may have changed since the agent started; its harness and model
	// are only known to run when the agent runs prof's revision.
	if prof != nil && rev >= prof.ProfileRevision {
		a.Harness, a.Model = prof.Harness, prof.Model
		if a.Runtime == "" {
			a.Runtime = prof.Runtime
		}
	}
	if err := s.Store.RecordAppliedProfile(ctx, a); err != nil {
		log.Warn("record applied profile", "agent_id", agentID, "revision", rev, "err", err)
	}
}

// ObserveApplied asks the agent's running VM which profile revision it runs
// (adjutant drain --status) and records it, for Adjutant releases that do not
// report it themselves. It is best effort and bounded: it returns nil without
// recording anything when Hive has no Nexus, the agent has no VM or is
// switched off, the VM is not running or belongs to another agent, or its
// Adjutant cannot report the revision. Call it for a single agent only, never
// for a whole fleet.
func (s *Service) ObserveApplied(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) *domain.AppliedProfile {
	if s == nil || s.VMs == nil || agent.NexusVMID == "" || !agent.Switch.Enabled {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	if err != nil || vm.State != nexus.StateRunning || vm.Draining || CheckVMAgent(vm, agent.ID) != nil {
		return nil
	}
	st, err := s.VMs.DrainStatus(ctx, vm.ID)
	if err != nil || st.ProfileRevision == nil || st.Ready == nil || !*st.Ready || st.Error != "" {
		return nil
	}
	rev := int64(*st.ProfileRevision)
	a := &domain.AppliedProfile{AgentID: agent.ID, Revision: rev, AppliedAt: time.Now().UTC()}
	// The runtime, harness and model are only known when the VM runs the
	// current revision; for an older one they are left empty.
	if prof != nil && rev >= prof.ProfileRevision {
		a.Runtime, a.Harness, a.Model = s.runtime(ctx, agent, prof), prof.Harness, prof.Model
	}
	if err := s.Store.RecordAppliedProfile(ctx, a); err != nil {
		log.Warn("record observed applied profile", "agent_id", agent.ID, "revision", rev, "err", err)
		return nil
	}
	return a
}
