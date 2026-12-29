// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Unhealthy reasons that Adjutant reports in drain --status.
const (
	// ReasonStartFailed is the only reason that triggers a recovery: the
	// agent's harness could not start with its image and profile.
	ReasonStartFailed = "start_failed"
)

// Recovery actions.
const (
	RecoveryQueued  = "queued"
	RecoverySkipped = "skipped"
	RecoveryNoop    = "noop"
)

// Why a recovery was not queued.
const (
	RecoveryReasonDisabled       = "disabled"
	RecoveryReasonLocked         = "locked"
	RecoveryReasonInProgress     = "replacement_in_progress"
	RecoveryReasonNoVerified     = "no_verified_state"
	RecoveryReasonNotGaveUp      = "not_gave_up"
	RecoveryReasonIneligible     = "ineligible_reason"
	RecoveryReasonUnmanagedImage = "unmanaged_image"
	RecoveryReasonAlreadyOK      = "already_on_verified_state"
	RecoveryReasonAttempted      = "already_attempted"
	RecoveryReasonImageMissing   = "image_missing"
)

// RecoveryResult is what Recover decided.
type RecoveryResult struct {
	Action string
	Reason string
	// LockHolder is set when the agent's replacement lock is held.
	LockHolder string
	// UnhealthyReason is what Adjutant reported.
	UnhealthyReason string
	// LastRecoveryReplacementID is the replacement of the earlier attempt.
	LastRecoveryReplacementID string
	RevertImage               bool
	RevertProfile             bool
	TargetImage               string
	// Replacement is the queued recovery, or the open replacement that made
	// Recover skip.
	Replacement *domain.AgentReplacement
}

var (
	// ErrRecoveryCheck wraps a VM that is gone or belongs to another agent.
	ErrRecoveryCheck = errors.New("recovery refused")
	// ErrNexusUnavailable wraps a failed call to Nexus.
	ErrNexusUnavailable = errors.New("nexus is unavailable")
)

// OwnProfileFunc returns the agent's own profile, or nil without one.
type OwnProfileFunc func(ctx context.Context, agentID string) (*domain.ProfileSpec, error)

// ownProfile returns the agent's own profile (nil: none).
func (s *Service) ownProfile(ctx context.Context, agentID string) (*domain.ProfileSpec, error) {
	if s.OwnProfile != nil {
		return s.OwnProfile(ctx, agentID)
	}
	ap, err := s.Store.GetAgentProfile(ctx, agentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	spec := ap.ProfileSpec
	return &spec, nil
}

// SnapshotVerifiedState returns the verified state of agent on image with its
// current own profile and resolved revision. It holds no secrets.
func SnapshotVerifiedState(agentID, image string, own *domain.ProfileSpec, prof *domain.ResolvedProfile, source, actor string) *domain.AgentVerifiedState {
	return &domain.AgentVerifiedState{
		AgentID: agentID, VerifiedImage: image, LastManagedImage: image,
		VerifiedProfile: own, VerifiedProfileSaved: true, VerifiedProfileRevision: targetRevision(prof),
		VerifiedProfileHash: domain.OwnProfileHash(own), VerifiedAt: time.Now().UTC(),
		VerifiedActor: actor, VerifiedSource: source,
	}
}

// recordVerified stores that the agent was verified to run image with its
// current own profile. Failures are only logged: the replacement or switch is
// done either way.
func (s *Service) recordVerified(ctx context.Context, agentID, image, source, actor string, prof *domain.ResolvedProfile) {
	if image == "" {
		return
	}
	own, err := s.ownProfile(ctx, agentID)
	if err != nil {
		s.log().Warn("record verified state: own profile", "agent_id", agentID, "err", err)
		return
	}
	if err := s.Store.UpsertAgentVerifiedState(ctx, SnapshotVerifiedState(agentID, image, own, prof, source, actor)); err != nil {
		s.log().Warn("record verified state", "agent_id", agentID, "err", err)
		return
	}
	s.log().Info("audit", "actor", actor, "action", "agent.verified_state.record", "agent_id", agentID,
		"image", image, "source", source, "profile_revision", targetRevision(prof),
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano))
}

// recordManagedImage notes the image Hive just placed on the agent's VM.
func (s *Service) recordManagedImage(ctx context.Context, agentID, image string) {
	if image == "" {
		return
	}
	if err := s.Store.RecordAgentManagedImage(ctx, agentID, image); err != nil {
		s.log().Warn("record managed image", "agent_id", agentID, "image", image, "err", err)
	}
}

// recoveryKey fingerprints the image and profile a recovery is queued for.
func recoveryKey(image, ownHash string, rev int64) string {
	return fmt.Sprintf("img=%s|prof=%s|rev=%d", image, ownHash, rev)
}

// eligible reports whether Nexus and Adjutant both say that the agent cannot
// start: Nexus gave up restarting it and Adjutant reports start_failed.
func eligible(vm *domain.VM, st *domain.DrainStatus) bool {
	return vm.Health != nil && vm.Health.GaveUp && unhealthyStart(st)
}

func unhealthyStart(st *domain.DrainStatus) bool {
	return !(st.Healthy != nil && *st.Healthy) && st.UnhealthyReason == ReasonStartFailed
}

// Recover queues a recovery of agent to its last verified image and own
// profile, but only when Nexus gave up restarting its VM and Adjutant reports
// start_failed. Hive never polls for this: a monitor calls it on the event. It
// recovers from each change of image and profile at most once.
func (s *Service) Recover(ctx context.Context, agent *domain.Agent, actor string) (*RecoveryResult, error) {
	if s == nil {
		return nil, ErrDisabled
	}
	if agent.NexusVMID == "" {
		return nil, ErrNoVM
	}
	skip := func(reason string) *RecoveryResult { return &RecoveryResult{Action: RecoverySkipped, Reason: reason} }
	if !agent.Switch.Enabled {
		return skip(RecoveryReasonDisabled), nil
	}
	if lock, err := s.Store.GetReplacementLock(ctx, agent.ID); err == nil {
		res := skip(RecoveryReasonLocked)
		res.LockHolder = lock.Holder
		return res, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	open, err := s.Store.ListOpenReplacements(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range open {
		if r.AgentID == agent.ID {
			res := skip(RecoveryReasonInProgress)
			res.Replacement = r
			return res, nil
		}
	}
	vs, err := s.Store.GetAgentVerifiedState(ctx, agent.ID)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && vs.VerifiedImage == "" && !vs.VerifiedProfileSaved) {
		return skip(RecoveryReasonNoVerified), nil
	}
	if err != nil {
		return nil, err
	}

	// Never trust the caller: ask Nexus and Adjutant.
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	if errors.Is(err, domain.ErrVMNotFound) {
		return nil, fmt.Errorf("%w: %w (%s)", ErrRecoveryCheck, err, agent.NexusVMID)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNexusUnavailable, err)
	}
	if err := CheckVMAgent(vm, agent.ID); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecoveryCheck, err)
	}
	if vm.Health == nil || !vm.Health.GaveUp {
		return skip(RecoveryReasonNotGaveUp), nil
	}
	st, err := s.VMs.DrainStatus(ctx, vm.ID)
	if _, ok := domain.AsRemoteAnswer(err); ok {
		// Adjutant cannot be asked, so it cannot have said start_failed.
		return skip(RecoveryReasonIneligible), nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNexusUnavailable, err)
	}
	if !unhealthyStart(st) {
		res := skip(RecoveryReasonIneligible)
		res.UnhealthyReason = st.UnhealthyReason
		return res, nil
	}

	// What changed since the agent last ran fine. Only the agent's own profile
	// is restored, never a team's.
	own, err := s.ownProfile(ctx, agent.ID)
	if err != nil {
		return nil, err
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return nil, err
	}
	// The auto switch setting alone is no change. The verified side is hashed
	// from its spec: the stored hash tells "none" from "auto switch only".
	curHash, curRev := domain.RunHash(own), targetRevision(prof)
	revertProfile := vs.VerifiedProfileSaved && curHash != domain.RunHash(vs.VerifiedProfile)
	revertImage := vs.VerifiedImage != "" && vm.Image != vs.VerifiedImage && vs.LastManagedImage != "" && vm.Image == vs.LastManagedImage
	unmanaged := vs.VerifiedImage != "" && vm.Image != vs.VerifiedImage && !revertImage
	if unmanaged {
		// Someone else changed the image without telling Hive; going back to
		// an older baseline could undo a working rollout.
		s.log().Warn("audit", "actor", actor, "action", "agent.recovery.unmanaged_image", "agent_id", agent.ID,
			"nexus_vm_id", vm.ID, "image", vm.Image, "verified_image", vs.VerifiedImage, "last_managed_image", vs.LastManagedImage,
			"revert_profile", revertProfile, "timestamp", time.Now().UTC().Format(time.RFC3339Nano))
	}
	if !revertImage && !revertProfile {
		if unmanaged {
			return skip(RecoveryReasonUnmanagedImage), nil
		}
		return &RecoveryResult{Action: RecoveryNoop, Reason: RecoveryReasonAlreadyOK}, nil
	}
	key := recoveryKey(vm.Image, curHash, curRev)
	if vs.LastRecoveryKey == key {
		res := skip(RecoveryReasonAttempted)
		res.LastRecoveryReplacementID = vs.LastRecoveryReplacementID
		return res, nil
	}
	if revertImage {
		ok, err := s.VMs.HasImage(ctx, vm.NodeID, vs.VerifiedImage)
		if err != nil {
			return nil, fmt.Errorf("%w: check image: %w", ErrNexusUnavailable, err)
		}
		if !ok {
			s.log().Error("ALERT recovery: the verified image is not on the node", "agent_id", agent.ID,
				"nexus_vm_id", vm.ID, "image", vs.VerifiedImage, "node_id", vm.NodeID)
			return skip(RecoveryReasonImageMissing), nil
		}
	}

	want := &domain.AgentReplacement{
		AgentID: agent.ID, NexusVMID: agent.NexusVMID, TargetRevision: curRev,
		Actor: actor, Source: domain.ReplacementSourceRecovery,
	}
	if revertImage {
		want.TargetImage = vs.VerifiedImage
	}
	if revertProfile {
		want.PrevProfile, want.PrevProfileSaved = vs.VerifiedProfile, true
	}
	// Not s.queue: the attempt must be recorded before the worker is woken,
	// or a quickly verified recovery's cleared key would be overwritten.
	want.ID = s.NewID()
	r, err := s.Store.CreateAgentReplacement(ctx, want)
	if err != nil {
		return nil, err
	}
	if r.ID != want.ID {
		// Another replacement (or a concurrent recovery) is open; it goes first.
		res := skip(RecoveryReasonInProgress)
		res.Replacement = r
		return res, nil
	}
	if err := s.Store.RecordAgentRecoveryAttempt(ctx, agent.ID, key, r.ID, time.Now().UTC()); err != nil {
		return nil, err
	}
	s.audit("agent.replacement.request", r, "requested_by", want.Actor)
	s.log().Warn("ALERT recovery: automatic agent recovery triggered", "agent_id", agent.ID, "nexus_vm_id", vm.ID,
		"replacement_id", r.ID, "from_image", vm.Image, "to_image", r.TargetImage, "revert_profile", revertProfile)
	s.audit("agent.recovery.triggered", r, "from_image", vm.Image, "to_image", r.TargetImage, "revert_image", revertImage,
		"revert_profile", revertProfile, "unhealthy_reason", st.UnhealthyReason, "nexus_restarts", vm.Health.Restarts)
	wake(s.kick)
	return &RecoveryResult{
		Action: RecoveryQueued, RevertImage: revertImage, RevertProfile: revertProfile,
		TargetImage: r.TargetImage, UnhealthyReason: st.UnhealthyReason, Replacement: r,
	}, nil
}

// recoverPreflight starts a queued recovery. Unlike other replacements it does
// not wait behind someone else's lock, and it does not drain: an agent that
// cannot start has no turn to lose.
func (s *Service) recoverPreflight(ctx context.Context, r *domain.AgentReplacement) (bool, error) {
	if err := s.lock(ctx, r); err != nil {
		if errors.Is(err, domain.ErrReplacementLocked) {
			return true, s.finish(ctx, r, domain.ReplacementFailed, "Recovery not started, the agent's replacement lock is held: "+err.Error())
		}
		return false, err
	}
	agent, err := s.Store.GetAgent(ctx, r.AgentID)
	if err != nil {
		return false, err
	}
	if !agent.Switch.Enabled {
		return true, s.finish(ctx, r, domain.ReplacementFailed, "Recovery not started: "+ErrSwitchedOff.Error()+".")
	}
	if b, ok := asHoldBlock(s.checkHold(ctx, r.AgentID, "recovery start")); ok {
		return true, s.deferReplacement(ctx, r, b, false, "Recovery not started, the agent was left as it was.")
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return false, err
	}
	r.NexusVMID = agent.NexusVMID
	r.TargetRevision = targetRevision(prof)
	r.TargetRuntime = s.runtime(ctx, agent, prof)
	if agent.NexusVMID == "" {
		return true, s.finish(ctx, r, domain.ReplacementFailed, "Recovery not started: "+ErrNoVM.Error())
	}
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	if errors.Is(err, domain.ErrVMNotFound) {
		return true, s.finish(ctx, r, domain.ReplacementFailed, fmt.Sprintf("Recovery not started: %s (%s).", err, agent.NexusVMID))
	}
	if err != nil {
		return false, err
	}
	if err := CheckVMAgent(vm, agent.ID); err != nil {
		return true, s.finish(ctx, r, domain.ReplacementFailed, "Recovery not started: "+err.Error())
	}
	r.TargetShare, r.PrevShares = "", nil
	if s.AuthShare != "" {
		// recoverUpdate sets TargetShare, once the verified profile is back.
		if r.PrevShares, err = domain.LoginShares(s.AuthShare, vm.Shares); err != nil {
			return true, s.finish(ctx, r, domain.ReplacementFailed, "Recovery not started: "+err.Error())
		}
	}
	if vm.State == domain.VMStateRunning && !vm.Draining {
		st, err := s.VMs.DrainStatus(ctx, vm.ID)
		_, answered := domain.AsRemoteAnswer(err)
		switch {
		case answered:
			// The agent cannot answer; Nexus' verdict stands.
		case err != nil:
			return false, err
		case (st.Healthy != nil && *st.Healthy) || (st.Ready != nil && *st.Ready && st.Error == "" && st.UnhealthyReason == ""):
			// It recovered by itself meanwhile.
			return true, s.finish(ctx, r, domain.ReplacementApplied, "The agent became healthy before the recovery started; nothing was changed.")
		case !unhealthyStart(st):
			return true, s.finish(ctx, r, domain.ReplacementFailed, fmt.Sprintf("Recovery not started: the agent is no longer unhealthy with %s (now %q).", ReasonStartFailed, st.UnhealthyReason))
		}
	}
	if vm.Health == nil || !vm.Health.GaveUp {
		return true, s.finish(ctx, r, domain.ReplacementFailed, "Recovery not started: Nexus no longer reports that it gave up restarting the VM.")
	}
	err = s.advance(ctx, r, domain.ReplacementStopping)
	if errors.Is(err, domain.ErrReplacementConflict) {
		s.unlock(ctx, r)
		return false, nil
	}
	return true, err
}

// recoverUpdate restores the agent's verified own profile and image on the
// stopped VM. Every part is idempotent, so a restarted Hive repeats it.
func (s *Service) recoverUpdate(ctx context.Context, r *domain.AgentReplacement) error {
	err := s.attempt(ctx, r, func() error {
		agent, err := s.Store.GetAgent(ctx, r.AgentID)
		if err != nil {
			return err
		}
		if r.PrevProfileSaved && s.RestoreProfile != nil {
			if err := s.RestoreProfile(ctx, agent, r.PrevProfile); err != nil {
				return fmt.Errorf("restore the verified profile: %w", err)
			}
		}
		prof, err := s.Resolve(ctx, agent)
		if err != nil {
			return err
		}
		r.TargetRevision, r.TargetRuntime = targetRevision(prof), s.runtime(ctx, agent, prof)
		vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
		if err != nil {
			return err
		}
		r.NodeID = vm.NodeID
		if reconciles(r) {
			if r.TargetShare, err = s.desiredShare(ctx, s.authParent(r), agent, prof, vm, nil); err != nil {
				return err
			}
			if err := s.setLoginShares(ctx, r, wantShares(r)); err != nil {
				return fmt.Errorf("set the account's login folder: %w", err)
			}
		}
		if r.TargetImage != "" {
			ok, err := s.VMs.HasImage(ctx, r.NodeID, r.TargetImage)
			if err != nil {
				return fmt.Errorf("check image: %w", err)
			}
			if !ok {
				return fmt.Errorf("%w: %s, node %q", errImageGone, r.TargetImage, r.NodeID)
			}
			opts, err := s.targetImageOptions(ctx, r.AgentID)
			if err != nil {
				return err
			}
			if err := s.mut().SetImage(ctx, r.NexusVMID, r.TargetImage, opts); err != nil {
				return err
			}
			s.recordManagedImage(ctx, r.AgentID, r.TargetImage)
		}
		set := map[string]string{}
		want := s.wantEnv(r.TargetRuntime, r.AgentID)
		for k := range s.changedEnv(r.TargetRuntime, r.AgentID, vm.Env) {
			set[k] = want[k]
		}
		if len(set) > 0 {
			return s.mut().PatchEnv(ctx, r.NexusVMID, set, nil)
		}
		return nil
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if b, ok := asHoldBlock(err); ok {
		return s.deferReplacement(ctx, r, b, false, "The VM stays stopped.")
	}
	if err != nil {
		return s.failRecovery(ctx, r, "The VM could not be updated", err)
	}
	if r.PrevProfileSaved {
		s.audit("agent.recovery.profile_restored", r)
	}
	return s.advance(ctx, r, domain.ReplacementStarting)
}

// failRecovery ends a recovery that did not work. It never rolls back, which
// would return the agent to the state it could not start in: the VM is started
// and left running for an operator to inspect, and the recovery key stays, so
// the same change is not recovered from again. A VM whose login folders are not
// those of the verified profile stays stopped (see ensureStarted).
func (s *Service) failRecovery(ctx context.Context, r *domain.AgentReplacement, what string, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	msg := what + ": " + cause.Error()
	if err := s.ensureStartedBounded(ctx, r); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg += ". The VM could not be started either: " + err.Error()
	}
	msg = s.scrub(r, msg)
	s.log().Error("ALERT recovery: automatic agent recovery failed, an operator must check the agent", "replacement_id", r.ID,
		"agent_id", r.AgentID, "nexus_vm_id", r.NexusVMID, "error", msg)
	if err := s.finish(ctx, r, domain.ReplacementFailed, "Recovery failed: "+msg); err != nil {
		return err
	}
	s.audit("agent.recovery.failed", r)
	return nil
}

// ensureStartedBounded starts the VM unless it runs, a few times at most.
func (s *Service) ensureStartedBounded(ctx context.Context, r *domain.AgentReplacement) error {
	var err error
	for n := 1; n <= maxAttempts; n++ {
		if err = s.ensureStarted(ctx, r); err == nil {
			return nil
		}
		if n < maxAttempts {
			if serr := sleep(ctx, s.Timing.Retry); serr != nil {
				return serr
			}
		}
	}
	return err
}

// recordVerifiedReplacement stores the verified state after r was applied.
func (s *Service) recordVerifiedReplacement(ctx context.Context, r *domain.AgentReplacement, prof *domain.ResolvedProfile) {
	image := r.TargetImage
	if image == "" {
		image = r.PrevImage
	}
	source := domain.VerifiedSourceReplacement
	if r.Source == domain.ReplacementSourceRecovery {
		source = domain.VerifiedSourceRecovery
	}
	s.recordVerified(ctx, r.AgentID, image, source, r.Actor, prof)
	if r.Source == domain.ReplacementSourceRecovery {
		s.log().Info("recovery: the agent was returned to its verified state", "replacement_id", r.ID, "agent_id", r.AgentID, "image", image)
		s.audit("agent.recovery.applied", r, "image", image, "revert_profile", r.PrevProfileSaved)
	}
}

// CurrentImage returns the image of the agent's VM as Nexus reports it.
func (s *Service) CurrentImage(ctx context.Context, agent *domain.Agent) (string, error) {
	if s == nil {
		return "", ErrDisabled
	}
	if agent.NexusVMID == "" {
		return "", ErrNoVM
	}
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	if errors.Is(err, domain.ErrVMNotFound) {
		return "", fmt.Errorf("%w: %w (%s)", ErrRecoveryCheck, err, agent.NexusVMID)
	}
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNexusUnavailable, err)
	}
	if err := CheckVMAgent(vm, agent.ID); err != nil {
		return "", fmt.Errorf("%w: %w", ErrRecoveryCheck, err)
	}
	return vm.Image, nil
}
