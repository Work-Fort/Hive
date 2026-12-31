// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// ErrSwitchRefused is returned when an agent must not be switched off.
var ErrSwitchRefused = errors.New("the agent was not switched off")

const (
	switchHolder = "hive:switch"
	// nowGraceSec is the shortest grace period Nexus accepts.
	nowGraceSec = 1
	// checkTimeout bounds the check in SetSwitch. The worker checks again.
	checkTimeout = 10 * time.Second
)

// SetSwitch changes the wanted state of the agent; Run then applies it. With
// now, switching off does not wait for the current turn; it also speeds up a
// switch-off in progress. Asking for the state that is wanted already changes
// nothing, except that an agent that failed to start is tried again.
func (s *Service) SetSwitch(ctx context.Context, agent *domain.Agent, enabled, now bool, actor string) (*domain.Agent, error) {
	if s == nil {
		return nil, ErrDisabled
	}
	if agent.NexusVMID == "" {
		return nil, ErrNoVM
	}
	checked := false
	for {
		prev := agent.Switch
		next, changed := nextSwitch(prev, enabled, now)
		if !changed {
			return agent, nil
		}
		if !enabled && prev.Enabled && !checked {
			if err := s.checkSwitchOff(ctx, agent); err != nil {
				return nil, err
			}
			checked = true
		}
		if enabled && !checked {
			if err := s.oldCredential(ctx, agent.ID); err != nil {
				return nil, err
			}
			if err := s.checkSwitchOn(ctx, agent); err != nil {
				return nil, err
			}
			checked = true
		}
		next.ChangedBy, next.ChangedAt = actor, time.Now().UTC()
		err := s.Store.UpdateAgentSwitch(ctx, agent.ID, &next)
		if err == nil {
			agent.Switch = next
			s.auditSwitch("agent.switch.request", agent)
			s.mu.Lock()
			if ch := s.switching[agent.ID]; ch != nil {
				wake(ch)
			}
			s.mu.Unlock()
			wake(s.switchKick)
			return agent, nil
		}
		if !errors.Is(err, domain.ErrSwitchConflict) {
			return nil, err
		}
		// The worker made a step meanwhile, or the agent was deleted.
		if agent, err = s.Store.GetAgent(ctx, agent.ID); err != nil {
			return nil, err
		}
	}
}

// nextSwitch returns sw after a request, and whether that changes anything.
func nextSwitch(sw domain.AgentSwitch, enabled, now bool) (domain.AgentSwitch, bool) {
	switch {
	case !enabled && sw.Enabled:
		sw.Enabled, sw.Now, sw.Step = false, now, domain.SwitchQueued
	case !enabled && now && !sw.Now && !sw.Step.Settled():
		sw.Now = true // the step stays, so that nothing is done twice
	case enabled && sw.Step == domain.SwitchOff, enabled && sw.Step == domain.SwitchFailed:
		sw.Enabled, sw.Now, sw.Step = true, false, domain.SwitchUpdating
	case enabled && !sw.Enabled:
		sw.Enabled, sw.Now, sw.Step = true, false, domain.SwitchResuming
	default:
		return sw, false
	}
	sw.Error = ""
	return sw, true
}

// checkSwitchOff refuses early when the worker would refuse the VM later. When
// Nexus cannot tell, the worker waits for it. Only the worker checks the image.
func (s *Service) checkSwitchOff(ctx context.Context, agent *domain.Agent) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	switch {
	case errors.Is(err, domain.ErrVMNotFound):
		return fmt.Errorf("%w: %w", ErrSwitchRefused, err)
	case err != nil:
		return nil
	}
	if err := checkStop(vm, agent.ID); err != nil {
		return fmt.Errorf("%w: %w", ErrSwitchRefused, err)
	}
	return nil
}

// checkSwitchOn refuses early to switch on an agent whose running VM lacks the
// credential of its profile. A stopped VM cannot tell, so it passes.
func (s *Service) checkSwitchOn(ctx context.Context, agent *domain.Agent) error {
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return nil // the worker reports a profile that does not resolve
	}
	return s.mountedCredential(ctx, agent, prof)
}

// checkStop returns an error unless Hive may stop vm and keep it stopped.
func checkStop(vm *domain.VM, agentID string) error {
	if err := CheckVMAgent(vm, agentID); err != nil {
		return err
	}
	if vm.DeletedWhenStopped() {
		return fmt.Errorf("nexus would delete VM %s %d seconds after it stops (stopped_ttl_sec); an operator must tag it do-not-reap first", vm.ID, vm.StoppedTTLSec)
	}
	return nil
}

// runSwitches runs one worker per agent that is being switched, so that a long
// wait for one agent holds up nobody else.
func (s *Service) runSwitches(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	t := time.NewTicker(s.Timing.Interval)
	defer t.Stop()
	for {
		ids, err := s.Store.ListSwitchingAgents(ctx)
		if err != nil && ctx.Err() == nil {
			s.log().Error("switch: list switching agents", "err", err)
		}
		for _, id := range ids {
			s.mu.Lock()
			if s.switching[id] == nil {
				ch := make(chan struct{}, 1)
				s.switching[id] = ch
				wg.Go(func() {
					s.workSwitch(ctx, id, ch)
					s.mu.Lock()
					delete(s.switching, id)
					s.mu.Unlock()
					// A request may have come in just before the worker left.
					wake(s.switchKick)
				})
			}
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-s.switchKick:
		case <-t.C:
		}
	}
}

// switchWork is what one worker remembers within a step. Losing it in a restart
// only repeats harmless requests.
type switchWork struct {
	*domain.Agent
	step domain.SwitchStep
	vm   *domain.VM // nil while unknown or gone
	// foreign is set while someone else holds the agent's lock.
	foreign bool

	outages  int  // failed VM reads in a row
	failures int  // failed requests
	stops    int  // accepted stops of the running VM
	held     bool // Nexus accepted a stop, so the VM stays down
	hurried  bool // ... with the shortest grace period
	since    time.Time
}

// workSwitch works until the agent's switch is settled. Every round reads the
// stored switch again, because the wanted state can change at any time.
func (s *Service) workSwitch(ctx context.Context, agentID string, kick <-chan struct{}) {
	w := &switchWork{}
	for {
		agent, err := s.Store.GetAgent(ctx, agentID)
		if errors.Is(err, domain.ErrNotFound) {
			return
		}
		wait := s.Timing.Retry
		if err == nil {
			if agent.Switch.Step.Settled() {
				return
			}
			if agent.Switch.Step != w.step {
				w = &switchWork{step: agent.Switch.Step}
			}
			w.Agent = agent
			wait, err = s.stepSwitch(ctx, w)
		}
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, domain.ErrSwitchConflict):
			continue
		case err != nil:
			s.log().Error("switch: interrupted, will continue", "agent_id", agentID, "step", w.step, "err", err)
			wait = s.Timing.Retry
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-kick:
		case <-t.C:
		}
		t.Stop()
	}
}

// stepSwitch does the next thing for w and returns how long to wait afterwards.
func (s *Service) stepSwitch(ctx context.Context, w *switchWork) (time.Duration, error) {
	retry := s.Timing.Retry
	_, err := s.Store.AcquireReplacementLock(ctx, w.ID, switchHolder, "switching the agent on or off", s.Timing.LockTTL)
	w.foreign = errors.Is(err, domain.ErrReplacementLocked)
	switch {
	case err != nil && !w.foreign:
		return retry, err
	case w.foreign && w.step == domain.SwitchDraining:
		// Start over once the lock is free. The drain may be theirs now.
		return retry, s.advanceSwitch(ctx, w, domain.SwitchQueued)
	case w.foreign && w.step != domain.SwitchResuming:
		return retry, nil
	}

	w.vm = nil
	if w.NexusVMID == "" {
		return 0, s.giveUp(ctx, w, ErrNoVM.Error())
	}
	w.vm, err = s.VMs.GetVM(ctx, w.NexusVMID)
	if errors.Is(err, domain.ErrVMNotFound) {
		return 0, s.giveUp(ctx, w, fmt.Sprintf("%s (%s)", err, w.NexusVMID))
	}
	if err != nil {
		w.since = time.Time{}
		if w.outages++; w.outages >= maxAttempts {
			return retry, s.note(ctx, w, "Waiting for Nexus: "+err.Error())
		}
		return retry, nil
	}
	if w.outages >= maxAttempts {
		if err := s.note(ctx, w, ""); err != nil {
			return retry, err
		}
	}
	w.outages = 0
	// Checked every time, because the mapping may change during a long wait.
	check := CheckVMAgent
	if !w.Switch.Enabled {
		check = checkStop
	}
	if err := check(w.vm, w.ID); err != nil {
		return 0, s.giveUp(ctx, w, err.Error())
	}

	switch w.step {
	case domain.SwitchQueued:
		return s.switchCheck(ctx, w)
	case domain.SwitchDraining:
		return s.switchDrain(ctx, w)
	case domain.SwitchStopping:
		return s.switchStop(ctx, w)
	case domain.SwitchResuming:
		return s.switchResume(ctx, w)
	case domain.SwitchUpdating:
		return s.switchUpdate(ctx, w)
	case domain.SwitchStarting:
		return s.switchStart(ctx, w)
	case domain.SwitchVerifying:
		return s.switchVerify(ctx, w)
	}
	return retry, fmt.Errorf("unknown switch step %q", w.step)
}

func (w *switchWork) running() bool { return w.vm.State == domain.VMStateRunning && !w.vm.Draining }

// idle reports whether stopping the agent cuts off nothing: one that says it is
// not ready has no turn to lose.
func idle(st *domain.DrainStatus) bool {
	return st.State == stateDrained || (st.Ready != nil && !*st.Ready)
}

// switchCheck refuses to switch off an agent that could not be started again,
// because switchUpdate would not find its image.
func (s *Service) switchCheck(ctx context.Context, w *switchWork) (time.Duration, error) {
	prof, err := s.Resolve(ctx, w.Agent)
	if err != nil {
		return s.unresolved(ctx, w, err)
	}
	_, err = s.switchTarget(ctx, w, s.runtime(ctx, w.Agent, prof))
	if errors.Is(err, errReports) {
		return s.Timing.Retry, err
	}
	if err != nil {
		return 0, s.giveUp(ctx, w, err.Error())
	}
	return 0, s.advanceSwitch(ctx, w, domain.SwitchDraining)
}

// unresolved handles a profile that does not resolve.
func (s *Service) unresolved(ctx context.Context, w *switchWork, err error) (time.Duration, error) {
	if w.failures++; w.failures < maxAttempts {
		return s.Timing.Retry, nil
	}
	return 0, s.giveUp(ctx, w, "its profile does not resolve: "+err.Error())
}

// switchDrain waits until the agent is idle, however long its turn takes.
func (s *Service) switchDrain(ctx context.Context, w *switchWork) (time.Duration, error) {
	if w.Switch.Now || !w.running() {
		return 0, s.advanceSwitch(ctx, w, domain.SwitchStopping)
	}
	st, err := s.VMs.DrainStatus(ctx, w.vm.ID)
	if err != nil {
		return s.noAnswer(ctx, w, err)
	}
	if idle(st) {
		return 0, s.advanceSwitch(ctx, w, domain.SwitchStopping)
	}
	if st.State == stateRunning {
		// The first request, or the drain ended: a drained agent goes back to
		// work by itself after 15 minutes.
		if err := s.mut().Drain(ctx, w.vm.ID); err != nil {
			return s.noAnswer(ctx, w, err)
		}
		w.failures = 0
		return s.Timing.Retry, s.note(ctx, w, "")
	}
	w.failures = 0
	return s.Timing.DrainPoll, s.note(ctx, w, "")
}

// noAnswer keeps waiting for an agent that cannot be asked. Only the user may
// decide to stop it anyway.
func (s *Service) noAnswer(ctx context.Context, w *switchWork, err error) (time.Duration, error) {
	if w.failures++; w.failures < maxAttempts {
		return s.Timing.Retry, nil
	}
	return s.Timing.DrainPoll, s.note(ctx, w, "Still waiting, because the agent does not answer: "+err.Error())
}

// switchStop stops the VM and waits until it is down.
func (s *Service) switchStop(ctx context.Context, w *switchWork) (time.Duration, error) {
	retry := s.Timing.Retry
	grace := stopGraceSec
	if w.Switch.Now {
		grace = nowGraceSec
	}
	stop := func() (time.Duration, error) {
		if err := s.mut().Stop(ctx, w.vm.ID, grace); err != nil {
			return s.retryOrGiveUp(ctx, w, "the VM could not be stopped", err)
		}
		w.held, w.hurried = true, w.Switch.Now
		return retry, nil
	}
	switch {
	case w.vm.State != domain.VMStateRunning:
		if w.held {
			return 0, s.settle(ctx, w, domain.SwitchOff, "")
		}
		// It went down by itself or Hive was restarted. Only a stop request
		// keeps Nexus from starting it again.
		if wait, err := stop(); !w.held {
			return wait, err
		}
		return 0, s.settle(ctx, w, domain.SwitchOff, "")
	case w.vm.Draining:
		if w.Switch.Now && !w.hurried {
			return stop()
		}
		return retry, nil
	}
	if !w.Switch.Now {
		st, err := s.VMs.DrainStatus(ctx, w.vm.ID)
		if err != nil {
			return s.noAnswer(ctx, w, err)
		}
		if !idle(st) {
			return 0, s.advanceSwitch(ctx, w, domain.SwitchDraining)
		}
	}
	// Nexus accepted these stops, but the VM is still running.
	if w.stops >= maxAttempts {
		return 0, s.giveUp(ctx, w, errKeepsRunning.Error())
	}
	wait, err := stop()
	if w.held {
		w.stops++
	}
	return wait, err
}

// switchResume returns the agent to work after a switch-off was cancelled. It
// goes by the VM alone, because a stop may have been sent already; that cannot
// be taken back.
func (s *Service) switchResume(ctx context.Context, w *switchWork) (time.Duration, error) {
	switch {
	case w.running() && w.foreign:
		// Hive had not begun, or lost the lock: the drain is not its own.
		return 0, s.settle(ctx, w, domain.SwitchOn, "")
	case w.running():
		err := s.mut().CancelDrain(ctx, w.vm.ID)
		if err == nil {
			return 0, s.settle(ctx, w, domain.SwitchOn, "")
		}
		if w.failures++; w.failures < maxAttempts {
			return s.Timing.Retry, nil
		}
		s.log().Error("ALERT switch: cancel drain failed, the agent may stay idle", "agent_id", w.ID, "nexus_vm_id", w.NexusVMID)
		return 0, s.settle(ctx, w, domain.SwitchOn, "It runs, but may stay idle for a while, because cancelling the drain failed: "+err.Error())
	case w.foreign, w.vm.Draining:
		return s.Timing.Retry, nil
	}
	return 0, s.advanceSwitch(ctx, w, domain.SwitchUpdating)
}

// switchUpdate applies to the stopped VM what changed while the agent was off.
func (s *Service) switchUpdate(ctx context.Context, w *switchWork) (time.Duration, error) {
	prof, err := s.Resolve(ctx, w.Agent)
	if err != nil {
		return s.unresolved(ctx, w, err)
	}
	w.Switch.TargetRevision = targetRevision(prof)
	runtime := s.runtime(ctx, w.Agent, prof)
	switch {
	case w.running(): // someone else started it
		return 0, s.advanceSwitch(ctx, w, domain.SwitchVerifying)
	case w.vm.Draining:
		return s.Timing.Retry, nil
	case w.vm.StoppedItself() && !w.held:
		// Keep Nexus from restarting it during the update.
		if err := s.mut().Stop(ctx, w.vm.ID, stopGraceSec); err != nil {
			return s.retryOrGiveUp(ctx, w, "the stopped VM could not be held", err)
		}
		w.held = true
		return 0, nil
	}

	image, err := s.switchTarget(ctx, w, runtime)
	if errors.Is(err, errReports) {
		return s.Timing.Retry, err
	}
	if err != nil {
		return 0, s.giveUp(ctx, w, err.Error())
	}
	if image != "" {
		ok, err := s.VMs.HasImage(ctx, w.vm.NodeID, image)
		if err != nil {
			return s.retryOrGiveUp(ctx, w, "its image could not be checked", err)
		}
		if !ok {
			return 0, s.giveUp(ctx, w, fmt.Sprintf("image %s is not on node %q", image, w.vm.NodeID))
		}
		opts, err := s.targetImageOptions(ctx, w.ID)
		if err != nil {
			return s.retryOrGiveUp(ctx, w, "its wake spec could not be read", err)
		}
		if err := s.mut().SetImage(ctx, w.vm.ID, image, opts); err != nil {
			_, answered := domain.AsRemoteAnswer(err)
			if w.failures >= maxAttempts-1 && answered {
				// Nexus deletes the old container first, so without this the VM
				// could not even start on its old image.
				if err := s.mut().SetImage(ctx, w.vm.ID, w.vm.Image, domain.SetImageOptions{}); err != nil {
					s.log().Warn("switch: restore image", "agent_id", w.ID, "err", s.scrubSwitch(w, err.Error()))
				}
			}
			return s.retryOrGiveUp(ctx, w, "its image could not be changed", err)
		}
		s.recordManagedImage(ctx, w.ID, image)
	}
	set := map[string]string{}
	want := s.wantEnv(ctx, runtime, w.ID)
	for k := range changedEnv(want, w.vm.Env) {
		set[k] = want[k]
	}
	if len(set) > 0 {
		if err := s.mut().PatchEnv(ctx, w.vm.ID, set, nil); err != nil {
			return s.retryOrGiveUp(ctx, w, "its environment could not be changed", err)
		}
	}
	return 0, s.advanceSwitch(ctx, w, domain.SwitchStarting)
}

func (s *Service) switchStart(ctx context.Context, w *switchWork) (time.Duration, error) {
	if w.vm.Draining {
		return s.Timing.Retry, nil
	}
	if !w.running() {
		// Switched on while paused: it starts once it is resumed.
		if b, ok := asHoldBlock(s.checkPause(ctx, w.ID)); ok {
			return s.Timing.Retry, s.note(ctx, w, "Waiting to start: "+b.Detail)
		}
		if err := s.mut().Start(ctx, w.vm.ID); err != nil {
			return s.retryOrGiveUp(ctx, w, "the VM could not be started", err)
		}
	}
	return 0, s.advanceSwitch(ctx, w, domain.SwitchVerifying)
}

// switchVerify waits until the agent runs with its profile. The time during
// which Nexus could not be reached does not count.
func (s *Service) switchVerify(ctx context.Context, w *switchWork) (time.Duration, error) {
	if w.since.IsZero() {
		w.since = time.Now()
	}
	last := "its VM is " + w.vm.State
	if w.running() {
		// Lower when the profile was removed after the start.
		want := w.Switch.TargetRevision
		prof, err := s.Resolve(ctx, w.Agent)
		if err == nil {
			want = min(want, targetRevision(prof))
		} else {
			prof = nil
		}
		st, err := s.VMs.DrainStatus(ctx, w.vm.ID)
		switch {
		case err != nil:
			last = err.Error()
		case st.Error != "":
			return 0, s.giveUp(ctx, w, "it could not start with its profile: "+st.Error)
		case st.Ready == nil || st.ProfileRevision == nil:
			last = "its Adjutant cannot report the profile"
		case *st.Ready && int64(*st.ProfileRevision) >= want:
			// Record the verified state first, so whoever sees the switch
			// on sees its new baseline too.
			s.recordVerified(ctx, w.ID, w.vm.Image, domain.VerifiedSourceSwitchOn, w.Switch.ChangedBy, prof)
			if err := s.settle(ctx, w, domain.SwitchOn, ""); err != nil {
				return 0, err
			}
			s.recordApplied(ctx, w.ID, int64(*st.ProfileRevision), s.runtime(ctx, w.Agent, prof), prof)
			return 0, nil
		default:
			last = fmt.Sprintf("ready=%t, profile revision %d of %d", *st.Ready, int64(*st.ProfileRevision), want)
		}
	}
	if time.Since(w.since) >= s.Timing.VerifyTimeout {
		return 0, s.giveUp(ctx, w, fmt.Sprintf("it was not ready within %s: %s", s.Timing.VerifyTimeout, last))
	}
	return s.Timing.VerifyPoll, nil
}

// retryOrGiveUp handles a failed request. Only answers from Nexus use up the
// attempts: while it cannot be reached, Hive waits.
func (s *Service) retryOrGiveUp(ctx context.Context, w *switchWork, what string, err error) (time.Duration, error) {
	s.log().Warn("switch: request failed", "agent_id", w.ID, "step", w.step, "err", s.scrubSwitch(w, err.Error()))
	if _, ok := domain.AsRemoteAnswer(err); ok {
		if w.failures++; w.failures >= maxAttempts {
			return 0, s.giveUp(ctx, w, what+": "+err.Error())
		}
	}
	return s.Timing.Retry, nil
}

// giveUp settles w with the reason. An agent that cannot be switched off goes
// back to work; one that cannot be started stays wanted on.
func (s *Service) giveUp(ctx context.Context, w *switchWork, reason string) error {
	if err := ctx.Err(); err != nil {
		return err // makes every request fail; that is no outcome
	}
	if w.Switch.Enabled {
		return s.settle(ctx, w, domain.SwitchFailed, "It did not start: "+reason)
	}
	if w.vm == nil && w.step != domain.SwitchQueued {
		return s.settle(ctx, w, domain.SwitchOff, "It is off, but cannot be started again: "+reason)
	}
	msg, step := "It was not switched off: "+reason, domain.SwitchOn
	if w.vm != nil && w.vm.State != domain.VMStateRunning {
		step = domain.SwitchFailed
	} else if w.vm != nil && w.step != domain.SwitchQueued && CheckVMAgent(w.vm, w.ID) == nil {
		if err := s.mut().CancelDrain(ctx, w.vm.ID); err != nil {
			s.log().Error("ALERT switch: cancel drain failed, the agent may stay idle", "agent_id", w.ID, "nexus_vm_id", w.NexusVMID)
			msg += ". Cancelling the drain failed too, so it may stay idle for a while"
		}
	}
	w.Switch.Enabled = true
	return s.settle(ctx, w, step, msg)
}

// note shows why a step takes longer, or clears that.
func (s *Service) note(ctx context.Context, w *switchWork, msg string) error {
	if msg = s.scrubSwitch(w, msg); msg == w.Switch.Error {
		return nil
	}
	w.Switch.Error = msg
	return s.Store.UpdateAgentSwitch(ctx, w.ID, &w.Switch)
}

// advanceSwitch persists the next step before it acts.
func (s *Service) advanceSwitch(ctx context.Context, w *switchWork, next domain.SwitchStep) error {
	w.Switch.Step, w.Switch.Error = next, ""
	return s.saveSwitch(ctx, w)
}

func (s *Service) settle(ctx context.Context, w *switchWork, step domain.SwitchStep, msg string) error {
	if step == domain.SwitchOn {
		if err := s.followUp(ctx, w); err != nil {
			return err
		}
	}
	w.Switch.Step, w.Switch.Error, w.Switch.Now = step, s.scrubSwitch(w, msg), false
	if err := s.saveSwitch(ctx, w); err != nil {
		return err
	}
	err := s.Store.ReleaseReplacementLock(ctx, w.ID, switchHolder, false)
	if err != nil && !errors.Is(err, domain.ErrReplacementLocked) {
		s.log().Warn("switch: release lock (it expires by itself)", "agent_id", w.ID, "err", err)
	}
	wake(s.kick) // a queued replacement may have waited for the lock
	return nil
}

func (s *Service) saveSwitch(ctx context.Context, w *switchWork) error {
	if err := s.Store.UpdateAgentSwitch(ctx, w.ID, &w.Switch); err != nil {
		return err
	}
	s.auditSwitch("agent.switch."+string(w.Switch.Step), w.Agent)
	return nil
}

// scrubSwitch removes environment values from msg, in case Nexus or the agent
// echoed one.
func (s *Service) scrubSwitch(w *switchWork, msg string) string {
	var values []string
	for _, vars := range s.runtimeEnv(context.Background()) {
		for _, v := range vars {
			values = append(values, v)
		}
	}
	if w.vm != nil {
		for k, v := range w.vm.Env {
			if k != AgentNameEnv {
				values = append(values, v)
			}
		}
	}
	return scrubValues(msg, values)
}

func (s *Service) auditSwitch(action string, a *domain.Agent) {
	s.log().Info("audit", "actor", a.Switch.ChangedBy, "action", action, "agent_id", a.ID, "nexus_vm_id", a.NexusVMID,
		"enabled", a.Switch.Enabled, "now", a.Switch.Now, "step", string(a.Switch.Step), "error", a.Switch.Error,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano))
}
