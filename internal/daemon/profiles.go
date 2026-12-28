// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

// ProfileService resolves effective worker profiles (account + model +
// settings) and keeps the per-agent profile revisions in sync.
//
// Resolution: agent profile layered over the team default profile; the
// profile attached to a `<project>-dev` agent is that project's default
// worker profile. Revisions bump on every explicit save and lazily whenever
// the resolved content changes (e.g. after an account or preset edit).
type ProfileService struct {
	store domain.Store
	// onRestart, if set, runs after a change with apply_immediately bumped the
	// agent's revision.
	onRestart RestartHook
	// restartHold, if set, is asked before a team profile change restarts
	// each of the team's agents.
	restartHold RestartHoldHook
	// flowRestart, if set, restarts agents that Flow's local runtime runs,
	// and flowHold is their restartHold (see OnFlowRestart).
	flowRestart FlowRestartHook
	flowHold    RestartHoldHook
	// preflight, if set, checks a profile before a change with
	// apply_immediately saves it.
	preflight PreflightHook
	// stagingWarning, if set, says what a staged profile's credential waits
	// for.
	stagingWarning StagingWarningHook
	// observe, if set, asks a single agent's running VM which profile
	// revision it runs (fallback for older Adjutant releases).
	observe ObserveAppliedHook
	// onApplied runs after an agent's runtime reported its applied profile.
	onApplied AppliedReportedHook
	// authShare is the Nexus share whose folders are the accounts' logins
	// (--nexus-auth-share), "" when none.
	authShare string
}

// SetAuthShare sets the parent share of the accounts' login folders, used to
// name each routing candidate's credential_share. Call it before the service
// is used.
func (s *ProfileService) SetAuthShare(share string) {
	s.authShare = share
}

// ObserveAppliedHook asks the agent's running VM which profile revision it
// runs and records it, returning the recorded state or nil when it cannot be
// known. It must be bounded and is only used for single-agent views.
type ObserveAppliedHook func(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) *domain.AppliedProfile

// OnObserveApplied sets the hook that observes the applied profile of a
// running agent. Call it before the service is used.
func (s *ProfileService) OnObserveApplied(hook ObserveAppliedHook) {
	s.observe = hook
}

// AppliedReportedHook is told about every applied-profile report an agent's
// runtime sent, after it was recorded. It must be bounded.
type AppliedReportedHook func(ctx context.Context, a *domain.AppliedProfile)

// OnAppliedReported sets the hook told about applied-profile reports (account
// rollouts verify pending agents with it). Call it before the service is used.
func (s *ProfileService) OnAppliedReported(hook AppliedReportedHook) {
	s.onApplied = hook
}

// AppliedReported runs the applied-report hook, when set.
func (s *ProfileService) AppliedReported(ctx context.Context, a *domain.AppliedProfile) {
	if s.onApplied != nil {
		s.onApplied(ctx, a)
	}
}

// PreflightHook checks, before anything is saved, that agent can be restarted
// with prof (nil: no profile). An error leaves the profile unchanged.
type PreflightHook func(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error

// OnPreflight sets the hook that checks profiles that are to be applied
// immediately. Call it before the service is used.
func (s *ProfileService) OnPreflight(hook PreflightHook) {
	s.preflight = hook
}

// StagingWarningHook returns why prof, saved without a restart, cannot be
// picked up by the running agent because of its credential, or "".
type StagingWarningHook func(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) string

// OnStagingWarning sets the hook that checks the credential of staged
// profiles. Call it before the service is used.
func (s *ProfileService) OnStagingWarning(hook StagingWarningHook) {
	s.stagingWarning = hook
}

// PrevProfile is an agent's own profile from before a change. Saved is false
// when the change did not touch it (a team default changed); Spec is nil when
// the agent had no own profile.
type PrevProfile struct {
	Spec  *domain.ProfileSpec
	Saved bool
}

// RestartHook carries out a restart that a profile change asked for. prev
// lets a failed restart put the agent's own profile back.
type RestartHook func(ctx context.Context, agentID string, prev PrevProfile) error

// OnRestart sets the hook that carries out requested restarts. Call it before
// the service is used.
func (s *ProfileService) OnRestart(hook RestartHook) {
	s.onRestart = hook
}

// RestartHoldHook says whether a profile change that fans out to many agents
// (a team default with apply_immediately) may restart agent now. It returns
// nil when it may, and otherwise the skip to report: the agent is held, or
// its hold lookup failed. It must not change anything.
type RestartHoldHook func(ctx context.Context, agent *domain.Agent) *domain.HoldSkip

// OnRestartHold sets the hook that checks holds before a team profile change
// restarts an agent. Call it before the service is used.
func (s *ProfileService) OnRestartHold(hook RestartHoldHook) {
	s.restartHold = hook
}

// FlowRestartHook restarts an agent through Flow's local agent runtime. An
// empty note means that the agent runs, or will run at its next wake, the
// saved profile; otherwise the note says why it does not yet. An error says
// what state a failed restart left the agent in.
type FlowRestartHook func(ctx context.Context, agentID string) (note string, err error)

// OnFlowRestart sets the hooks of local mode, where Flow runs the agents:
// restart carries out requested restarts and hold is asked before each. They
// are used for every agent that Nexus does not run (see viaFlow). Call it
// before the service is used.
func (s *ProfileService) OnFlowRestart(restart FlowRestartHook, hold RestartHoldHook) {
	s.flowRestart, s.flowHold = restart, hold
}

// viaNexus says whether Hive can replace the agent's VM through Nexus.
func (s *ProfileService) viaNexus(agent *domain.Agent) bool {
	return s.onRestart != nil && agent.NexusVMID != ""
}

// viaFlow says whether Hive restarts the agent through Flow's local runtime.
func (s *ProfileService) viaFlow(agent *domain.Agent) bool {
	return s.flowRestart != nil && !s.viaNexus(agent)
}

// holdSkip asks the hold hook of the agent's route.
func (s *ProfileService) holdSkip(ctx context.Context, agent *domain.Agent) *domain.HoldSkip {
	hook := s.restartHold
	if s.viaFlow(agent) {
		hook = s.flowHold
	}
	if hook == nil {
		return nil
	}
	return hook(ctx, agent)
}

// syncApplied saves the revision of a change made with apply_immediately and
// restarts the agent. A replacement through Nexus is queued; a restart through
// Flow happens right away, and the ImageChange says why it did not, if so. A
// held agent is not restarted, and no restart is requested for it.
func (s *ProfileService) syncApplied(ctx context.Context, agent *domain.Agent, r *domain.ResolvedProfile, prev PrevProfile) (*domain.ResolvedProfile, *ImageChange, error) {
	if !s.viaFlow(agent) {
		r, err := s.syncHook(ctx, agent.ID, r, true, true, true, prev)
		return r, nil, err
	}
	skip := s.holdSkip(ctx, agent)
	r, err := s.syncHook(ctx, agent.ID, r, true, skip == nil, false, prev)
	if err != nil {
		return nil, nil, err
	}
	if skip != nil {
		return r, &ImageChange{NotRestarted: HeldNote(skip)}, nil
	}
	note, err := s.flowRestart(ctx, agent.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("profile saved, but the agent was not restarted: %w", err)
	}
	return r, &ImageChange{NotRestarted: note}, nil
}

// HeldNote says that a hold kept Hive from restarting an agent.
func HeldNote(skip *domain.HoldSkip) string {
	return fmt.Sprintf("agent %s was not restarted (%s): %s; it gets the change at its next restart or wake", skip.AgentName, skip.Label(), skip.Detail)
}

// ownProfile returns the agent's own profile, nil without one.
func (s *ProfileService) ownProfile(ctx context.Context, agentID string) (*domain.ProfileSpec, error) {
	ap, err := s.store.GetAgentProfile(ctx, agentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ap.ProfileSpec, nil
}

// NewProfileService creates a ProfileService.
func NewProfileService(store domain.Store) *ProfileService {
	return &ProfileService{store: store}
}

func (s *ProfileService) loadLayers(ctx context.Context, agent *domain.Agent) (agentP, teamP *domain.ProfileSpec, err error) {
	ap, err := s.store.GetAgentProfile(ctx, agent.ID)
	switch {
	case err == nil:
		agentP = &ap.ProfileSpec
	case !errors.Is(err, domain.ErrNotFound):
		return nil, nil, err
	}
	if agent.TeamID != "" {
		tp, err := s.store.GetTeamProfile(ctx, agent.TeamID)
		switch {
		case err == nil:
			teamP = &tp.ProfileSpec
		case !errors.Is(err, domain.ErrNotFound):
			return nil, nil, err
		}
	}
	return agentP, teamP, nil
}

// computeLayers resolves the profile for the given layers (no revisions).
func (s *ProfileService) computeLayers(ctx context.Context, agentP, teamP *domain.ProfileSpec) (*domain.ResolvedProfile, error) {
	if agentP == nil && teamP == nil {
		return nil, nil
	}
	account, model, _ := domain.MergedSelection(agentP, teamP)
	var acct *domain.ProviderAccount
	var discovered *domain.DiscoveredModel
	if account != "" {
		a, err := s.store.GetProviderAccount(ctx, account)
		if err != nil {
			return nil, err
		}
		acct = a
		models, err := s.store.ListDiscoveredModels(ctx, account)
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			if m.ModelID == model {
				discovered = m
				break
			}
		}
	}
	presets, err := s.store.ListModelPresets(ctx)
	if err != nil {
		return nil, err
	}
	return domain.ComputeProfile(agentP, teamP, acct, presets, discovered)
}

// Compute resolves the agent's effective profile without touching revisions.
func (s *ProfileService) Compute(ctx context.Context, agent *domain.Agent) (*domain.ResolvedProfile, error) {
	agentP, teamP, err := s.loadLayers(ctx, agent)
	if err != nil {
		return nil, err
	}
	return s.computeLayers(ctx, agentP, teamP)
}

// Resolve returns the agent's effective profile with current revisions,
// bumping profile_revision when the resolved content changed since it was
// last recorded. Returns nil when no profile resolves. A profile that fails
// to resolve (dangling preset, invalid merged settings) is logged and
// treated as absent so provisioning keeps working.
func (s *ProfileService) Resolve(ctx context.Context, agent *domain.Agent) (*domain.ResolvedProfile, error) {
	r, err := s.Compute(ctx, agent)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrInvalidProfile) {
			return nil, err
		}
		log.Warn("profile: cannot resolve agent profile", "agent_id", agent.ID, "err", err)
		r = nil
	}
	return s.sync(ctx, agent.ID, r, false, false)
}

func (s *ProfileService) sync(ctx context.Context, agentID string, r *domain.ResolvedProfile, force, restart bool) (*domain.ResolvedProfile, error) {
	return s.syncHook(ctx, agentID, r, force, restart, true, PrevProfile{})
}

// syncHook is sync; hook tells whether a requested restart runs onRestart,
// which gets prev.
func (s *ProfileService) syncHook(ctx context.Context, agentID string, r *domain.ResolvedProfile, force, restart, hook bool, prev PrevProfile) (*domain.ResolvedProfile, error) {
	hash := r.Hash()
	var rev *domain.ProfileRevision
	if !force {
		// Fast path: avoid a write transaction when nothing changed.
		cur, err := s.store.GetProfileRevision(ctx, agentID)
		if err != nil {
			return nil, err
		}
		if cur.ResolvedHash == hash {
			rev = cur
		}
	}
	if rev == nil {
		var err error
		if rev, err = s.store.AdvanceProfileRevision(ctx, agentID, hash, force, restart); err != nil {
			return nil, err
		}
		if restart && hook && s.onRestart != nil {
			if err := s.onRestart(ctx, agentID, prev); err != nil {
				return nil, fmt.Errorf("profile saved, but the agent's replacement was not queued: %w", err)
			}
		}
	}
	if r != nil {
		r.ProfileRevision = rev.ProfileRevision
		r.RestartRequestedRevision = rev.RestartRequestedRevision
	}
	return r, nil
}

// validateRefs checks the spec and that its account/preset exist.
func (s *ProfileService) validateRefs(ctx context.Context, spec *domain.ProfileSpec) error {
	if err := domain.ValidateProfileSpec(spec); err != nil {
		return err
	}
	if spec.Account != "" {
		if _, err := s.store.GetProviderAccount(ctx, spec.Account); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("%w: unknown account %q", domain.ErrInvalidProfile, spec.Account)
			}
			return err
		}
	}
	if spec.Preset != "" {
		if _, err := s.store.GetModelPreset(ctx, spec.Preset); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("%w: unknown preset %q", domain.ErrInvalidProfile, spec.Preset)
			}
			return err
		}
	}
	return nil
}

// SaveAgentProfile stores the agent's profile and bumps its revision
// (restart requested when applyImmediately). The merged result (agent over
// team default) must resolve an account and a model.
func (s *ProfileService) SaveAgentProfile(ctx context.Context, agent *domain.Agent, spec domain.ProfileSpec, applyImmediately bool) (*domain.ResolvedProfile, error) {
	r, _, err := s.saveAgentProfile(ctx, agent, spec, applyImmediately, true)
	return r, err
}

// SaveAgentProfileStaged is SaveAgentProfile that also says what a change
// saved without applyImmediately did about a new image it needs (see
// ImageChange).
func (s *ProfileService) SaveAgentProfileStaged(ctx context.Context, agent *domain.Agent, spec domain.ProfileSpec, applyImmediately bool) (*domain.ResolvedProfile, *ImageChange, error) {
	return s.saveAgentProfile(ctx, agent, spec, applyImmediately, true)
}

// SaveAgentProfileQuietly is SaveAgentProfile without queuing a replacement:
// restart only records the requested restart. The caller replaces the agent
// itself.
func (s *ProfileService) SaveAgentProfileQuietly(ctx context.Context, agent *domain.Agent, spec domain.ProfileSpec, restart bool) (*domain.ResolvedProfile, error) {
	r, _, err := s.saveAgentProfile(ctx, agent, spec, restart, false)
	return r, err
}

// ComputeSpec resolves the profile the agent would have with spec as its own
// profile, without saving anything.
func (s *ProfileService) ComputeSpec(ctx context.Context, agent *domain.Agent, spec *domain.ProfileSpec) (*domain.ResolvedProfile, error) {
	_, teamP, err := s.loadLayers(ctx, agent)
	if err != nil {
		return nil, err
	}
	return s.computeLayers(ctx, spec, teamP)
}

// RestoreAgentProfile puts back an agent's own profile as it was (nil: none)
// without validating it again and without a restart. The current auto switch
// setting stays (see domain.RestoredOwnProfile). The revision follows the
// resolved content.
func (s *ProfileService) RestoreAgentProfile(ctx context.Context, agent *domain.Agent, spec *domain.ProfileSpec) error {
	current, err := s.ownProfile(ctx, agent.ID)
	if err != nil {
		return err
	}
	spec = domain.RestoredOwnProfile(current, spec)
	if spec == nil {
		if err := s.store.DeleteAgentProfile(ctx, agent.ID); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	} else if err := s.store.PutAgentProfile(ctx, &domain.AgentProfile{AgentID: agent.ID, ProfileSpec: *spec}); err != nil {
		return err
	}
	_, err = s.Resolve(ctx, agent)
	return err
}

// ModelUnavailable reports whether the model is no longer offered on the
// account: a complete report left it out, or a hidden preset matches it, also
// when the account does not list the model. Any other unlisted model is fine.
func (s *ProfileService) ModelUnavailable(ctx context.Context, account, model string) (bool, error) {
	if account == "" || model == "" {
		return false, nil
	}
	models, err := s.store.ListDiscoveredModels(ctx, account)
	if err != nil {
		return false, err
	}
	for _, m := range models {
		if m.ModelID == model && m.Unavailable() {
			return true, nil
		}
	}
	return s.modelHidden(ctx, account, model)
}

// modelHidden reports whether any hidden preset matches the model on the
// account's provider.
func (s *ProfileService) modelHidden(ctx context.Context, account, model string) (bool, error) {
	acct, err := s.store.GetProviderAccount(ctx, account)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	presets, err := s.store.ListModelPresets(ctx)
	if err != nil {
		return false, err
	}
	_, _, provider := acct.Effective()
	return domain.ModelHidden(presets, provider, model), nil
}

// refuseNewUnavailable refuses a selection that is newly set (it differs from
// the one before) to a model that is no longer offered on its account.
func (s *ProfileService) refuseNewUnavailable(ctx context.Context, beforeAgent, beforeTeam, afterAgent, afterTeam *domain.ProfileSpec) error {
	acct, model, _ := domain.MergedSelection(afterAgent, afterTeam)
	pa, pm, _ := domain.MergedSelection(beforeAgent, beforeTeam)
	if acct == pa && model == pm {
		return nil
	}
	gone, err := s.ModelUnavailable(ctx, acct, model)
	if err != nil {
		return err
	}
	if gone {
		return fmt.Errorf("%w: model %q is no longer offered on account %q; choose another model", domain.ErrInvalidProfile, model, acct)
	}
	return nil
}

// UnavailableWarnings says when the resolved profile uses a model that is no
// longer offered.
func (s *ProfileService) UnavailableWarnings(ctx context.Context, r *domain.ResolvedProfile) []string {
	if r == nil {
		return nil
	}
	gone, err := s.ModelUnavailable(ctx, r.Account, r.Model)
	if err != nil || !gone {
		return nil
	}
	return []string{fmt.Sprintf("model %q is no longer offered on account %q: choose another model", r.Model, r.Account)}
}

// SpecUnavailableWarnings is UnavailableWarnings for a stored spec (a team
// default profile).
func (s *ProfileService) SpecUnavailableWarnings(ctx context.Context, spec *domain.ProfileSpec) []string {
	if spec == nil {
		return nil
	}
	return s.UnavailableWarnings(ctx, &domain.ResolvedProfile{Account: spec.Account, Model: spec.Model})
}

func (s *ProfileService) saveAgentProfile(ctx context.Context, agent *domain.Agent, spec domain.ProfileSpec, applyImmediately, hook bool) (*domain.ResolvedProfile, *ImageChange, error) {
	if err := s.validateRefs(ctx, &spec); err != nil {
		return nil, nil, err
	}
	_, teamP, err := s.loadLayers(ctx, agent)
	if err != nil {
		return nil, nil, err
	}
	ownBefore, err := s.ownProfile(ctx, agent.ID)
	if err != nil {
		return nil, nil, err
	}
	if spec.Routing.AutoSwitch == nil && ownBefore != nil {
		// Omitted: the setting stays as it is.
		spec.Routing.AutoSwitch = ownBefore.Routing.AutoSwitch.Clone()
	}
	if err := s.validateAutoSwitch(ctx, spec.Routing.AutoSwitch); err != nil {
		return nil, nil, err
	}
	if err := s.refuseNewUnavailable(ctx, ownBefore, teamP, &spec, teamP); err != nil {
		return nil, nil, err
	}
	r, err := s.computeLayers(ctx, &spec, teamP)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil, fmt.Errorf("%w: %v", domain.ErrInvalidProfile, err)
		}
		return nil, nil, err
	}
	if r == nil {
		return nil, nil, fmt.Errorf("%w: profile must select an account and a model (directly or via the team default)", domain.ErrInvalidProfile)
	}
	if err := domain.ValidateOwnSettings(r.AccountKind, spec.Settings); err != nil {
		return nil, nil, err
	}
	if applyImmediately && hook {
		prior, _ := s.computeLayers(ctx, ownBefore, teamP)
		if err := s.refuseUnswitchable(ctx, agent, prior, r); err != nil {
			return nil, nil, err
		}
	}
	if applyImmediately && hook && s.preflight != nil {
		if err := s.preflight(ctx, agent, r); err != nil {
			return nil, nil, err
		}
	}
	// The profile resolved before the change, to tell whether it needs a new
	// image (one that does not resolve is treated as none).
	var before *domain.ResolvedProfile
	if !applyImmediately && hook {
		before, _ = s.computeLayers(ctx, ownBefore, teamP)
	}
	var prev PrevProfile
	if applyImmediately && hook {
		if prev.Spec, err = s.ownProfile(ctx, agent.ID); err != nil {
			return nil, nil, err
		}
		prev.Saved = true
	}
	if err := s.store.PutAgentProfile(ctx, &domain.AgentProfile{AgentID: agent.ID, ProfileSpec: spec}); err != nil {
		return nil, nil, err
	}
	// An agent without a profile of its own differs from one with an empty
	// profile in nothing it runs on: both follow the team default.
	stored := ownBefore
	if stored == nil {
		stored = &domain.ProfileSpec{}
	}
	if !applyImmediately && domain.OwnProfileHash(stored) == domain.OwnProfileHash(&spec) &&
		!reflect.DeepEqual(stored.Routing.AutoSwitch, spec.Routing.AutoSwitch) {
		// Only the auto switch setting differs: not a profile change, so no revision bump and no restart.
		// Resolve bumps the revision only when the resolved content changed.
		r, err := s.Resolve(ctx, agent)
		return r, nil, err
	}
	if applyImmediately && hook {
		return s.syncApplied(ctx, agent, r, prev)
	}
	if !hook {
		r, err := s.syncHook(ctx, agent.ID, r, true, applyImmediately, hook, prev)
		return r, nil, err
	}
	return s.syncStaged(ctx, agent, before, r)
}

// DeleteAgentProfile removes the agent's own profile (the team default, if
// any, then applies) and bumps the revision.
func (s *ProfileService) DeleteAgentProfile(ctx context.Context, agent *domain.Agent, applyImmediately bool) (*domain.ResolvedProfile, error) {
	r, _, err := s.DeleteAgentProfileStaged(ctx, agent, applyImmediately)
	return r, err
}

// DeleteAgentProfileStaged is DeleteAgentProfile that also says what a change
// without applyImmediately did about a new image it needs (see ImageChange).
func (s *ProfileService) DeleteAgentProfileStaged(ctx context.Context, agent *domain.Agent, applyImmediately bool) (*domain.ResolvedProfile, *ImageChange, error) {
	var before *domain.ResolvedProfile
	if !applyImmediately {
		before, _ = s.Compute(ctx, agent)
	}
	var prev PrevProfile
	if applyImmediately {
		_, teamP, err := s.loadLayers(ctx, agent)
		if err != nil {
			return nil, nil, err
		}
		// The profile the agent restarts with; one that does not resolve
		// is treated as none, as below.
		next, err := s.computeLayers(ctx, nil, teamP)
		if err != nil && !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrInvalidProfile) {
			return nil, nil, err
		}
		if err != nil {
			next = nil
		}
		prior, _ := s.Compute(ctx, agent)
		if err := s.refuseUnswitchable(ctx, agent, prior, next); err != nil {
			return nil, nil, err
		}
		if s.preflight != nil {
			if err := s.preflight(ctx, agent, next); err != nil {
				return nil, nil, err
			}
		}
		if prev.Spec, err = s.ownProfile(ctx, agent.ID); err != nil {
			return nil, nil, err
		}
		prev.Saved = true
	}
	if err := s.store.DeleteAgentProfile(ctx, agent.ID); err != nil {
		return nil, nil, err
	}
	r, err := s.Compute(ctx, agent)
	if err != nil && !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrInvalidProfile) {
		return nil, nil, err
	}
	if err != nil {
		r = nil
	}
	if applyImmediately {
		return s.syncApplied(ctx, agent, r, prev)
	}
	if r == nil {
		r, err := s.syncHook(ctx, agent.ID, r, true, false, true, prev)
		return r, nil, err
	}
	return s.syncStaged(ctx, agent, before, r)
}

// TeamRestarts is what a team profile change with apply_immediately could not
// do for the team's agents.
type TeamRestarts struct {
	// Held lists the agents not restarted because of a hold.
	Held []domain.HoldSkip
	// Warnings say, per agent, why a restart through Flow failed or could not
	// be confirmed.
	Warnings []string
}

// SaveTeamProfile stores the team default profile and re-syncs the
// revisions of every agent in the team whose resolved profile changed. With
// applyImmediately it returns the agents it did not restart because of a hold
// (see resyncTeam).
func (s *ProfileService) SaveTeamProfile(ctx context.Context, teamID string, spec domain.ProfileSpec, applyImmediately bool) (TeamRestarts, error) {
	if err := s.validateRefs(ctx, &spec); err != nil {
		return TeamRestarts{}, err
	}
	if spec.Account == "" || spec.Model == "" {
		return TeamRestarts{}, fmt.Errorf("%w: team default profile requires account and model", domain.ErrInvalidProfile)
	}
	if spec.Routing.AutoSwitch != nil {
		return TeamRestarts{}, fmt.Errorf("%w: auto_switch is a setting of agent profiles only, not of a team default", domain.ErrInvalidProfile)
	}
	var teamBefore *domain.ProfileSpec
	if tp, err := s.store.GetTeamProfile(ctx, teamID); err == nil {
		teamBefore = &tp.ProfileSpec
	} else if !errors.Is(err, domain.ErrNotFound) {
		return TeamRestarts{}, err
	}
	if err := s.refuseNewUnavailable(ctx, nil, teamBefore, nil, &spec); err != nil {
		return TeamRestarts{}, err
	}
	if r, err := s.computeLayers(ctx, nil, &spec); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return TeamRestarts{}, fmt.Errorf("%w: %v", domain.ErrInvalidProfile, err)
		}
		return TeamRestarts{}, err
	} else if r == nil {
		return TeamRestarts{}, fmt.Errorf("%w: team default profile does not resolve", domain.ErrInvalidProfile)
	} else if err := domain.ValidateOwnSettings(r.AccountKind, spec.Settings); err != nil {
		return TeamRestarts{}, err
	}
	if err := s.store.PutTeamProfile(ctx, &domain.TeamProfile{TeamID: teamID, ProfileSpec: spec}); err != nil {
		return TeamRestarts{}, err
	}
	return s.resyncTeam(ctx, teamID, applyImmediately)
}

// DeleteTeamProfile removes the team default profile and re-syncs revisions;
// it returns what SaveTeamProfile does.
func (s *ProfileService) DeleteTeamProfile(ctx context.Context, teamID string, applyImmediately bool) (TeamRestarts, error) {
	if err := s.store.DeleteTeamProfile(ctx, teamID); err != nil {
		return TeamRestarts{}, err
	}
	return s.resyncTeam(ctx, teamID, applyImmediately)
}

// resyncTeam re-syncs the revisions of the team's agents. With restart, an
// agent whose resolved profile changed is restarted, unless the restartHold
// hook finds it held or cannot tell: that agent's revision still moves (the
// team default changed for it too), but no restart is requested and nothing
// is queued for it, and it is returned. It is picked up by a later change or
// its next start; Hive never restarts it by itself once the hold is released.
// One agent's hold never affects the others, and neither does a failed restart
// through Flow. Those restarts run after all revisions moved, a few at a time,
// so that one slow stop does not hold up the team.
func (s *ProfileService) resyncTeam(ctx context.Context, teamID string, restart bool) (TeamRestarts, error) {
	agents, err := s.store.ListAgents(ctx, teamID)
	if err != nil {
		return TeamRestarts{}, err
	}
	var out TeamRestarts
	var viaFlow []*domain.Agent
	for _, a := range agents {
		r, err := s.Compute(ctx, a)
		if err != nil {
			if !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrInvalidProfile) {
				return out, err
			}
			r = nil
		}
		restartA := restart
		if restart {
			cur, err := s.store.GetProfileRevision(ctx, a.ID)
			if err != nil {
				return out, err
			}
			// Asked only when the agent would be restarted, right before.
			if cur.ResolvedHash != r.Hash() {
				if skip := s.holdSkip(ctx, a); skip != nil {
					restartA = false
					out.Held = append(out.Held, *skip)
					log.Info("audit", "actor", callerName(ctx), "action", "agent.profile_restart.held", "agent_id", a.ID,
						"team_id", teamID, "hold_check", skip.Check, "hold_id", skip.HoldID)
				} else if s.viaFlow(a) {
					viaFlow = append(viaFlow, a)
				}
			}
		}
		if _, err := s.sync(ctx, a.ID, r, false, restartA); err != nil {
			return out, err
		}
	}
	out.Warnings = s.restartAll(ctx, viaFlow)
	return out, nil
}

// flowRestartsAtOnce bounds how many agents a team change restarts through
// Flow at the same time.
const flowRestartsAtOnce = 4

// restartAll restarts agents through Flow and returns why some were not, in
// the order of agents.
func (s *ProfileService) restartAll(ctx context.Context, agents []*domain.Agent) []string {
	notes := make([]string, len(agents))
	slots := make(chan struct{}, flowRestartsAtOnce)
	// A caller that goes away must not leave half of the team unrestarted.
	ctx = context.WithoutCancel(ctx)
	var wg sync.WaitGroup
	for i, a := range agents {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			note, err := s.flowRestart(ctx, a.ID)
			if err != nil {
				note = fmt.Sprintf("agent %s was not restarted: %v", a.Name, err)
			}
			notes[i] = note
		})
	}
	wg.Wait()
	return slices.DeleteFunc(notes, func(n string) bool { return n == "" })
}

// ResolveCandidates returns the policy-filtered, deterministically ordered
// account/model candidates the agent's work may be dispatched to. model, when
// set, overrides the canonical model of the merged routing policy. Without a
// canonical model the agent's pinned profile is the only candidate (none when
// no profile resolves). Hive stays quota-blind: ordering is policy order
// only; Allot picks among the candidates.
func (s *ProfileService) ResolveCandidates(ctx context.Context, agent *domain.Agent, model string) (*domain.RoutingCandidates, error) {
	if model != "" {
		if err := domain.ValidateModelID(model); err != nil {
			return nil, fmt.Errorf("model: %w", err)
		}
	}
	agentP, teamP, err := s.loadLayers(ctx, agent)
	if err != nil {
		return nil, err
	}
	policy := domain.MergedRouting(agentP, teamP)
	out := &domain.RoutingCandidates{
		AgentID:        agent.ID,
		Strategy:       policy.EffectiveStrategy(),
		AvoidColdStart: policy.AvoidColdStart,
		Candidates:     []domain.RoutingCandidate{},
	}
	canonical := model
	if canonical == "" {
		canonical = policy.CanonicalModel
	}
	if canonical == "" {
		return s.pinnedCandidate(ctx, agent, out)
	}
	out.CanonicalModel = canonical

	accounts, err := s.store.ListProviderAccounts(ctx)
	if err != nil {
		return nil, err
	}
	presets, err := s.store.ListModelPresets(ctx)
	if err != nil {
		return nil, err
	}
	pinnedAccount, pinnedModel, _ := domain.MergedSelection(agentP, teamP)
	if agentP == nil && teamP == nil {
		// No profile at all: candidates get the catalog and preset settings.
		agentP = &domain.ProfileSpec{}
	}
	for _, acct := range accounts {
		if !policy.AccountRoutable(acct) {
			continue
		}
		_, _, provider := acct.Effective()
		models, err := s.store.ListDiscoveredModels(ctx, acct.Name)
		if err != nil {
			return nil, err
		}
		for _, m := range models {
			if m.EffectiveCanonicalModel() != canonical || m.Unavailable() {
				continue
			}
			if domain.ModelHidden(presets, provider, m.ModelID) {
				continue
			}
			// An explicit preset belongs to the pinned selection: other
			// candidates auto-match theirs.
			keepPreset := acct.Name == pinnedAccount && m.ModelID == pinnedModel
			r, err := domain.ComputeProfile(retarget(agentP, acct.Name, m.ModelID, keepPreset),
				retarget(teamP, acct.Name, m.ModelID, keepPreset), acct, presets, m)
			if err != nil || r == nil {
				if err != nil && !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrInvalidProfile) {
					return nil, err
				}
				log.Warn("profile: skipping routing candidate", "agent_id", agent.ID, "account", acct.Name, "model", m.ModelID, "err", err)
				continue
			}
			out.Candidates = append(out.Candidates, domain.NewRoutingCandidate(acct, r, m.AllotGroup, s.authShare))
		}
	}
	domain.SortCandidates(out.Candidates, policy.AllowedAccounts)
	return out, nil
}

// pinnedCandidate fills out with the agent's pinned profile as the only
// candidate. The pinned account is used even when it is not routable.
func (s *ProfileService) pinnedCandidate(ctx context.Context, agent *domain.Agent, out *domain.RoutingCandidates) (*domain.RoutingCandidates, error) {
	r, err := s.Compute(ctx, agent)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrInvalidProfile) {
			return nil, err
		}
		log.Warn("profile: cannot resolve agent profile", "agent_id", agent.ID, "err", err)
		return out, nil
	}
	if r == nil {
		return out, nil
	}
	acct, err := s.store.GetProviderAccount(ctx, r.Account)
	if err != nil {
		return nil, err
	}
	out.CanonicalModel = r.Model
	group := ""
	models, err := s.store.ListDiscoveredModels(ctx, r.Account)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		if m.ModelID == r.Model {
			out.CanonicalModel = m.EffectiveCanonicalModel()
			group = m.AllotGroup
			break
		}
	}
	out.Candidates = append(out.Candidates, domain.NewRoutingCandidate(acct, r, group, s.authShare))
	return out, nil
}

// retarget returns a copy of spec selecting account and model (nil stays
// nil), without its explicit preset unless keepPreset.
func retarget(spec *domain.ProfileSpec, account, model string, keepPreset bool) *domain.ProfileSpec {
	if spec == nil {
		return nil
	}
	c := *spec
	c.Account, c.Model = account, model
	if !keepPreset {
		c.Preset = ""
	}
	return &c
}

// Applied returns the agent's last recorded applied profile (nil: unknown).
// When observe is set and the record is missing or older than prof's
// revision, the agent's running VM is asked once (best effort, bounded).
func (s *ProfileService) Applied(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile, observe bool) (*domain.AppliedProfile, error) {
	a, err := s.store.GetAppliedProfile(ctx, agent.ID)
	if err != nil {
		return nil, err
	}
	if !observe || s.observe == nil || agent.NexusVMID == "" {
		return a, nil
	}
	if a != nil && a.Revision >= targetRevisionOf(prof) {
		return a, nil
	}
	if seen := s.observe(ctx, agent, prof); seen != nil {
		return seen, nil
	}
	return a, nil
}

func targetRevisionOf(p *domain.ResolvedProfile) int64 {
	if p == nil {
		return 0
	}
	return p.ProfileRevision
}

// ImageChange is what a profile change saved without apply_immediately did
// about a runtime or ACP harness change, which the running agent cannot pick
// up at a turn boundary: it needs a new image, so a replacement.
type ImageChange struct {
	// Reasons say what changes ("runtime changes from x to y"); empty when
	// the change needs no new image.
	Reasons []string
	// Queued is set when Hive queued a graceful replacement by itself. The
	// replacement restarts an awake agent after its current turn and switches
	// a sleeping one without waking it.
	Queued bool
	// Pending says why the change waits instead, when it was not queued.
	Pending string
	// Blocked is set when the agent cannot switch at all (no replacement
	// route, and its image does not serve the new runtime): Reasons then
	// name the host limit and Pending is empty.
	Blocked bool
	// NotRestarted says why a restart through Flow that apply_immediately
	// asked for did not happen or could not be confirmed. The other fields
	// are then unset.
	NotRestarted string
}

// imageChange is one difference that needs a new image.
type imageChange struct {
	// harness is set for an ACP harness change, unset for a runtime change.
	harness bool
	text    string
}

// imageChanges lists what in after needs a new image compared with the
// previously resolved profile before and with what the agent last reported
// running. An ACP harness change is left out for an agent that Hive cannot
// replace when its running image serves adjutant-acp: it switches in place.
func (s *ProfileService) imageChanges(ctx context.Context, agent *domain.Agent, before, after *domain.ResolvedProfile) []string {
	inPlace := false
	if after != nil && !s.HasReplacementRoute(agent) {
		if a, err := s.store.GetAppliedProfile(ctx, agent.ID); err == nil {
			inPlace = servesRuntime(ServedRuntimes(a), after.Runtime)
		}
	}
	var out []string
	for _, c := range s.imageChangeList(ctx, agent, before, after) {
		if c.harness && inPlace {
			continue
		}
		out = append(out, c.text)
	}
	return out
}

func (s *ProfileService) imageChangeList(ctx context.Context, agent *domain.Agent, before, after *domain.ResolvedProfile) []imageChange {
	if after == nil {
		return nil
	}
	type ref struct{ runtime, harness string }
	refs := []ref{}
	if before != nil {
		refs = append(refs, ref{before.Runtime, before.Harness})
	}
	if a, err := s.store.GetAppliedProfile(ctx, agent.ID); err == nil && a != nil && a.Runtime != "" {
		refs = append(refs, ref{a.Runtime, a.Harness})
	}
	var out []imageChange
	runtimeSeen, harnessSeen := false, false
	for _, r := range refs {
		switch {
		case !domain.RuntimesEquivalent(r.runtime, after.Runtime):
			if !runtimeSeen {
				out = append(out, imageChange{text: fmt.Sprintf("runtime changes from %s to %s", r.runtime, after.Runtime)})
				runtimeSeen = true
			}
		// An unreported harness ("") is unknown, not a change.
		case r.harness != "" && r.harness != after.Harness && domain.RuntimesEquivalent(after.Runtime, runtimeACP):
			if !harnessSeen {
				out = append(out, imageChange{harness: true, text: fmt.Sprintf("ACP harness changes from %s to %s", r.harness, orNone(after.Harness))})
				harnessSeen = true
			}
		}
	}
	return out
}

// HasReplacementRoute says whether Hive can replace the agent with a new
// image: it has a VM of its own (nexus_vm_id) and Nexus is configured, or
// Flow's local runtime runs it. Such an agent can switch to any runtime.
func (s *ProfileService) HasReplacementRoute(agent *domain.Agent) bool {
	return s.viaNexus(agent) || s.viaFlow(agent)
}

// ServedRuntimes returns the runtimes the agent's running image serves, from
// its last applied-profile report: the runtimes it listed or, for older
// runners that list none, only the runtime it reported. nil when unknown.
func ServedRuntimes(a *domain.AppliedProfile) []string {
	if a == nil {
		return nil
	}
	if len(a.Runtimes) > 0 {
		return a.Runtimes
	}
	if a.Runtime != "" {
		return []string{a.Runtime}
	}
	return nil
}

func servesRuntime(served []string, runtime string) bool {
	for _, r := range served {
		if domain.RuntimesEquivalent(r, runtime) {
			return true
		}
	}
	return false
}

// hostLimit says why Hive cannot replace the agent with a new image.
func (s *ProfileService) hostLimit(agent *domain.Agent) string {
	if s.onRestart == nil {
		return fmt.Sprintf("Hive cannot replace agent %s with a new image (no Nexus configured)", agent.Name)
	}
	return fmt.Sprintf("agent %s has no VM of its own (no nexus_vm_id), so Hive cannot replace it with a new image", agent.Name)
}

// switchBlockers lists the changes in after (compared with before and with
// what the agent last reported running) that the agent cannot take: it has no
// replacement route, and its running image does not serve the new runtime. An
// image that serves adjutant-acp switches ACP harnesses in place. Each entry
// names the change and the agent's host limit. Empty when the agent can
// switch, or when it never reported what it runs.
func (s *ProfileService) switchBlockers(ctx context.Context, agent *domain.Agent, before, after *domain.ResolvedProfile) []string {
	if after == nil || s.HasReplacementRoute(agent) {
		return nil
	}
	changes := s.imageChangeList(ctx, agent, before, after)
	if len(changes) == 0 {
		return nil
	}
	var served []string
	if a, err := s.store.GetAppliedProfile(ctx, agent.ID); err == nil {
		served = ServedRuntimes(a)
	}
	if len(served) == 0 || servesRuntime(served, after.Runtime) {
		// An agent that never reported what it runs has not started yet:
		// Hive cannot tell, and its first start picks the profile up.
		return nil
	}
	var out []string
	for _, c := range changes {
		out = append(out, c.text+"; "+s.switchLimit(agent, after.Runtime, served))
	}
	return out
}

// switchLimit explains why the agent cannot switch to runtime.
func (s *ProfileService) switchLimit(agent *domain.Agent, runtime string, served []string) string {
	return fmt.Sprintf("%s, and its running image serves only %s, not %s: change the image on the agent's host, or keep a runtime it serves",
		s.hostLimit(agent), strings.Join(served, ", "), runtime)
}

// refuseUnswitchable refuses a change applied immediately that changes the
// runtime or the ACP harness of an agent that cannot switch (see
// switchBlockers): restarting it would not run the new profile.
func (s *ProfileService) refuseUnswitchable(ctx context.Context, agent *domain.Agent, before, after *domain.ResolvedProfile) error {
	if blockers := s.switchBlockers(ctx, agent, before, after); len(blockers) > 0 {
		return fmt.Errorf("%w: %s; nothing was saved (saving without apply_immediately keeps the change pending)",
			domain.ErrRuntimeNotSwitchable, strings.Join(blockers, "; "))
	}
	return nil
}

// syncStaged saves the revision of a change made without apply_immediately.
// When the change needs a new image and Hive can replace agents, it requests
// the restart and queues a graceful replacement, as apply_immediately does
// but without the preflight refusal: the replacement checks the image, the
// credential and holds itself, and a failed one leaves the saved profile in
// place, pending with the replacement's reason, so it can be retried. Agents
// without a VM of their own, or switched off, get it at their next start, and
// agents that Flow's local runtime runs at their next restart or wake.
func (s *ProfileService) syncStaged(ctx context.Context, agent *domain.Agent, before, r *domain.ResolvedProfile) (*domain.ResolvedProfile, *ImageChange, error) {
	change := &ImageChange{Reasons: s.imageChanges(ctx, agent, before, r)}
	if len(change.Reasons) == 0 {
		if reason := s.failedChange(ctx, agent); reason != "" {
			change.Reasons = []string{reason}
		}
	}
	replace := len(change.Reasons) > 0 && s.viaNexus(agent) && agent.Switch.Enabled
	r, err := s.syncHook(ctx, agent.ID, r, true, replace, false, PrevProfile{})
	if err != nil {
		return nil, nil, err
	}
	if len(change.Reasons) == 0 {
		return r, change, nil
	}
	if blockers := s.switchBlockers(ctx, agent, before, r); len(blockers) > 0 {
		// Waiting for a restart would not help: say why it cannot switch.
		change.Reasons = blockers
		change.Blocked = true
		return r, change, nil
	}
	switch {
	case s.viaFlow(agent):
		change.Pending = "the agent switches at its next restart or wake (Apply immediately restarts it now)"
	case s.onRestart == nil:
		change.Pending = "Hive cannot restart agents (no Nexus); the agent gets the new image at its next start"
	case agent.NexusVMID == "":
		change.Pending = "the agent has no VM of its own; it gets the new image at its next start"
	case !agent.Switch.Enabled:
		change.Pending = "the agent is switched off; it gets the new image when it is switched on"
	default:
		// The profile stays saved either way: no previous profile to restore.
		if err := s.onRestart(ctx, agent.ID, PrevProfile{}); err != nil {
			log.Warn("profile: automatic replacement not queued", "agent_id", agent.ID, "err", err)
			change.Pending = "the replacement could not be queued: " + err.Error()
		} else {
			change.Queued = true
		}
	}
	return r, change, nil
}

// failedChange says when the agent's last replacement for a profile change
// failed and left the saved profile pending (it kept the profile instead of
// restoring the previous one), and the agent has not reported running it
// since: saving again retries the replacement. "" otherwise.
func (s *ProfileService) failedChange(ctx context.Context, agent *domain.Agent) string {
	rs, err := s.store.ListAgentReplacements(ctx, agent.ID, 1)
	if err != nil || len(rs) == 0 {
		return ""
	}
	last := rs[0]
	if last.State != domain.ReplacementFailed || last.Source != domain.ReplacementSourceProfile || last.PrevProfileSaved {
		return ""
	}
	if a, err := s.store.GetAppliedProfile(ctx, agent.ID); err == nil && a != nil && a.Revision >= last.TargetRevision {
		return ""
	}
	return "the last replacement failed and the agent does not run the saved profile yet"
}

// StagingWarnings explains why a change saved without apply_immediately will
// not reach the running agent at its next turn: the runtime or the ACP harness
// changes (from the previously resolved profile before, or from what the agent
// last reported running), or the agent's running VM reports that the new
// credential_ref is not mounted. Such changes need a replacement. The checks
// are best effort and never fail the save.
func (s *ProfileService) StagingWarnings(ctx context.Context, agent *domain.Agent, before, after *domain.ResolvedProfile) []string {
	if after == nil {
		return nil
	}
	var warnings []string
	if !s.HasReplacementRoute(agent) {
		warnings = s.switchBlockers(ctx, agent, before, after)
	}
	if len(warnings) == 0 {
		for _, w := range s.imageChanges(ctx, agent, before, after) {
			warnings = append(warnings, w+stagingTail)
		}
	}
	return append(warnings, s.CredentialWarnings(ctx, agent, after)...)
}

const stagingTail = "; the running agent stays on its current profile until it is replaced (Apply immediately or Replace)"

// CredentialWarnings is the part of StagingWarnings about the credential:
// the agent's running VM reports that after's credential_ref is not mounted.
func (s *ProfileService) CredentialWarnings(ctx context.Context, agent *domain.Agent, after *domain.ResolvedProfile) []string {
	if after == nil || s.stagingWarning == nil {
		return nil
	}
	if msg := s.stagingWarning(ctx, agent, after); msg != "" {
		return []string{msg + stagingTail}
	}
	return nil
}

const runtimeACP = "adjutant-acp"

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// validateAutoSwitch checks that every listed account exists and offers the
// listed model. An account whose models Hive does not know accepts any model.
func (s *ProfileService) validateAutoSwitch(ctx context.Context, a *domain.AutoSwitch) error {
	if a == nil {
		return nil
	}
	for _, e := range a.Accounts {
		if _, err := s.store.GetProviderAccount(ctx, e.Account); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("%w: auto_switch: unknown account %q", domain.ErrInvalidProfile, e.Account)
			}
			return err
		}
		if e.Model == "" {
			continue
		}
		models, err := s.store.ListDiscoveredModels(ctx, e.Account)
		if err != nil {
			return err
		}
		offered := len(models) == 0
		for _, m := range models {
			if m.ModelID == e.Model && !m.Unavailable() {
				offered = true
			}
		}
		if offered {
			gone, err := s.modelHidden(ctx, e.Account, e.Model)
			if err != nil {
				return err
			}
			offered = !gone
		}
		if !offered {
			return fmt.Errorf("%w: auto_switch: account %q does not offer model %q", domain.ErrInvalidProfile, e.Account, e.Model)
		}
	}
	return nil
}
