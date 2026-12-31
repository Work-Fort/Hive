// SPDX-License-Identifier: Apache-2.0

// Package replace replaces an agent's VM contents without interrupting its
// current turn: drain, stop, update image and environment in place, start and
// verify, with rollback.
//
// Every step is persisted before it acts, and every step reads the real VM
// state first. A crashed or restarted Hive therefore continues where it was,
// and an agent is never left stopped while Nexus can be reached.
//
// It also switches agents off and on (see SetSwitch), with the same lock and
// the same care for a restarted Hive.
package replace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

var (
	// ErrDisabled is returned when Hive has no Nexus connection.
	ErrDisabled = errors.New("Hive cannot replace or switch agents: no Nexus URL is configured")
	// ErrNoVM is returned for agents without a registered VM.
	ErrNoVM = errors.New("the agent has no nexus_vm_id; an operator must register its VM first")
	// ErrSwitchedOff is returned for agents that are switched off.
	ErrSwitchedOff = errors.New("the agent is switched off; it gets its current profile and image when it is switched on")

	errKeepsRunning = errors.New("nexus accepted the stop, but the VM kept running")
	errImageGone    = errors.New("the image is no longer on the node")
)

// AgentNameEnv is the VM environment variable that holds the Hive ID of the
// agent running in the VM.
const AgentNameEnv = "ADJUTANT_AGENT_NAME"

// FlowHoldTargetEnv is the VM environment variable that tells the runner whom
// Flow hold cards are for: "agent:" and the Hive ID of the agent.
const FlowHoldTargetEnv = "FLOW_HOLD_TARGET"

// flowHoldTarget returns the value of FlowHoldTargetEnv for the agent.
func flowHoldTarget(agentID string) string { return "agent:" + agentID }

const (
	stateRunning = "running"
	stateDrained = "drained"

	stopGraceSec = 10
	// maxAttempts bounds retries of a change before the replacement gives up
	// and returns the agent to its previous state.
	maxAttempts = 3
	// maxRollbackErrors bounds rollback attempts that Nexus answers with an
	// error. An unreachable Nexus does not count: the rollback waits for it.
	maxRollbackErrors = 10
	// maxStatusErrors is how many status reads in a row must fail, while Nexus
	// itself answers, before a rollback stops an agent without a drain.
	maxStatusErrors = 5
	maxErrorLen     = 600
)

// VMs is the Nexus API used by the Service (see nexus.Client).
type VMs interface {
	GetVM(ctx context.Context, id string) (*domain.VM, error)
	Drain(ctx context.Context, id string) error
	CancelDrain(ctx context.Context, id string) error
	DrainStatus(ctx context.Context, id string) (*domain.DrainStatus, error)
	Stop(ctx context.Context, id string, graceSec int) error
	Start(ctx context.Context, id string) error
	SetImage(ctx context.Context, id, image string, opts domain.SetImageOptions) error
	PatchEnv(ctx context.Context, id string, set map[string]string, unset []string) error
	// ResizeVM sets the stopped VM's cores and memory for its next start.
	ResizeVM(ctx context.Context, id string, cores, memoryGiB int) error
	HasImage(ctx context.Context, nodeID, ref string) (bool, error)
	PatchShares(ctx context.Context, id string, add, remove []string) error
	CheckPatchShares(ctx context.Context, id, share string) error
}

// Store is the persistence used by the Service.
type Store interface {
	domain.ReplacementStore
	domain.WakeSpecStore
	domain.SwitchStore
	domain.ToolSetStore
	domain.AppliedProfileStore
	GetAgentPause(ctx context.Context, agentID string) (domain.AgentPause, error)
	GetAgent(ctx context.Context, id string) (*domain.Agent, error)
	GetAgentProfile(ctx context.Context, agentID string) (*domain.AgentProfile, error)
	ListAgents(ctx context.Context, teamID string) ([]*domain.Agent, error)
	MarkAgentUsed(ctx context.Context, agentID string) error
	ReactivationBlocked(ctx context.Context, agentID string) (bool, error)
}

// RestoreProfileFunc puts back an agent's own profile (nil: none), keeping its
// current auto switch setting (see domain.RestoredOwnProfile), and lets its
// profile revision follow the resolved content (see
// daemon.ProfileService.RestoreAgentProfile). Restoring the same profile again
// must not change the revision.
type RestoreProfileFunc func(ctx context.Context, agent *domain.Agent, spec *domain.ProfileSpec) error

// ResolveFunc returns the agent's effective profile, or nil without one.
type ResolveFunc func(ctx context.Context, agent *domain.Agent) (*domain.ResolvedProfile, error)

// Timing holds the Service's intervals.
type Timing struct {
	Interval      time.Duration // how often queued work is looked for
	DrainPoll     time.Duration
	DrainTimeout  time.Duration
	VerifyPoll    time.Duration
	VerifyTimeout time.Duration
	Retry         time.Duration // pause after a failed Nexus call
	LockTTL       time.Duration // must outlast a Hive restart
	StartRetry    time.Duration // pause before Flow is asked again to start an agent it stopped
}

// DefaultTiming returns the production intervals.
func DefaultTiming() Timing {
	return Timing{
		Interval:      30 * time.Second,
		DrainPoll:     time.Minute,
		DrainTimeout:  35 * time.Minute,
		VerifyPoll:    10 * time.Second,
		VerifyTimeout: 10 * time.Minute,
		Retry:         5 * time.Second,
		LockTTL:       10 * time.Minute,
		StartRetry:    2 * time.Second,
	}
}

// Config configures a Service.
type Config struct {
	Store   Store
	VMs     VMs
	Resolve ResolveFunc
	// Compute is Resolve with an error for a profile that exists but does not
	// resolve, where Resolve may return nil as for no profile. It is asked
	// before an agent without a profile loses its login folders. Nil: Resolve
	// returns such errors itself.
	Compute ResolveFunc
	// RestoreProfile gives a rolled back agent its previous own profile. Nil:
	// a rollback only restores the VM.
	RestoreProfile RestoreProfileFunc
	// OwnProfile returns an agent's own profile for its verified state. Nil:
	// Store.GetAgentProfile.
	OwnProfile OwnProfileFunc
	// Node returns the Nexus API of one node, for waking agents (see Wake).
	// Nil: agents with a wake spec cannot be woken.
	Node NodeFunc
	// Runtime wakes agents. Nil: Nexus, through VMs and Node.
	Runtime AgentRuntime
	// Holds looks up Flow holds before a wake, a replacement start, each
	// retry and a rollback start (see checkHold). Nil: no hold checks.
	Holds Holds
	// Images lists the images of each runtime. Empty: never change an image.
	// Catalog, when set, replaces it.
	Images Images
	// Catalog reads the images of each runtime from the database, so that
	// changes take effect without a restart. Nil: Images.
	Catalog *RuntimeImageCatalog
	// Env maps a runtime to the VM environment variables it needs. EnvCatalog,
	// when set, replaces it.
	Env map[string]map[string]string
	// EnvCatalog reads the environment variables of each runtime from the
	// database, so that changes take effect without a restart. Nil: Env.
	EnvCatalog *RuntimeEnvCatalog
	// CredentialSource classifies the credential_ref of account kinds that
	// Hive does not know. Nil: such a ref may be mounted either way.
	CredentialSource CredentialSourceFunc
	// AuthShare is the Nexus share whose folders are the accounts' shared
	// logins. Every replacement makes AuthShare/<credential_ref> the VM's only
	// share of it, or removes them all when the profile needs none. Empty:
	// never change shares.
	AuthShare string
	// NewID generates replacement IDs.
	NewID  func() string
	Timing Timing
	// Logger receives the service's logs. Nil: the default logger.
	Logger *log.Logger
}

// Service queues replacements and works them off one at a time. Switches run
// beside them, each agent on its own.
type Service struct {
	Config
	kick chan struct{}

	switchKick chan struct{}
	// onRollBack runs when a replacement starts rolling back, before the VM is
	// restored and started.
	onRollBack func(ctx context.Context, r *domain.AgentReplacement)
	// onFailed runs when a replacement ended as failed.
	onFailed  func()
	mu        sync.Mutex
	switching map[string]chan struct{} // wakes the worker of each agent
	// mounted caches what the auto switch list read as mounted per VM.
	mounted mountedCache
}

// New creates a Service.
func New(cfg Config) *Service {
	return &Service{
		Config: cfg, kick: make(chan struct{}, 1),
		switchKick: make(chan struct{}, 1), switching: map[string]chan struct{}{},
	}
}

// log returns the logger of the service.
func (s *Service) log() *log.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return log.Default()
}

// OnRollBack sets a hook that runs when a replacement starts rolling back,
// before the previous image and environment are restored and the VM starts.
// It may run again for the same replacement after a Hive restart. Call it
// before Run.
func (s *Service) OnRollBack(hook func(ctx context.Context, r *domain.AgentReplacement)) {
	s.onRollBack = hook
}

// OnFailed sets a hook that runs once for each replacement that ended as
// failed. Call it before Run.
func (s *Service) OnFailed(hook func()) {
	s.onFailed = hook
}

func (s *Service) failed() {
	if s.onFailed != nil {
		s.onFailed()
	}
}

// Request queues a replacement of agent. A pending one is reused.
func (s *Service) Request(ctx context.Context, agent *domain.Agent, actor, source string) (*domain.AgentReplacement, error) {
	return s.request(ctx, agent, actor, source, nil, false)
}

// RequestWithPrevProfile is Request for a change of the agent's own profile:
// prev is the agent's own profile before the change (nil: it had none). When
// the replacement rolls back, the agent gets prev back before its VM starts
// again. A pending replacement that recorded a previous profile keeps its own.
func (s *Service) RequestWithPrevProfile(ctx context.Context, agent *domain.Agent, actor, source string, prev *domain.ProfileSpec) (*domain.AgentReplacement, error) {
	return s.request(ctx, agent, actor, source, prev, true)
}

func (s *Service) request(ctx context.Context, agent *domain.Agent, actor, source string, prev *domain.ProfileSpec, prevSaved bool) (*domain.AgentReplacement, error) {
	if s == nil {
		return nil, ErrDisabled
	}
	if agent.NexusVMID == "" {
		return nil, ErrNoVM
	}
	if !agent.Switch.Enabled {
		return nil, ErrSwitchedOff
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return nil, err
	}
	return s.queue(ctx, &domain.AgentReplacement{
		AgentID: agent.ID, NexusVMID: agent.NexusVMID, TargetRevision: targetRevision(prof),
		Actor: actor, Source: source, PrevProfile: prev, PrevProfileSaved: prevSaved,
	})
}

// queueToolSet queues a tool_set replacement to image.
func (s *Service) queueToolSet(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile, actor, image string) (*domain.AgentReplacement, error) {
	return s.queue(ctx, &domain.AgentReplacement{
		AgentID: agent.ID, NexusVMID: agent.NexusVMID, TargetRevision: targetRevision(prof),
		TargetImage: image, Actor: actor, Source: domain.ReplacementSourceToolSet,
	})
}

// queue stores a replacement. TargetImage is set for the source tool_set only.
func (s *Service) queue(ctx context.Context, want *domain.AgentReplacement) (*domain.AgentReplacement, error) {
	if err := s.oldCredential(ctx, want.AgentID); err != nil {
		return nil, err
	}
	want.ID = s.NewID()
	r, err := s.Store.CreateAgentReplacement(ctx, want)
	if err != nil {
		return nil, err
	}
	s.audit("agent.replacement.request", r, "requested_by", want.Actor)
	wake(s.kick)
	return r, nil
}

// oldCredential refuses to bring the agent back while a certificate of an
// enrollment that ended, or a session it opened, may still be accepted.
func (s *Service) oldCredential(ctx context.Context, agentID string) error {
	blocked, err := s.Store.ReactivationBlocked(ctx, agentID)
	if err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("%w: the agent's old credential may still be accepted", domain.ErrHasDependencies)
	}
	return nil
}

// targetRevision is what the restarted agent must report: without a profile it
// runs on its environment and reports 0.
func targetRevision(p *domain.ResolvedProfile) int64 {
	if p == nil {
		return 0
	}
	return p.ProfileRevision
}

// wake signals a worker, unless it has a signal waiting already.
func wake(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Run works off replacements and switches until ctx ends, starting with those
// that a previous Hive process left unfinished.
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { s.runSwitches(ctx) })
	t := time.NewTicker(s.Timing.Interval)
	defer t.Stop()
	for {
		s.RunPending(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
		case <-t.C:
		}
	}
}

// RunPending processes the open replacements once, one after the other.
func (s *Service) RunPending(ctx context.Context) {
	done := map[string]bool{}
	for {
		// Read again every time: an image that failed one agent also ends the
		// replacements that wait for it.
		open, err := s.Store.ListOpenReplacements(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.log().Error("replacement: list open replacements", "err", err)
			}
			return
		}
		i := slices.IndexFunc(open, func(r *domain.AgentReplacement) bool { return !done[r.ID] })
		if i < 0 {
			return
		}
		r := open[i]
		done[r.ID] = true
		if err := s.process(ctx, r); err != nil {
			if ctx.Err() != nil {
				return
			}
			// The row keeps its last state, so the next round continues there.
			s.log().Error("replacement: interrupted, will continue", "replacement_id", r.ID, "agent_id", r.AgentID, "state", r.State, "err", err)
		}
	}
}

// process drives r to a terminal state. It returns an error only when the
// context ended or the store failed; r can then be processed again.
func (s *Service) process(ctx context.Context, r *domain.AgentReplacement) error {
	for !r.State.Terminal() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		switch r.State {
		case domain.ReplacementPending:
			preflight := s.preflight
			if r.Source == domain.ReplacementSourceRecovery {
				preflight = s.recoverPreflight
			}
			var started bool
			if started, err = preflight(ctx, r); err == nil && !started {
				return nil
			}
		case domain.ReplacementDraining:
			err = s.drain(ctx, r)
		case domain.ReplacementStopping:
			err = s.stop(ctx, r)
		case domain.ReplacementUpdating:
			if r.Source == domain.ReplacementSourceRecovery {
				err = s.recoverUpdate(ctx, r)
			} else {
				err = s.update(ctx, r)
			}
		case domain.ReplacementStarting:
			err = s.start(ctx, r)
		case domain.ReplacementVerifying:
			err = s.verify(ctx, r)
		case domain.ReplacementRollingBack:
			if r.Source == domain.ReplacementSourceRecovery {
				// Never return to the state the agent could not start in.
				err = s.failRecovery(ctx, r, "Recovery interrupted", errors.New("it is not rolled back"))
			} else {
				err = s.rollBack(ctx, r)
			}
		default:
			err = fmt.Errorf("unknown state %q", r.State)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// preflight checks everything that can be checked while the agent still works.
// It returns false when r stays pending because someone else is replacing.
func (s *Service) preflight(ctx context.Context, r *domain.AgentReplacement) (bool, error) {
	if err := s.lock(ctx, r); err != nil {
		if errors.Is(err, domain.ErrReplacementLocked) {
			s.log().Debug("replacement: waiting for the agent's lock", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
			return false, nil
		}
		return false, err
	}
	agent, err := s.Store.GetAgent(ctx, r.AgentID)
	if err != nil {
		return false, err
	}
	// Starting it would undo the switch, which waits for this lock.
	if !agent.Switch.Enabled {
		return true, s.finish(ctx, r, domain.ReplacementFailed, "Not started: "+ErrSwitchedOff.Error()+".")
	}
	if b, ok := asHoldBlock(s.checkHold(ctx, r.AgentID, "replacement start")); ok {
		return true, s.deferReplacement(ctx, r, b, false, "Not started, the agent was left as it was.")
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return false, err
	}
	// The mapping and the profile may have changed since the request.
	r.NexusVMID = agent.NexusVMID
	r.TargetRevision = targetRevision(prof)
	r.TargetRuntime = s.runtime(ctx, agent, prof)

	satisfied, asleep, err := s.check(ctx, r, agent, prof)
	if errors.Is(err, errReports) {
		return false, err
	}
	if b, ok := asHoldBlock(err); ok {
		return true, s.deferReplacement(ctx, r, b, false, "Not started, the agent was left as it was.")
	}
	if err != nil {
		return true, s.finish(ctx, r, domain.ReplacementFailed, "Not started, the agent was left as it was: "+err.Error())
	}
	if asleep {
		return true, s.updateAsleep(ctx, r)
	}
	if satisfied {
		if err := s.finish(ctx, r, domain.ReplacementApplied, ""); err != nil {
			return true, err
		}
		if r.Source == domain.ReplacementSourceProfile {
			// check found the agent already running r.TargetRevision or later.
			s.recordApplied(ctx, r.AgentID, r.TargetRevision, r.TargetRuntime, prof)
		}
		return true, nil
	}
	r.DrainStartedAt = time.Now().UTC()
	err = s.advance(ctx, r, domain.ReplacementDraining)
	if errors.Is(err, domain.ErrReplacementConflict) {
		// Another Hive process is replacing. Nothing was done to this agent.
		s.unlock(ctx, r)
		return false, nil
	}
	return true, err
}

// check validates the agent's VM and sets r.TargetImage when the image has to
// change. satisfied means that the agent already runs the wanted profile.
func (s *Service) check(ctx context.Context, r *domain.AgentReplacement, agent *domain.Agent, prof *domain.ResolvedProfile) (satisfied, asleep bool, err error) {
	if agent.NexusVMID == "" {
		return false, false, ErrNoVM
	}
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	if errors.Is(err, domain.ErrVMNotFound) {
		return false, false, fmt.Errorf("%w (%s); an operator must update the agent's nexus_vm_id", err, agent.NexusVMID)
	}
	if err != nil {
		return false, false, err
	}
	// Must come before anything that compares vm.Env, which may be omitted.
	if err := CheckVMAgent(vm, agent.ID); err != nil {
		return false, false, err
	}
	if err := nexusHeld(vm); err != nil {
		return false, false, err
	}
	if vm.Asleep() {
		return s.checkAsleep(ctx, r, agent, prof, vm)
	}
	if vm.State != domain.VMStateRunning || vm.Draining {
		return false, false, fmt.Errorf("VM %s is stopped or stopping", vm.ID)
	}
	st, err := s.VMs.DrainStatus(ctx, vm.ID)
	if err != nil {
		return false, false, err
	}
	if st.Ready == nil || st.ProfileRevision == nil {
		return false, false, errors.New("the agent runs an older Adjutant that cannot report its profile; update its image first")
	}
	if st.State != stateRunning {
		return false, false, fmt.Errorf("the agent is already %s for someone else", st.State)
	}
	image, fromSet, err := s.target(ctx, agent, r.TargetRuntime, vm)
	if err != nil {
		return false, false, err
	}
	r.TargetImage, r.TargetShare, r.PrevShares = image, "", nil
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
	plan, planErr := s.planShares(ctx, agent, prof, vm, st)
	// A profile saved during an earlier replacement may have been applied by it.
	// An explicit request always restarts the agent.
	upToDate := *st.Ready && int64(*st.ProfileRevision) >= r.TargetRevision && (r.TargetRevision > 0 || *st.ProfileRevision == 0)
	if r.Source == domain.ReplacementSourceProfile && upToDate &&
		r.TargetImage == "" && len(changedEnv(s.wantEnv(ctx, r.TargetRuntime, r.AgentID), vm.Env)) == 0 && planErr == nil && plan.done() {
		return true, false, nil
	}
	// The restarted agent could not start without its credential.
	if plan.want == "" && !errors.Is(planErr, domain.ErrAmbiguousShare) {
		if err := s.checkCredential(ctx, vm.ID, st, prof); err != nil {
			return false, false, err
		}
	}
	if planErr != nil {
		return false, false, planErr
	}
	if err := s.checkPlan(ctx, vm, plan); err != nil {
		return false, false, err
	}
	plan.record(r)
	return false, false, nil
}

// CheckVMAgent returns an error unless vm's saved environment says that the
// agent with this Hive ID runs in it. The VM's name does not matter. The error
// never includes an environment value.
func CheckVMAgent(vm *domain.VM, agentID string) error {
	switch vm.Env[AgentNameEnv] {
	case "":
		// Nexus omits env unless Hive may launch or run commands in the VM.
		return fmt.Errorf("%s of VM %s is missing or not readable; an operator must set it to the agent's ID, or give Hive vm:launch or vm:exec on the VM", AgentNameEnv, vm.ID)
	case agentID:
		return nil
	default:
		return fmt.Errorf("VM %s belongs to another agent according to its %s; an operator must correct the agent's nexus_vm_id", vm.ID, AgentNameEnv)
	}
}

// changedEnv returns the previous values of the environment keys that differ
// from want (see wantEnv).
func changedEnv(want, env map[string]string) map[string]*string {
	prev := map[string]*string{}
	for k, want := range want {
		if have, ok := env[k]; !ok {
			prev[k] = nil
		} else if have != want {
			prev[k] = &have
		}
	}
	return prev
}

// drain waits until the agent finished its turn and is idle.
func (s *Service) drain(ctx context.Context, r *domain.AgentReplacement) error {
	deadline := r.DrainStartedAt.Add(s.Timing.DrainTimeout)
	requested := false
	for attempt := 1; ; attempt++ {
		if err := s.lock(ctx, r); err != nil {
			return s.lostLock(ctx, r, err)
		}
		if off, err := s.switchedOff(ctx, r); err != nil {
			return err
		} else if off {
			return s.abort(ctx, r, "The agent was switched off.")
		}
		expired := time.Now().After(deadline)
		var lastErr error
		// Requesting a drain again is harmless: Hive may have stopped before
		// its first request was sent.
		if !requested && !expired {
			if lastErr = s.mut().Drain(ctx, r.NexusVMID); lastErr == nil {
				requested = true
			}
		}
		st, err := s.VMs.DrainStatus(ctx, r.NexusVMID)
		switch {
		case err != nil:
			lastErr = err
		case st.State == stateDrained:
			// A hold may have appeared while the agent finished its turn.
			if b, ok := asHoldBlock(s.checkHold(ctx, r.AgentID, "stop after drain")); ok {
				return s.deferReplacement(ctx, r, b, true, "The agent was not stopped.")
			}
			r.DrainedAt = time.Now().UTC()
			return s.advance(ctx, r, domain.ReplacementStopping)
		case requested && st.State == stateRunning:
			return s.finish(ctx, r, domain.ReplacementFailed, "The drain was cancelled from outside; the agent keeps working.")
		}
		if lastErr != nil {
			s.log().Warn("replacement: drain", "replacement_id", r.ID, "agent_id", r.AgentID, "err", lastErr)
		}
		if expired {
			return s.abort(ctx, r, fmt.Sprintf("The agent did not become idle within %s.", s.Timing.DrainTimeout))
		}
		if !requested && attempt >= maxAttempts {
			return s.abort(ctx, r, "The agent could not be asked to drain: "+lastErr.Error())
		}
		wait := s.Timing.DrainPoll
		if !requested {
			wait = s.Timing.Retry
		}
		next := time.Now().Add(min(wait, max(time.Until(deadline), 0)+time.Millisecond))
		for off := false; !off && time.Now().Before(next); {
			if err := sleep(ctx, min(s.Timing.Retry, time.Until(next))); err != nil {
				return err
			}
			// Whoever switched the agent off should not wait for the next poll.
			if off, err = s.switchedOff(ctx, r); err != nil {
				return err
			}
		}
	}
}

func (s *Service) switchedOff(ctx context.Context, r *domain.AgentReplacement) (bool, error) {
	agent, err := s.Store.GetAgent(ctx, r.AgentID)
	if err != nil {
		return false, err
	}
	return !agent.Switch.Enabled, nil
}

// stop stops the idle agent and records what the update will change.
func (s *Service) stop(ctx context.Context, r *domain.AgentReplacement) error {
	var lastErr error
	held := false
	for attempts := 0; ; {
		vm, err := s.vm(ctx, r)
		if err != nil {
			return s.vmGone(ctx, r, err)
		}
		if b, ok := asHoldBlock(nexusHeld(vm)); ok {
			return s.deferReplacement(ctx, r, b, false, "Hive did not change the VM.")
		}
		switch {
		case vm.StoppedItself() && !held && attempts < maxAttempts:
			// Keep Nexus from restarting it during the update.
			attempts++
			if err := s.mut().Stop(ctx, r.NexusVMID, stopGraceSec); err != nil {
				lastErr = err
				s.log().Warn("replacement: hold stopped VM", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
				break
			}
			held = true
			continue
		case vm.State != domain.VMStateRunning:
			r.PrevImage, r.NodeID = vm.Image, vm.NodeID
			r.PrevEnv = changedEnv(s.wantEnv(ctx, r.TargetRuntime, r.AgentID), vm.Env)
			if reconciles(r) {
				// An ambiguous share that came since the check is refused by
				// the update, before it changes anything.
				r.PrevShares, _ = s.loginShares(r, vm)
			}
			return s.advance(ctx, r, domain.ReplacementUpdating)
		case vm.Draining: // wait for the stop to finish
		default:
			// The VM is known to run here, so giving up leaves a working agent.
			if attempts >= maxAttempts {
				return s.abort(ctx, r, "The VM could not be stopped: "+lastErr.Error())
			}
			if err := s.lock(ctx, r); err != nil {
				return s.lostLock(ctx, r, err)
			}
			// Always ask again right before the stop: a drained agent goes back
			// to work by itself after 15 minutes.
			st, err := s.VMs.DrainStatus(ctx, r.NexusVMID)
			if r.Source == domain.ReplacementSourceRecovery {
				// An agent that cannot start has no turn to lose, and neither
				// has one that cannot even answer.
				_, answered := domain.AsRemoteAnswer(err)
				if (err == nil && idle(st)) || answered {
					st, err = &domain.DrainStatus{State: stateDrained}, nil
				}
			}
			if err == nil && st.State != stateDrained {
				return s.abort(ctx, r, "The agent went back to work before it could be stopped.")
			}
			if err == nil {
				// Recheck right before the stop: the drain may have taken long.
				if b, ok := asHoldBlock(s.checkHold(ctx, r.AgentID, "stop")); ok {
					return s.deferReplacement(ctx, r, b, true, "The agent was not stopped.")
				}
				err = s.mut().Stop(ctx, r.NexusVMID, stopGraceSec)
			}
			// An accepted stop counts too: getting here again means that the VM
			// did not stop.
			attempts++
			lastErr = errKeepsRunning
			if err != nil {
				lastErr = err
				s.log().Warn("replacement: stop", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
			}
		}
		if err := sleep(ctx, s.Timing.Retry); err != nil {
			return err
		}
	}
}

// update changes the stopped VM in place.
func (s *Service) update(ctx context.Context, r *domain.AgentReplacement) error {
	changed, err := s.updateVM(ctx, r)
	if b, ok := asHoldBlock(err); ok {
		note := "The VM stays stopped; wake the agent once the hold is released."
		if changed {
			note += " It may already run the new image."
		}
		return s.deferReplacement(ctx, r, b, false, note)
	}
	if err != nil && !changed {
		return s.rollBackFrom(ctx, r, "The VM could not be updated", err)
	}
	return s.advanceOrRollBack(ctx, r, domain.ReplacementStarting, "The VM could not be updated", err)
}

// updateVM sets the login folder, the image and the environment of
// the stopped VM. changed is set when the image was, or Nexus at least tried.
func (s *Service) updateVM(ctx context.Context, r *domain.AgentReplacement) (changed bool, err error) {
	set := map[string]string{}
	want := s.wantEnv(ctx, r.TargetRuntime, r.AgentID)
	for k := range r.PrevEnv {
		if v, ok := want[k]; ok {
			set[k] = v
		}
	}
	err = s.attempt(ctx, r, func() error {
		// First, so that a refused folder does not count against the image.
		if err := s.setLoginShares(ctx, r, wantShares(r)); err != nil {
			return fmt.Errorf("set the account's login folder: %w", err)
		}
		if r.TargetImage != "" {
			if r.NodeID == "" { // Hive was restarted
				vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
				if err != nil {
					return err
				}
				r.NodeID = vm.NodeID
			}
			// Nexus deletes the old container before it notices that the new
			// image is missing.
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
			err = s.mut().SetImage(ctx, r.NexusVMID, r.TargetImage, opts)
			_, answered := domain.AsRemoteAnswer(err)
			changed = changed || err == nil || answered
			if err != nil {
				return err
			}
			s.recordManagedImage(ctx, r.AgentID, r.TargetImage)
		}
		if len(set) > 0 {
			return s.mut().PatchEnv(ctx, r.NexusVMID, set, nil)
		}
		return nil
	})
	if err == nil {
		s.resizeReplaced(ctx, r)
	}
	return changed, err
}

// resizeReplaced resizes the stopped VM to the agent's wake spec, so that a
// replacement brings it to its spec's size too. Like a wake, it never fails
// the replacement: the VM then starts at its old size and r.Resize records
// why.
func (s *Service) resizeReplaced(ctx context.Context, r *domain.AgentReplacement) {
	spec, err := s.Store.GetAgentWakeSpec(ctx, r.AgentID)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && spec.Cores <= 0 && spec.MemoryGiB <= 0) {
		return
	}
	if err != nil {
		s.log().Warn("replacement: the VM keeps its size, the wake spec could not be read", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
		return
	}
	vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
	if err != nil {
		s.log().Warn("replacement: the VM keeps its size, it could not be read", "replacement_id", r.ID, "agent_id", r.AgentID, "err", s.scrub(r, err.Error()))
		return
	}
	// A replacement that runs this step again after a restart keeps the
	// resize it recorded.
	if rz := s.resizeToSpec(ctx, s.mut(), r.AgentID, spec, vm, func(m string) string { return s.scrub(r, m) }); rz != nil {
		r.Resize = rz
	}
}

func (s *Service) start(ctx context.Context, r *domain.AgentReplacement) error {
	err := s.attempt(ctx, r, func() error { return s.ensureStarted(ctx, r) })
	if b, ok := asHoldBlock(err); ok {
		return s.deferReplacement(ctx, r, b, false,
			"Hive did not start the VM, which has the new image and environment; wake the agent once the hold is released.")
	}
	return s.advanceOrRollBack(ctx, r, domain.ReplacementVerifying, "The VM could not be started", err)
}

func (s *Service) ensureStarted(ctx context.Context, r *domain.AgentReplacement) error {
	vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
	if err != nil {
		return err
	}
	if vm.State == domain.VMStateRunning && !vm.Draining {
		return nil
	}
	if err := nexusHeld(vm); err != nil {
		return err
	}
	// Never start the agent with another account's login.
	if err := s.sharesExact(r, vm); err != nil {
		return err
	}
	return nexusRefusal(s.mut().Start(ctx, r.NexusVMID), "start the VM")
}

// attempt runs a change to the stopped VM up to maxAttempts times. Every try
// first checks that the agent is not held; a *HoldBlock ends it at once.
func (s *Service) attempt(ctx context.Context, r *domain.AgentReplacement, change func() error) error {
	for n := 1; ; n++ {
		if err := s.awaitLock(ctx, r); err != nil {
			return err
		}
		if err := s.checkHold(ctx, r.AgentID, string(r.State)); err != nil {
			return err
		}
		err := change()
		if _, held := asHoldBlock(err); err == nil || held || n >= maxAttempts || errors.Is(err, errImageGone) {
			return err
		}
		s.log().Warn("replacement: retrying", "replacement_id", r.ID, "agent_id", r.AgentID, "state", r.State, "err", s.scrub(r, err.Error()))
		if err := sleep(ctx, s.Timing.Retry); err != nil {
			return err
		}
	}
}

// advanceOrRollBack ends a step after the image was changed.
func (s *Service) advanceOrRollBack(ctx context.Context, r *domain.AgentReplacement, next domain.ReplacementState, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return s.advance(ctx, r, next)
	}
	// With other login folders, the image may not be what failed.
	if r.Source == domain.ReplacementSourceToolSet && r.TargetImage != "" && !sharesChange(r) {
		if err := s.failImage(ctx, r, s.scrub(r, what+": "+err.Error())); err != nil {
			return err
		}
	}
	return s.rollBackFrom(ctx, r, what, err)
}

func (s *Service) rollBackFrom(ctx context.Context, r *domain.AgentReplacement, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if r.Source == domain.ReplacementSourceRecovery {
		return s.failRecovery(ctx, r, what, err)
	}
	r.Error = s.scrub(r, what+": "+err.Error())
	return s.advance(ctx, r, domain.ReplacementRollingBack)
}

// verify waits until the agent runs with the wanted profile.
func (s *Service) verify(ctx context.Context, r *domain.AgentReplacement) error {
	deadline := time.Now().Add(s.Timing.VerifyTimeout)
	for {
		if err := s.awaitLock(ctx, r); err != nil {
			return err
		}
		last := "it does not answer"
		st, err := s.VMs.DrainStatus(ctx, r.NexusVMID)
		switch {
		case err != nil:
			last = err.Error()
		case st.Error != "":
			return s.advanceOrRollBack(ctx, r, "", "The agent could not start with its profile", errors.New(st.Error))
		case st.Ready == nil || st.ProfileRevision == nil:
			last = "its Adjutant cannot report the profile"
		default:
			want, prof, err := s.wantedRevision(ctx, r)
			if err != nil {
				return err
			}
			if *st.Ready && int64(*st.ProfileRevision) >= want {
				// Record the verified state first, so whoever sees the
				// replacement applied sees its new baseline too.
				s.recordVerifiedReplacement(ctx, r, prof)
				s.updateWakeShares(ctx, r)
				if err := s.finish(ctx, r, domain.ReplacementApplied, ""); err != nil {
					return err
				}
				s.recordApplied(ctx, r.AgentID, int64(*st.ProfileRevision), r.TargetRuntime, prof)
				return nil
			}
			last = fmt.Sprintf("ready=%t, profile revision %d of %d", *st.Ready, int64(*st.ProfileRevision), want)
		}
		if time.Now().After(deadline) {
			return s.advanceOrRollBack(ctx, r, "", fmt.Sprintf("The agent was not ready within %s", s.Timing.VerifyTimeout), errors.New(last))
		}
		if err := sleep(ctx, s.Timing.VerifyPoll); err != nil {
			return err
		}
	}
}

// wantedRevision is r.TargetRevision, or 0 when the profile was removed
// meanwhile: the agent then started without one.
// The agent's current profile is returned with it.
func (s *Service) wantedRevision(ctx context.Context, r *domain.AgentReplacement) (int64, *domain.ResolvedProfile, error) {
	agent, err := s.Store.GetAgent(ctx, r.AgentID)
	if err != nil {
		return 0, nil, err
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return 0, nil, err
	}
	return min(r.TargetRevision, targetRevision(prof)), prof, nil
}

// rollBack restores the previous image and environment and starts the VM. It
// keeps trying while Nexus is unreachable.
func (s *Service) rollBack(ctx context.Context, r *domain.AgentReplacement) error {
	// Also when Hive resumes a rollback after a restart, so the hook must be
	// idempotent.
	if s.onRollBack != nil {
		s.onRollBack(ctx, r)
	}
	held := false
	stops := 0 // accepted stops of the running VM
	profileDone := false
	for failures := 0; ; {
		if err := s.awaitLock(ctx, r); err != nil {
			return err
		}
		vm, err := s.vm(ctx, r)
		if err != nil {
			return s.vmGone(ctx, r, err)
		}
		if b, ok := asHoldBlock(nexusHeld(vm)); ok {
			return s.deferReplacement(ctx, r, b, false, "It was not rolled back; an operator must check its image and environment.")
		}
		// previous: the VM runs as the rollback would leave it. One that runs
		// with other login folders is stopped to remove them.
		previous := false
		if vm.State == domain.VMStateRunning && !vm.Draining && vm.Image == r.PrevImage && envMatches(vm.Env, r.PrevEnv) &&
			(profileDone || s.sharesUnchanged(r, vm)) {
			if !profileDone {
				if err := s.restoreProfile(ctx, r); err != nil {
					return err
				}
				profileDone = true
			}
			previous = s.sharesRestored(ctx, r, vm)
		}
		switch {
		case vm.StoppedItself() && !held && failures < maxRollbackErrors:
			// Keep Nexus from restarting it while it is restored.
			if err = s.mut().Stop(ctx, r.NexusVMID, stopGraceSec); err == nil {
				held = true
				continue
			}
		case vm.State != domain.VMStateRunning:
			// Checked before every try, as the rollback ends by starting the VM.
			if b, ok := asHoldBlock(s.checkHold(ctx, r.AgentID, "rollback start")); ok {
				return s.deferReplacement(ctx, r, b, false,
					"The VM stays stopped and was not rolled back; an operator must check its image and environment before waking it.")
			}
			// The agent must find its previous profile when it starts again.
			if !profileDone {
				if err := s.restoreProfile(ctx, r); err != nil {
					return err
				}
				profileDone = true
			}
			sharesErr, imageErr := s.restore(ctx, r)
			err = errors.Join(imageErr, sharesErr)
			giveUp := err != nil && failures >= maxRollbackErrors
			if err == nil || (giveUp && sharesErr == nil) {
				// Even a half-restored agent is better off running, but not
				// with logins that Hive could not verify.
				if startErr := s.mut().Start(ctx, r.NexusVMID); startErr != nil {
					if b, ok := asHoldBlock(nexusRefusal(startErr, "start the VM")); ok {
						return s.deferReplacement(ctx, r, b, false, "The VM stays stopped; it was restored, but not started.")
					}
					err = startErr
				}
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err == nil {
				return s.finish(ctx, r, domain.ReplacementFailed, r.Error+" The agent was returned to its previous configuration.")
			}
			if failures >= maxRollbackErrors {
				keys := make([]string, 0, len(r.PrevEnv))
				for k := range r.PrevEnv {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				s.log().Error("ALERT replacement: rollback failed, the agent may be stopped", "replacement_id", r.ID, "agent_id", r.AgentID, "nexus_vm_id", r.NexusVMID)
				return s.finish(ctx, r, domain.ReplacementFailed, fmt.Sprintf(
					"Rollback failed and the VM may be stopped. An operator must check image %s and environment keys %v%s. %s Last error: %s", r.PrevImage, keys, sharesHint(r), r.Error, err))
			}
		case vm.Draining: // wait for the stop to finish
		case previous:
			// Nothing was changed, or a rollback finished before Hive restarted.
			return s.finish(ctx, r, domain.ReplacementFailed, r.Error+" The agent runs its previous image and environment.")
		default:
			if b, ok := asHoldBlock(s.checkHold(ctx, r.AgentID, "rollback stop")); ok {
				return s.deferReplacement(ctx, r, b, false, "The agent was left on the new image and environment.")
			}
			idle, qerr := s.quiesce(ctx, r)
			if qerr != nil {
				return qerr
			}
			if !idle {
				return s.finish(ctx, r, domain.ReplacementFailed, r.Error+" The agent is at work, so it was left on the new image and environment.")
			}
			if err = s.mut().Stop(ctx, r.NexusVMID, stopGraceSec); err == nil {
				// Getting here again means that the VM did not stop.
				if stops++; stops > maxRollbackErrors {
					err = errKeepsRunning
				}
			}
			if err != nil && (failures >= maxRollbackErrors || stops > maxRollbackErrors) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return s.finish(ctx, r, domain.ReplacementFailed, fmt.Sprintf(
					"%s It could not be rolled back because the VM does not stop: %s", r.Error, err))
			}
		}
		if err != nil {
			s.log().Warn("replacement: rollback", "replacement_id", r.ID, "agent_id", r.AgentID, "err", s.scrub(r, err.Error()))
			if _, ok := domain.AsRemoteAnswer(err); ok || errors.Is(err, errLoginShares) {
				failures++
			}
		}
		if err := sleep(ctx, s.Timing.Retry); err != nil {
			return err
		}
	}
}

// restoreProfile gives the agent back the own profile it had before the change
// that queued r. It only acts while the agent's profile revision is still the
// one r was to apply: a higher one means that the profile was restored already
// (by a rollback that Hive resumed after a restart, or by an account rollout)
// or that someone changed it again meanwhile, and a newer change must not be
// undone. So it bumps the revision at most once.
//
// A restore that keeps failing is given up on, with an alert and a note in
// r.Error: the agent is better off running than stopped. It returns an error
// only when ctx ended.
func (s *Service) restoreProfile(ctx context.Context, r *domain.AgentReplacement) error {
	if !r.PrevProfileSaved || s.RestoreProfile == nil {
		return nil
	}
	var err error
	for n := 1; n <= maxAttempts; n++ {
		if err = s.tryRestoreProfile(ctx, r); err == nil || ctx.Err() != nil {
			return ctx.Err()
		}
		s.log().Warn("replacement: restore the previous profile", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
		if n < maxAttempts {
			if err := sleep(ctx, s.Timing.Retry); err != nil {
				return err
			}
		}
	}
	s.log().Error("ALERT replacement: the previous profile could not be restored", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
	r.Error = strings.TrimSpace(r.Error + " Its previous profile could not be restored, so an operator must fix the agent's profile: " + err.Error())
	return nil
}

func (s *Service) tryRestoreProfile(ctx context.Context, r *domain.AgentReplacement) error {
	agent, err := s.Store.GetAgent(ctx, r.AgentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	cur, err := s.Resolve(ctx, agent)
	if err != nil {
		return err
	}
	if rev := targetRevision(cur); rev != r.TargetRevision {
		s.log().Info("replacement: profile not restored, its revision changed since the replacement started",
			"replacement_id", r.ID, "agent_id", r.AgentID, "profile_revision", rev, "target_revision", r.TargetRevision)
		return nil
	}
	if err := s.RestoreProfile(ctx, agent, r.PrevProfile); err != nil {
		return err
	}
	s.audit("agent.replacement.profile_restored", r)
	return nil
}

// restore sets the previous image and environment, and the login folder of the
// restored profile. Shares that cannot
// be restored do not keep the image and environment from being restored, but
// the VM must then not be started.
func (s *Service) restore(ctx context.Context, r *domain.AgentReplacement) (sharesErr, imageErr error) {
	if sharesErr = s.restoreShares(ctx, r); sharesErr != nil {
		sharesErr = fmt.Errorf("restore the login folder: %w", sharesErr)
	}
	return sharesErr, s.restoreImage(ctx, r)
}

// restoreImage sets the previous image and environment. The image is always set:
// Nexus deletes the old container before it creates the new one, so after a
// failed change it reports the previous image without having a container.
func (s *Service) restoreImage(ctx context.Context, r *domain.AgentReplacement) error {
	if err := s.mut().SetImage(ctx, r.NexusVMID, r.PrevImage, domain.SetImageOptions{}); err != nil {
		return err
	}
	s.recordManagedImage(ctx, r.AgentID, r.PrevImage)
	if len(r.PrevEnv) == 0 {
		return nil
	}
	set := map[string]string{}
	var unset []string
	for k, v := range r.PrevEnv {
		if v == nil {
			unset = append(unset, k)
		} else {
			set[k] = *v
		}
	}
	return s.mut().PatchEnv(ctx, r.NexusVMID, set, unset)
}

func envMatches(env map[string]string, want map[string]*string) bool {
	for k, v := range want {
		have, ok := env[k]
		if ok != (v != nil) || (ok && have != *v) {
			return false
		}
	}
	return true
}

// quiesce makes a running agent safe to stop. Only an agent that says it is not
// ready has no turn to lose; a failed status read says nothing about that and
// is repeated. An agent that never answers is given up on, so that it can still
// be rolled back. It returns false when the agent stays busy.
func (s *Service) quiesce(ctx context.Context, r *domain.AgentReplacement) (bool, error) {
	deadline := time.Now().Add(s.Timing.DrainTimeout)
	for failures := 0; ; {
		st, err := s.VMs.DrainStatus(ctx, r.NexusVMID)
		if err != nil {
			s.log().Warn("replacement: status before rollback", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
			if failures++; failures >= maxStatusErrors {
				return true, ctx.Err()
			}
			if err := sleep(ctx, s.Timing.Retry); err != nil {
				return false, err
			}
			// Sit out a Nexus outage here: it must not use up the attempts.
			if _, err := s.vm(ctx, r); err != nil && !errors.Is(err, domain.ErrVMNotFound) {
				return false, err
			}
			if err := s.awaitLock(ctx, r); err != nil {
				return false, err
			}
			continue
		}
		failures = 0
		if st.State == stateDrained || (st.Ready != nil && !*st.Ready) {
			return true, ctx.Err()
		}
		if time.Now().After(deadline) {
			if err := s.mut().CancelDrain(ctx, r.NexusVMID); err != nil {
				s.log().Error("ALERT replacement: cancel drain failed", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
			}
			return false, ctx.Err()
		}
		if st.State == stateRunning {
			if err := s.mut().Drain(ctx, r.NexusVMID); err != nil {
				s.log().Warn("replacement: drain before rollback", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
			}
		}
		if err := sleep(ctx, s.Timing.VerifyPoll); err != nil {
			return false, err
		}
		if err := s.awaitLock(ctx, r); err != nil {
			return false, err
		}
	}
}

// vm reads the real VM state. It waits for as long as Nexus is unavailable:
// between a stop and a start nothing may be decided on a guess.
func (s *Service) vm(ctx context.Context, r *domain.AgentReplacement) (*domain.VM, error) {
	for {
		vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
		if err == nil || errors.Is(err, domain.ErrVMNotFound) {
			return vm, err
		}
		s.log().Warn("replacement: waiting for Nexus", "replacement_id", r.ID, "agent_id", r.AgentID, "state", r.State, "err", err)
		if err := sleep(ctx, s.Timing.Retry); err != nil {
			return nil, err
		}
		if err := s.lock(ctx, r); err != nil && !errors.Is(err, domain.ErrReplacementLocked) {
			return nil, err
		}
	}
}

// vmGone finishes r when err says that its VM no longer exists.
func (s *Service) vmGone(ctx context.Context, r *domain.AgentReplacement, err error) error {
	if !errors.Is(err, domain.ErrVMNotFound) {
		return err
	}
	s.log().Error("ALERT replacement: the VM disappeared", "replacement_id", r.ID, "agent_id", r.AgentID, "nexus_vm_id", r.NexusVMID)
	return s.finish(ctx, r, domain.ReplacementFailed, strings.TrimSpace(fmt.Sprintf("%s VM %s no longer exists on Nexus.", r.Error, r.NexusVMID)))
}

// abort gives up before the VM was stopped and returns the agent to work.
func (s *Service) abort(ctx context.Context, r *domain.AgentReplacement, reason string) error {
	if r.Source == domain.ReplacementSourceRecovery {
		return s.failRecovery(ctx, r, "Recovery stopped", errors.New(reason))
	}
	var err error
	for n := 1; n <= maxAttempts; n++ {
		if err = s.mut().CancelDrain(ctx, r.NexusVMID); err == nil {
			return s.finish(ctx, r, domain.ReplacementFailed, reason+" The drain was cancelled.")
		}
		if n < maxAttempts {
			if serr := sleep(ctx, s.Timing.Retry); serr != nil {
				return serr
			}
		}
	}
	s.log().Error("ALERT replacement: cancel drain failed, the agent may stay idle", "replacement_id", r.ID, "agent_id", r.AgentID, "nexus_vm_id", r.NexusVMID, "err", err)
	return s.finish(ctx, r, domain.ReplacementFailed, reason+" Cancelling the drain failed too, so the agent may stay idle: "+err.Error())
}

func (s *Service) holder(r *domain.AgentReplacement) string { return "hive:" + r.ID }

// lock takes or renews the agent's replacement lock.
func (s *Service) lock(ctx context.Context, r *domain.AgentReplacement) error {
	_, err := s.Store.AcquireReplacementLock(ctx, r.AgentID, s.holder(r), "profile replacement "+r.ID, s.Timing.LockTTL)
	return err
}

// lostLock ends r before the VM was stopped when someone else took the lock.
// The drain is not cancelled: it may be theirs now.
func (s *Service) lostLock(ctx context.Context, r *domain.AgentReplacement, err error) error {
	if !errors.Is(err, domain.ErrReplacementLocked) {
		return err
	}
	return s.finish(ctx, r, domain.ReplacementFailed, "Stopped because the replacement lock was lost: "+err.Error())
}

// awaitLock renews the lock once the VM may be stopped. Giving up could then
// leave the agent down, so it waits for another holder to finish.
func (s *Service) awaitLock(ctx context.Context, r *domain.AgentReplacement) error {
	for {
		err := s.lock(ctx, r)
		if !errors.Is(err, domain.ErrReplacementLocked) {
			return err
		}
		s.log().Warn("replacement: waiting for the agent's lock", "replacement_id", r.ID, "agent_id", r.AgentID, "state", r.State, "err", err)
		if err := sleep(ctx, s.Timing.Retry); err != nil {
			return err
		}
	}
}

func (s *Service) unlock(ctx context.Context, r *domain.AgentReplacement) {
	err := s.Store.ReleaseReplacementLock(ctx, r.AgentID, s.holder(r), false)
	if err != nil && !errors.Is(err, domain.ErrReplacementLocked) {
		s.log().Warn("replacement: release lock (it expires by itself)", "replacement_id", r.ID, "agent_id", r.AgentID, "err", err)
	}
}

// advance persists the next state before its step acts.
func (s *Service) advance(ctx context.Context, r *domain.AgentReplacement, next domain.ReplacementState) error {
	prev := r.State
	r.State = next
	if err := s.Store.UpdateAgentReplacement(ctx, r); err != nil {
		r.State = prev
		return err
	}
	s.audit("agent.replacement."+string(next), r)
	return nil
}

// finish persists a terminal state, which also clears the previous environment.
func (s *Service) finish(ctx context.Context, r *domain.AgentReplacement, state domain.ReplacementState, msg string) error {
	// A cancelled context makes every Nexus call fail; that is no outcome.
	if err := ctx.Err(); err != nil {
		return err
	}
	r.Error = s.scrub(r, msg)
	if err := s.advance(ctx, r, state); err != nil {
		return err
	}
	if state == domain.ReplacementFailed {
		s.failed()
	}
	r.PrevEnv = nil
	s.unlock(ctx, r)
	return nil
}

// scrub removes environment values from msg, in case a lower layer echoed one,
// and bounds its length.
func (s *Service) scrub(r *domain.AgentReplacement, msg string) string {
	var values []string
	for _, v := range r.PrevEnv {
		if v != nil {
			values = append(values, *v)
		}
	}
	for _, v := range s.envFor(context.Background(), r.TargetRuntime) {
		values = append(values, v)
	}
	return scrubValues(msg, values)
}

func scrubValues(msg string, values []string) string {
	// Longest first, so that no part of a longer value remains.
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, v := range values {
		if len(v) >= 6 { // shorter ones would garble ordinary words
			msg = strings.ReplaceAll(msg, v, "[redacted]")
		}
	}
	if runes := []rune(msg); len(runes) > maxErrorLen {
		msg = string(runes[:maxErrorLen]) + "..."
	}
	return msg
}

// audit logs a replacement event. It never logs the environment.
func (s *Service) audit(action string, r *domain.AgentReplacement, extra ...any) {
	s.log().Info("audit", append([]any{
		"actor", r.Actor, "action", action, "replacement_id", r.ID, "agent_id", r.AgentID, "nexus_vm_id", r.NexusVMID,
		"target_revision", r.TargetRevision, "target_image", r.TargetImage, "target_share", r.TargetShare, "source", r.Source, "outcome", string(r.State), "error", r.Error,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano),
	}, append(resizeAudit(r.Resize), extra...)...)...)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
