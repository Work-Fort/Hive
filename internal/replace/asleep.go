// SPDX-License-Identifier: Apache-2.0

package replace

import (
	"context"
	"fmt"
	"slices"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// AsleepNote is the outcome of a replacement that switched a sleeping agent.
const AsleepNote = "Switched while asleep; it starts on the new account at its next wake (not verified)."

// checkAsleep is check for a VM that was stopped on purpose. It needs no
// running agent: it only validates what the update will use.
func (s *Service) checkAsleep(ctx context.Context, r *domain.AgentReplacement, agent *domain.Agent, prof *domain.ResolvedProfile, vm *nexus.VM) (satisfied, asleep bool, err error) {
	image, fromSet, err := s.target(ctx, agent, r.TargetRuntime, vm)
	if err != nil {
		return false, false, err
	}
	r.TargetImage, r.TargetShare = image, ""
	if r.Source == domain.ReplacementSourceToolSet && (image == "" || !fromSet) {
		r.TargetImage = ""
		return true, false, nil
	}
	if r.TargetImage != "" {
		ok, err := s.VMs.HasImage(ctx, vm.NodeID, r.TargetImage)
		if err != nil {
			return false, false, fmt.Errorf("check image: %w", err)
		}
		if !ok {
			return false, false, fmt.Errorf("image %s is not on node %q", r.TargetImage, vm.NodeID)
		}
	}
	// A sleeping agent cannot say what it has mounted: the VM's shares tell.
	if prof != nil && prof.CredentialRef != "" && s.AuthShare != "" {
		if source, serr := s.credentialSource(ctx, prof); serr == nil && source == domain.CredentialSourceAuthShare {
			if share, ok := domain.AccountShare(s.AuthShare, prof.CredentialRef); ok && !slices.Contains(vm.Shares, share) {
				if cerr := s.VMs.CheckPatchShares(ctx, vm.ID, share); cerr != nil {
					return false, false, fmt.Errorf("%w: credential_ref %q is not mounted in VM %s and Hive cannot attach it: %w",
						domain.ErrCredentialNotMounted, prof.CredentialRef, vm.ID, cerr)
				}
				r.TargetShare = share
			}
		}
	}
	return false, true, nil
}

// updateAsleep changes the sleeping VM and leaves it stopped. It runs from
// pending in one go, without draining, stopping, starting or verifying, and
// persists nothing in between: an interrupted run is simply done again.
func (s *Service) updateAsleep(ctx context.Context, r *domain.AgentReplacement) error {
	vm, err := s.vm(ctx, r)
	if err != nil {
		return s.vmGone(ctx, r, err)
	}
	// Woken since the check: leave it alone.
	if !vm.Asleep() {
		return s.finish(ctx, r, domain.ReplacementFailed, "Not changed: the agent woke up while it was being switched. Try again.")
	}
	r.PrevImage, r.NodeID = vm.Image, vm.NodeID
	r.PrevEnv = s.changedEnv(r.TargetRuntime, r.AgentID, vm.Env)
	if r.TargetShare != "" {
		r.PrevShares = accountShares(r, vm)
	}
	_, err = s.updateVM(ctx, r)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return s.finish(ctx, r, domain.ReplacementApplied, AsleepNote)
	}

	return s.rollBackAsleep(ctx, r, err)
}

// rollBackAsleep puts the profile, shares, image and environment back. The VM
// stays stopped.
func (s *Service) rollBackAsleep(ctx context.Context, r *domain.AgentReplacement, cause error) error {
	r.Error = s.scrub(r, "The VM could not be updated: "+cause.Error())
	if s.onRollBack != nil {
		s.onRollBack(ctx, r)
	}
	if err := s.restoreProfile(ctx, r); err != nil {
		return err
	}
	var err error
	for n := 1; n <= maxAttempts; n++ {
		if err = s.awaitLock(ctx, r); err != nil {
			return err
		}
		if err = s.restore(ctx, r); err == nil {
			return s.finish(ctx, r, domain.ReplacementFailed, r.Error+" The agent was returned to its previous configuration and stays asleep.")
		}
		if n < maxAttempts {
			if err := sleep(ctx, s.Timing.Retry); err != nil {
				return err
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.log().Error("ALERT replacement: rollback of a sleeping agent failed", "replacement_id", r.ID, "agent_id", r.AgentID, "nexus_vm_id", r.NexusVMID)
	return s.finish(ctx, r, domain.ReplacementFailed, fmt.Sprintf(
		"Rollback failed; the VM stays stopped. An operator must check image %s%s. %s Last error: %s", r.PrevImage, sharesHint(r), r.Error, err))
}

// Asleep reports whether the agent's VM is stopped on purpose, so that a
// replacement switches it without starting it. False when it cannot tell.
func (s *Service) Asleep(ctx context.Context, agent *domain.Agent) bool {
	if s == nil || s.VMs == nil || agent.NexusVMID == "" || !agent.Switch.Enabled {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	return err == nil && CheckVMAgent(vm, agent.ID) == nil && vm.Asleep()
}
