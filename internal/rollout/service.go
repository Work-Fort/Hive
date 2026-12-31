// SPDX-License-Identifier: Apache-2.0
package rollout

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Store is the persistence used by the Service.
type Store interface {
	domain.RolloutStore
	GetAgent(ctx context.Context, id string) (*domain.Agent, error)
	ListAgents(ctx context.Context, teamID string) ([]*domain.Agent, error)
	LookupAgentByName(ctx context.Context, name string) (*domain.Agent, error)
	GetTeam(ctx context.Context, id string) (*domain.Team, error)
	LookupTeamByName(ctx context.Context, name string) (*domain.Team, error)
	GetAgentProfile(ctx context.Context, agentID string) (*domain.AgentProfile, error)
	GetProviderAccount(ctx context.Context, name string) (*domain.ProviderAccount, error)
	GetAgentPause(ctx context.Context, agentID string) (domain.AgentPause, error)
	GetAppliedProfile(ctx context.Context, agentID string) (*domain.AppliedProfile, error)
	ListProviderAccounts(ctx context.Context) ([]*domain.ProviderAccount, error)
	ListDiscoveredModels(ctx context.Context, account string) ([]*domain.DiscoveredModel, error)
	GetModelPreset(ctx context.Context, name string) (*domain.ModelPreset, error)
	ListModelPresets(ctx context.Context) ([]*domain.ModelPreset, error)
	GetToolSet(ctx context.Context, name string) (*domain.ToolSet, error)
	ListAgentReplacements(ctx context.Context, agentID string, limit int) ([]*domain.AgentReplacement, error)
}

// Profiles resolves and saves agent profiles (see daemon.ProfileService).
type Profiles interface {
	Compute(ctx context.Context, agent *domain.Agent) (*domain.ResolvedProfile, error)
	ComputeSpec(ctx context.Context, agent *domain.Agent, spec *domain.ProfileSpec) (*domain.ResolvedProfile, error)
	SaveAgentProfileQuietly(ctx context.Context, agent *domain.Agent, spec domain.ProfileSpec, restart bool) (*domain.ResolvedProfile, error)
	RestoreAgentProfile(ctx context.Context, agent *domain.Agent, spec *domain.ProfileSpec) error
}

// Replacer queues agent replacements (see replace.Service).
type Replacer interface {
	Request(ctx context.Context, agent *domain.Agent, actor, source string) (*domain.AgentReplacement, error)
	// RequestWithPrevProfile is Request for a change of the agent's own
	// profile: a rollback of the replacement restores prev with the VM.
	RequestWithPrevProfile(ctx context.Context, agent *domain.Agent, actor, source string, prev *domain.ProfileSpec) (*domain.AgentReplacement, error)
}

// Credentials checks that a profile's credential is mounted in an agent's
// running VM (see replace.Service.PreflightCredential).
type Credentials interface {
	PreflightCredential(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error
}

// Sleeper says whether an agent's VM is stopped on purpose (see
// replace.Service.Asleep). Such an agent is switched while it sleeps and is
// never started.
type Sleeper interface {
	Asleep(ctx context.Context, agent *domain.Agent) bool
}

// Holds looks up an agent's open hold in Flow (see flow.HoldClient). Hive
// never stores, creates or releases a hold.
type Holds interface {
	ActiveHold(ctx context.Context, agentID string) domain.HoldResult
}

// Config configures a Service.
type Config struct {
	Store    Store
	Profiles Profiles
	// Replace is nil when Hive has no Nexus: agents then only get their
	// profile.
	Replace Replacer
	// Credentials, if set, checks an agent's credential before its profile is
	// changed and it is restarted.
	Credentials Credentials
	// Holds, if set, is asked right before each agent's profile is changed:
	// an agent that Flow holds, or whose hold lookup fails, is skipped and
	// left unchanged (see holdSkip).
	Holds Holds
	// Sleep, if set, lets the preview say which agents are asleep.
	Sleep Sleeper
	// Images returns the images of each runtime, for the preview only. Nil:
	// none are known, and the preview does not check them.
	Images func(ctx context.Context) map[string]map[string]string
	NewID  func() string
	// Interval is how often a running rollout looks at its agent.
	Interval time.Duration
}

// Service creates rollouts and works off the active one.
type Service struct {
	Config
	kick chan struct{}
	// mu keeps requests from interleaving with a step of the worker.
	mu sync.Mutex
}

// New creates a Service.
func New(cfg Config) *Service {
	if cfg.Interval <= 0 {
		cfg.Interval = 5 * time.Second
	}
	return &Service{Config: cfg, kick: make(chan struct{}, 1)}
}

func (s *Service) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Create plans req and, unless the plan needs a confirmation it did not get,
// starts the rollout. It returns the plan also when it refuses.
func (s *Service) Create(ctx context.Context, req Request) (*Plan, *domain.AccountRollout, error) {
	p, err := s.Plan(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if p.AllOnOneAccount && !req.Confirm {
		return p, nil, fmt.Errorf("%w: %s Confirm to start it anyway.", ErrConfirmationRequired, p.DangerMessage())
	}
	switched, updated, _ := p.Counts()
	if switched+updated == 0 {
		return p, nil, invalid("no agent needs to be switched")
	}
	r := &domain.AccountRollout{
		ID: s.NewID(), State: domain.RolloutRunning, Account: p.Account, Model: p.Model, Preset: p.Preset,
		Scope: p.Scope, TeamID: p.TeamID, Actor: req.Actor, Confirmed: p.AllOnOneAccount, Auto: req.Auto,
	}
	for _, a := range p.Agents {
		ra := a.RolloutAgent
		r.Agents = append(r.Agents, &ra)
	}
	s.mu.Lock()
	err = s.Store.CreateAccountRollout(ctx, r)
	s.mu.Unlock()
	if err != nil {
		return p, nil, err
	}
	audit("account_rollout.create", r, "switch", switched, "update", updated, "agents", len(r.Agents))
	s.wake()
	return p, r, nil
}

// Get returns a rollout; id "active" (or empty) is the active one.
func (s *Service) Get(ctx context.Context, id string) (*domain.AccountRollout, error) {
	if id == "" || id == "active" {
		r, err := s.Store.GetActiveAccountRollout(ctx)
		if errors.Is(err, domain.ErrNotFound) {
			return nil, fmt.Errorf("%w: no account rollout is active", domain.ErrNotFound)
		}
		return r, err
	}
	return s.Store.GetAccountRollout(ctx, id)
}

// change loads the rollout, applies fn and saves it, retrying when the worker
// changed it in between.
func (s *Service) change(ctx context.Context, id string, fn func(r *domain.AccountRollout) error) (*domain.AccountRollout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for range 3 {
		r, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := fn(r); err != nil {
			return nil, err
		}
		err = s.Store.UpdateAccountRollout(ctx, r)
		if errors.Is(err, domain.ErrRolloutConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.wake()
		return s.Store.GetAccountRollout(ctx, r.ID)
	}
	return nil, fmt.Errorf("%w: the rollout keeps changing; try again", domain.ErrRolloutConflict)
}

func notActive(r *domain.AccountRollout) error {
	return fmt.Errorf("%w: rollout %s is %s", domain.ErrRolloutConflict, r.ID, r.State)
}

// Pause starts no further agent; one that is switching finishes.
func (s *Service) Pause(ctx context.Context, id, actor string) (*domain.AccountRollout, error) {
	return s.change(ctx, id, func(r *domain.AccountRollout) error {
		switch r.State {
		case domain.RolloutPaused:
			return nil
		case domain.RolloutRunning:
			r.State, r.Message = domain.RolloutPaused, "Paused by "+orSomeone(actor)+"."
			audit("account_rollout.pause", r, "by", actor)
			return nil
		}
		return notActive(r)
	})
}

// Resume continues a paused rollout and tries failed agents again.
func (s *Service) Resume(ctx context.Context, id, actor string) (*domain.AccountRollout, error) {
	return s.change(ctx, id, func(r *domain.AccountRollout) error {
		switch r.State {
		case domain.RolloutRunning:
			return nil
		case domain.RolloutPaused:
		default:
			return notActive(r)
		}
		for _, a := range r.Agents {
			if a.Status == domain.RolloutAgentFailed {
				a.Status, a.Reason, a.ReplacementID = domain.RolloutAgentWaiting, "", ""
				if err := s.Store.UpdateRolloutAgent(ctx, a); err != nil {
					return err
				}
			}
		}
		r.State, r.Message = domain.RolloutRunning, ""
		audit("account_rollout.resume", r, "by", actor)
		return nil
	})
}

// Cancel leaves the agents that were not switched yet unchanged. An agent that
// is switching finishes first.
func (s *Service) Cancel(ctx context.Context, id, actor string) (*domain.AccountRollout, error) {
	return s.change(ctx, id, func(r *domain.AccountRollout) error {
		switch r.State {
		case domain.RolloutCancelling, domain.RolloutCancelled:
			return nil
		case domain.RolloutRunning, domain.RolloutPaused:
		default:
			return notActive(r)
		}
		r.Message = "Cancelled by " + orSomeone(actor) + "."
		audit("account_rollout.cancel", r, "by", actor)
		for _, a := range r.Agents {
			if a.Status.InProgress() {
				r.State = domain.RolloutCancelling
				return nil
			}
		}
		return s.cancelRest(ctx, r)
	})
}

// cancelRest marks the remaining agents cancelled and ends r.
func (s *Service) cancelRest(ctx context.Context, r *domain.AccountRollout) error {
	for _, a := range r.Agents {
		if a.Status == domain.RolloutAgentWaiting || a.Status == domain.RolloutAgentFailed {
			if a.Status == domain.RolloutAgentWaiting {
				a.Reason = "The rollout was cancelled."
			}
			a.Status = domain.RolloutAgentCancelled
			if err := s.Store.UpdateRolloutAgent(ctx, a); err != nil {
				return err
			}
		}
	}
	r.State, r.FinishedAt = domain.RolloutCancelled, time.Now().UTC()
	return nil
}

// Skip leaves one waiting or failed agent unchanged.
func (s *Service) Skip(ctx context.Context, id, agent, actor string) (*domain.AccountRollout, error) {
	return s.change(ctx, id, func(r *domain.AccountRollout) error {
		if !r.State.Active() {
			return notActive(r)
		}
		for _, a := range r.Agents {
			if a.AgentID != agent && a.AgentName != agent {
				continue
			}
			switch {
			case a.Status == domain.RolloutAgentSkipped:
				return nil
			case a.Status == domain.RolloutAgentWaiting || a.Status == domain.RolloutAgentFailed:
				reason := "Skipped by " + orSomeone(actor) + "."
				if a.Status == domain.RolloutAgentFailed {
					reason += " It had failed: " + a.Reason
				}
				a.Status, a.Reason = domain.RolloutAgentSkipped, reason
				audit("account_rollout.skip", r, "by", actor, "agent_id", a.AgentID)
				return s.Store.UpdateRolloutAgent(ctx, a)
			default:
				return fmt.Errorf("%w: agent %s is %s and cannot be skipped", domain.ErrRolloutConflict, a.AgentName, a.Status)
			}
		}
		return fmt.Errorf("%w: agent %q is not part of rollout %s", domain.ErrNotFound, agent, r.ID)
	})
}

func orSomeone(actor string) string {
	if actor == "" {
		return "someone"
	}
	return actor
}

// Run works off the active rollout until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	for {
		for {
			busy, err := s.Step(ctx)
			if err != nil && ctx.Err() == nil {
				log.Error("account rollout: step failed, will try again", "err", err)
			}
			if !busy || err != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
		case <-t.C:
		}
	}
}

// Step moves the active rollout forward once. busy reports that another step
// can make progress right away.
func (s *Service) Step(ctx context.Context) (busy bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.Store.GetActiveAccountRollout(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, a := range r.Agents {
		if a.Status.InProgress() {
			return s.track(ctx, r, a)
		}
	}
	switch r.State {
	case domain.RolloutCancelling:
		if err := s.cancelRest(ctx, r); err != nil {
			return false, err
		}
		return false, s.save(ctx, r, "account_rollout.cancelled")
	case domain.RolloutRunning:
		for _, a := range r.Agents {
			if a.Status == domain.RolloutAgentWaiting {
				return true, s.start(ctx, r, a)
			}
		}
		r.State, r.FinishedAt = domain.RolloutDone, time.Now().UTC()
		done, total := r.Counts()
		r.Message = fmt.Sprintf("%d of %d agents switched.", done, total)
		if n := r.Pending(); n > 0 {
			r.Message += fmt.Sprintf(" %d pending their next turn.", n)
		}
		if held, unavailable := holdCounts(r); held+unavailable > 0 {
			r.Message += fmt.Sprintf(" Skipped because of a hold: %d held, %d lookup unavailable.", held, unavailable)
		}
		return false, s.save(ctx, r, "account_rollout.done")
	}
	return false, nil
}

func (s *Service) save(ctx context.Context, r *domain.AccountRollout, action string) error {
	if err := s.Store.UpdateAccountRollout(ctx, r); err != nil {
		return err
	}
	audit(action, r)
	return nil
}

// start switches one agent: it records the agent's profile, saves the new one
// and queues the replacement.
func (s *Service) start(ctx context.Context, r *domain.AccountRollout, a *domain.RolloutAgent) error {
	agent, err := s.Store.GetAgent(ctx, a.AgentID)
	if errors.Is(err, domain.ErrNotFound) {
		a.Status, a.Reason = domain.RolloutAgentSkipped, "The agent was deleted."
		return s.Store.UpdateRolloutAgent(ctx, a)
	}
	if err != nil {
		return err
	}
	acct, err := s.Store.GetProviderAccount(ctx, r.Account)
	if errors.Is(err, domain.ErrNotFound) {
		r.State, r.FinishedAt = domain.RolloutFailed, time.Now().UTC()
		r.Message = fmt.Sprintf("Account %s was deleted; the remaining agents were left unchanged.", r.Account)
		if err := s.cancelRest(ctx, r); err != nil {
			return err
		}
		r.State = domain.RolloutFailed
		return s.save(ctx, r, "account_rollout.failed")
	}
	if err != nil {
		return err
	}
	// Right before the agent's profile changes: an agent held now is left
	// as it is, and the rest of the rollout goes on.
	if skip := s.holdSkip(ctx, agent); skip != nil {
		return s.skipHeld(ctx, r, a, nil, skip)
	}
	if !a.PrevSaved {
		if a.PrevProfile, err = s.ownProfile(ctx, a.AgentID); err != nil {
			return err
		}
		a.PrevSaved = true
		if err := s.Store.UpdateRolloutAgent(ctx, a); err != nil {
			return err
		}
	}
	eff, _ := s.Profiles.ComputeSpec(ctx, agent, a.PrevProfile)
	spec := targetSpec(a.PrevProfile, acct, a.ToModel, r.Preset, eff)
	action, reason := s.action(agent)
	if action == domain.RolloutActionSwitch && s.Credentials != nil {
		if err := s.preflight(ctx, agent, spec); err != nil {
			return s.failUnchanged(ctx, r, a, "Not switched, the agent was left as it was: "+err.Error())
		}
	}
	if action == domain.RolloutActionUpdate {
		prof, err := s.Profiles.SaveAgentProfileQuietly(ctx, agent, *spec, agent.Switch.Enabled)
		if err != nil {
			return s.fail(ctx, r, a, agent, "The profile could not be saved: "+err.Error())
		}
		if s.pends(agent) && prof != nil {
			return s.pend(ctx, r, a, prof.ProfileRevision)
		}
		a.Status, a.Reason = domain.RolloutAgentUpdated, reason
		log.Info("account rollout: profile updated", "rollout_id", r.ID, "agent_id", a.AgentID)
		return s.Store.UpdateRolloutAgent(ctx, a)
	}
	// Recorded first: after a restart the worker then knows that the profile
	// may have been saved already.
	a.Status, a.Reason, a.ReplacementID = domain.RolloutAgentDraining, "", ""
	if err := s.Store.UpdateRolloutAgent(ctx, a); err != nil {
		return err
	}
	return s.queue(ctx, r, a, agent, spec)
}

// pend marks a pending: its profile is saved at revision rev and it applies it
// at its next turn. The rollout goes on with the next agent. An applied report
// that already reaches rev (the profile resolved as before) verifies it now.
func (s *Service) pend(ctx context.Context, r *domain.AccountRollout, a *domain.RolloutAgent, rev int64) error {
	a.Status, a.Reason = domain.RolloutAgentPending, pendingWait
	a.ToRevision, a.PendingSince = rev, time.Now().UTC()
	if err := s.Store.UpdateRolloutAgent(ctx, a); err != nil {
		return err
	}
	log.Info("account rollout: agent pending its next turn", "rollout_id", r.ID, "agent_id", a.AgentID, "to_revision", rev)
	if ap, err := s.Store.GetAppliedProfile(ctx, a.AgentID); err == nil && ap != nil {
		return s.settle(ctx, a, ap)
	}
	return nil
}

// pendingWait is the reason of a pending agent.
const pendingWait = "Waiting for its next turn: the profile is saved and the agent applies it in place at a turn boundary; its applied-profile report verifies it."

// AppliedReported is called after an agent's runtime reported the profile it
// runs (PUT /v1/agents/me/applied-profile): every pending entry of the agent,
// in any rollout, becomes switched when the report reaches its revision, and
// failed when the report was sent after the switch but names an older
// revision. A report from before the switch changes nothing. Errors are
// logged; the report itself is already recorded.
func (s *Service) AppliedReported(ctx context.Context, ap *domain.AppliedProfile) {
	if ap == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.Store.ListPendingRolloutAgents(ctx, ap.AgentID)
	if err != nil {
		log.Error("account rollout: list pending agents for an applied report", "agent_id", ap.AgentID, "err", err)
		return
	}
	for _, a := range list {
		if err := s.settle(ctx, a, ap); err != nil {
			log.Error("account rollout: settle a pending agent", "rollout_id", a.RolloutID, "agent_id", a.AgentID, "err", err)
		}
	}
}

// settle moves the pending agent a on by the applied report ap. The new
// profile stays on failure: the old account may be the one that ran out.
func (s *Service) settle(ctx context.Context, a *domain.RolloutAgent, ap *domain.AppliedProfile) error {
	if a.Status != domain.RolloutAgentPending || ap.AgentID != a.AgentID {
		return nil
	}
	switch {
	case ap.Revision >= a.ToRevision:
		a.Status, a.Reason = domain.RolloutAgentSwitched, fmt.Sprintf("Applied profile revision %d at its turn (reported %s).", ap.Revision, ap.AppliedAt.UTC().Format(time.RFC3339))
		log.Info("account rollout: pending agent switched", "rollout_id", a.RolloutID, "agent_id", a.AgentID, "revision", ap.Revision)
	case ap.AppliedAt.After(a.PendingSince):
		a.Status = domain.RolloutAgentFailed
		a.Reason = fmt.Sprintf("Its runtime reported revision %d after the switch, not %d: it could not apply the new profile in place. "+
			"The new profile was kept; restart or replace the agent so it starts with it.", ap.Revision, a.ToRevision)
		log.Warn("account rollout: pending agent failed", "rollout_id", a.RolloutID, "agent_id", a.AgentID, "revision", ap.Revision, "to_revision", a.ToRevision)
	default:
		return nil // a report from before the switch
	}
	return s.Store.UpdateRolloutAgent(ctx, a)
}

func (s *Service) queue(ctx context.Context, r *domain.AccountRollout, a *domain.RolloutAgent, agent *domain.Agent, spec *domain.ProfileSpec) error {
	if _, err := s.Profiles.SaveAgentProfileQuietly(ctx, agent, *spec, true); err != nil {
		return s.fail(ctx, r, a, agent, "The profile could not be saved: "+err.Error())
	}
	// The profile recorded before the rollout began, not the current one: after
	// a restart the new profile may have been saved already.
	var rp *domain.AgentReplacement
	var err error
	if a.PrevSaved {
		rp, err = s.Replace.RequestWithPrevProfile(ctx, agent, r.Actor, domain.ReplacementSourceProfile, a.PrevProfile)
	} else {
		rp, err = s.Replace.Request(ctx, agent, r.Actor, domain.ReplacementSourceProfile)
	}
	if err != nil {
		return s.fail(ctx, r, a, agent, "The agent's replacement could not be queued: "+err.Error())
	}
	a.ReplacementID = rp.ID
	return s.Store.UpdateRolloutAgent(ctx, a)
}

// track follows the replacement of the agent that is switching.
func (s *Service) track(ctx context.Context, r *domain.AccountRollout, a *domain.RolloutAgent) (bool, error) {
	agent, err := s.Store.GetAgent(ctx, a.AgentID)
	if errors.Is(err, domain.ErrNotFound) {
		a.Status, a.Reason = domain.RolloutAgentSkipped, "The agent was deleted."
		return true, s.Store.UpdateRolloutAgent(ctx, a)
	}
	if err != nil {
		return false, err
	}
	if a.ReplacementID == "" {
		// Hive stopped between recording the step and queuing the replacement.
		if s.Replace == nil {
			return true, s.fail(ctx, r, a, agent, "Hive can no longer restart agents (no Nexus).")
		}
		// The replacement may have been queued already.
		if rp, err := s.queuedReplacement(ctx, r, a); err != nil || rp != nil {
			if err == nil {
				a.ReplacementID = rp.ID
				err = s.Store.UpdateRolloutAgent(ctx, a)
			}
			return true, err
		}
		acct, err := s.Store.GetProviderAccount(ctx, r.Account)
		if errors.Is(err, domain.ErrNotFound) {
			return true, s.fail(ctx, r, a, agent, fmt.Sprintf("Account %s was deleted.", r.Account))
		}
		if err != nil {
			return false, err
		}
		eff, _ := s.Profiles.ComputeSpec(ctx, agent, a.PrevProfile)
		return false, s.queue(ctx, r, a, agent, targetSpec(a.PrevProfile, acct, a.ToModel, r.Preset, eff))
	}
	list, err := s.Store.ListAgentReplacements(ctx, a.AgentID, 50)
	if err != nil {
		return false, err
	}
	var rp *domain.AgentReplacement
	for _, x := range list {
		if x.ID == a.ReplacementID {
			rp = x
			break
		}
	}
	if rp == nil {
		return true, s.fail(ctx, r, a, agent, "Its replacement "+a.ReplacementID+" disappeared.")
	}
	status := domain.RolloutAgentRestarting
	switch rp.State {
	case domain.ReplacementApplied:
		// An applied replacement says something only for an agent that slept.
		a.Status, a.Reason = domain.RolloutAgentSwitched, rp.Error
		log.Info("account rollout: agent switched", "rollout_id", r.ID, "agent_id", a.AgentID)
		return true, s.Store.UpdateRolloutAgent(ctx, a)
	case domain.ReplacementFailed:
		if rp.HoldCheck != "" {
			// The replacement found the agent held (after the drain, say)
			// and left its VM alone: skip it like one held at its start.
			return true, s.skipHeld(ctx, r, a, agent, &domain.HoldSkip{
				AgentID: a.AgentID, AgentName: a.AgentName, Check: rp.HoldCheck, HoldID: rp.HoldID, Detail: rp.Error,
			})
		}
		return true, s.fail(ctx, r, a, agent, rp.Error)
	case domain.ReplacementPending, domain.ReplacementDraining:
		status = domain.RolloutAgentDraining
	}
	if status != a.Status {
		a.Status = status
		return false, s.Store.UpdateRolloutAgent(ctx, a)
	}
	return false, nil
}

// queuedReplacement finds the replacement that the rollout queued for a before
// Hive stopped without recording it: a profile replacement requested by the
// rollout's actor since a began switching (a.UpdatedAt). One queued earlier
// would check an older profile revision, so it does not count.
func (s *Service) queuedReplacement(ctx context.Context, r *domain.AccountRollout, a *domain.RolloutAgent) (*domain.AgentReplacement, error) {
	list, err := s.Store.ListAgentReplacements(ctx, a.AgentID, 50)
	if err != nil {
		return nil, err
	}
	for _, rp := range list { // newest first
		if rp.CreatedAt.Before(a.UpdatedAt) {
			break
		}
		if rp.Source == domain.ReplacementSourceProfile && rp.Actor == r.Actor {
			return rp, nil
		}
	}
	return nil, nil
}

// preflight checks that the credential of the profile the agent gets from spec
// is mounted in its running VM.
func (s *Service) preflight(ctx context.Context, agent *domain.Agent, spec *domain.ProfileSpec) error {
	prof, err := s.Profiles.ComputeSpec(ctx, agent, spec)
	if err != nil {
		return nil // saving the profile reports it
	}
	return s.Credentials.PreflightCredential(ctx, agent, prof)
}

// holdSkip checks that agent is not paused and asks Flow whether it may be
// changed now. It returns nil when it may, and otherwise the skip to record:
// held or paused, or lookup unavailable. Of Flow's answers, only an explicit
// "not held" lets an agent pass.
func (s *Service) holdSkip(ctx context.Context, agent *domain.Agent) *domain.HoldSkip {
	pause, err := s.Store.GetAgentPause(ctx, agent.ID)
	switch {
	case err != nil:
		log.Warn("account rollout: could not read whether the agent is paused; skipping it", "agent_id", agent.ID, "err", err)
		return &domain.HoldSkip{AgentID: agent.ID, AgentName: agent.Name, Check: domain.HoldCheckUnavailable, Detail: "Hive could not read whether the agent is paused"}
	case pause.Paused:
		return &domain.HoldSkip{AgentID: agent.ID, AgentName: agent.Name, Check: domain.HoldCheckPaused, Detail: pause.Describe()}
	}
	if s.Holds == nil {
		return nil
	}
	res := s.Holds.ActiveHold(ctx, agent.ID)
	skip := &domain.HoldSkip{AgentID: agent.ID, AgentName: agent.Name, Detail: res.Describe()}
	switch res.State {
	case domain.HoldClear:
		return nil
	case domain.HoldHeld:
		skip.Check, skip.HoldID = domain.HoldCheckHeld, res.HoldID()
	default:
		skip.Check = domain.HoldCheckUnavailable
		log.Warn("account rollout: Flow could not say whether the agent is held; skipping it", "agent_id", agent.ID, "err", res.Err)
	}
	return skip
}

// skipHeld marks a skipped because of a hold, without failing it or pausing
// the rollout: its peers go on. agent is set when the agent's profile may
// have been changed already; it gets its previous profile back. The rollout
// never comes back to the agent: once the hold is released, a new rollout
// (or profile change, or auto switch) picks it up.
func (s *Service) skipHeld(ctx context.Context, r *domain.AccountRollout, a *domain.RolloutAgent, agent *domain.Agent, skip *domain.HoldSkip) error {
	label := "Held"
	if !skip.Held() {
		label = "Hold lookup unavailable"
	}
	const later = "a later rollout picks it up once the hold is released."
	reason := fmt.Sprintf("%s: %s. Left unchanged; %s", label, skip.Detail, later)
	if agent != nil {
		// skip.Detail is the replacement's own account of what it left.
		reason = fmt.Sprintf("%s during its replacement: %s", label, skip.Detail)
		if a.PrevSaved {
			if err := s.Profiles.RestoreAgentProfile(ctx, agent, a.PrevProfile); err != nil {
				log.Error("account rollout: restore the previous profile of a held agent", "rollout_id", r.ID, "agent_id", a.AgentID, "err", err)
				reason += fmt.Sprintf(" Restoring the old profile failed: %s; fix the agent's profile by hand.", err)
			} else {
				reason += " Its previous profile was restored; " + later
			}
		}
	}
	a.Status, a.Reason, a.HoldCheck, a.HoldID = domain.RolloutAgentSkipped, reason, skip.Check, skip.HoldID
	if err := s.Store.UpdateRolloutAgent(ctx, a); err != nil {
		return err
	}
	audit("account_rollout.agent_held", r, "agent_id", a.AgentID, "hold_check", skip.Check, "hold_id", skip.HoldID)
	return nil
}

// fail returns the agent to its previous profile and pauses the rollout.
func (s *Service) fail(ctx context.Context, r *domain.AccountRollout, a *domain.RolloutAgent, agent *domain.Agent, reason string) error {
	// A failed restore still ends the agent's step, so the rollout can pause
	// or be cancelled; the reason tells to fix the profile by hand.
	if a.PrevSaved {
		if err := s.Profiles.RestoreAgentProfile(ctx, agent, a.PrevProfile); err != nil {
			log.Error("account rollout: restore the previous profile", "rollout_id", r.ID, "agent_id", a.AgentID, "err", err)
			reason = fmt.Sprintf("Switch failed: %s Restoring the old profile also failed: %s; fix the agent's profile by hand.", reason, err)
		}
	}
	return s.failUnchanged(ctx, r, a, reason)
}

// failUnchanged marks a failed and pauses the rollout, without touching the
// agent's profile.
func (s *Service) failUnchanged(ctx context.Context, r *domain.AccountRollout, a *domain.RolloutAgent, reason string) error {
	a.Status, a.Reason = domain.RolloutAgentFailed, reason
	if err := s.Store.UpdateRolloutAgent(ctx, a); err != nil {
		return err
	}
	log.Warn("account rollout: agent failed", "rollout_id", r.ID, "agent_id", a.AgentID, "reason", reason)
	if r.Auto {
		// An auto rollout goes on with the next agent; the failed one has its
		// status and reason.
		return nil
	}
	if r.State == domain.RolloutRunning || r.State == domain.RolloutPaused {
		r.State = domain.RolloutPaused
		r.Message = fmt.Sprintf("Paused because %s failed: %s Resume to try it again, skip it, or cancel.", a.AgentName, reason)
		return s.save(ctx, r, "account_rollout.pause")
	}
	return nil
}

// RolledBack is a replace.Service hook: when the replacement of an agent that
// a rollout is switching rolls back, the agent gets its previous profile back
// before it starts again.
//
// replace.Service restores the same profile itself for replacements that the
// rollout queued with RequestWithPrevProfile; it skips its own restore once
// the revision moved, and restoring the same profile twice resolves to the
// same content, so the revision is bumped only once. This hook covers
// replacements queued before Hive recorded the previous profile on them.
func (s *Service) RolledBack(ctx context.Context, rp *domain.AgentReplacement) {
	r, err := s.Store.GetActiveAccountRollout(ctx)
	if err != nil {
		return
	}
	for _, a := range r.Agents {
		if a.ReplacementID != rp.ID || !a.Status.InProgress() || !a.PrevSaved {
			continue
		}
		agent, err := s.Store.GetAgent(ctx, a.AgentID)
		if err == nil {
			err = s.Profiles.RestoreAgentProfile(ctx, agent, a.PrevProfile)
		}
		if err != nil {
			log.Error("account rollout: restore the previous profile before the rollback", "rollout_id", r.ID, "agent_id", a.AgentID, "err", err)
		}
	}
}

// holdCounts counts the agents skipped because they were held and because
// their hold lookup failed.
func holdCounts(r *domain.AccountRollout) (held, unavailable int) {
	for _, a := range r.Agents {
		switch a.HoldCheck {
		case "":
		case domain.HoldCheckUnavailable:
			unavailable++
		default:
			held++
		}
	}
	return held, unavailable
}

// audit logs a rollout event.
func audit(action string, r *domain.AccountRollout, extra ...any) {
	done, total := r.Counts()
	log.Info("audit", append([]any{
		"actor", r.Actor, "action", action, "rollout_id", r.ID, "account", r.Account, "model", r.Model,
		"scope", string(r.Scope), "outcome", string(r.State), "switched", done, "total", total, "message", r.Message,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano),
	}, extra...)...)
}
