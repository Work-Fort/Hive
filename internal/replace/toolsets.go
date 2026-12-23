// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

var (
	// ErrImageNotOnNode is returned for a report of an image the node lacks.
	ErrImageNotOnNode = errors.New("the image is not on the node")
	// ErrNexus is returned when Nexus could not be asked about a report.
	ErrNexus = errors.New("the image could not be checked")
	// ErrImageListed is returned for a report of an image among the runtime images.
	ErrImageListed = errors.New("the image is listed in the runtime images, so it cannot belong to a tool set")

	// errReports tells a failed database read from a refusal.
	errReports = errors.New("the reported images could not be read")
)

// QueuedAgent is an agent that gets a reported image.
type QueuedAgent struct {
	AgentID       string `json:"agent_id"`
	ReplacementID string `json:"replacement_id"`
}

// SkippedAgent is an agent of the tool set that does not get a reported image.
type SkippedAgent struct {
	AgentID string `json:"agent_id"`
	Reason  string `json:"reason"`
}

// ReportImage stores that image i was built and is on its node, and queues the
// replacement of the agents that should run it, except the agent reporter (the
// caller, when it is an agent): an agent does not replace itself.
func (s *Service) ReportImage(ctx context.Context, i *domain.ToolSetImage, reporter string) (queued []QueuedAgent, skipped []SkippedAgent, err error) {
	if s == nil {
		return nil, nil, ErrDisabled
	}
	if err := i.Normalize(); err != nil {
		return nil, nil, err
	}
	if len(s.images(ctx).find(func(image string) bool { return image == i.Image })) > 0 {
		return nil, nil, fmt.Errorf("%w: %s", ErrImageListed, i.Image)
	}
	if _, err := s.Store.GetToolSet(ctx, i.ToolSet); err != nil {
		return nil, nil, err
	}
	ok, err := s.VMs.HasImage(ctx, i.NodeID, i.Image)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrNexus, err)
	}
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s, node %q", ErrImageNotOnNode, i.Image, i.NodeID)
	}
	if err := s.Store.AddToolSetImage(ctx, i); err != nil {
		return nil, nil, err
	}

	// The report counts now, so all agents get it even if the caller leaves.
	ctx = context.WithoutCancel(ctx)
	agents, err := s.Store.ListAgents(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	open, err := s.Store.ListOpenReplacements(ctx)
	if err != nil {
		return nil, nil, err
	}
	replacing := map[string]bool{}
	for _, r := range open {
		replacing[r.AgentID] = true
	}
	for _, a := range agents {
		if a.ToolSet != i.ToolSet {
			continue
		}
		if reporter != "" && a.ID == reporter {
			skipped = append(skipped, SkippedAgent{a.ID, "it reported the image; another agent or a person has to replace it"})
			continue
		}
		r, err := s.queueImage(ctx, a, i, replacing[a.ID])
		if err != nil {
			skipped = append(skipped, SkippedAgent{a.ID, err.Error()})
			continue
		}
		queued = append(queued, QueuedAgent{a.ID, r.ID})
	}
	return queued, skipped, nil
}

// queueImage queues the replacement of agent, or returns why it does not need
// i. replacing means that the agent may be on its way to another image.
func (s *Service) queueImage(ctx context.Context, agent *domain.Agent, i *domain.ToolSetImage, replacing bool) (*domain.AgentReplacement, error) {
	if !agent.Switch.Enabled {
		return nil, ErrSwitchedOff
	}
	if agent.NexusVMID == "" {
		return nil, ErrNoVM
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return nil, fmt.Errorf("its profile does not resolve: %w", err)
	}
	runtime := s.runtime(ctx, agent, prof)
	if !domain.RuntimesEquivalent(runtime, i.Runtime) {
		return nil, fmt.Errorf("its runtime is %q", runtime)
	}
	if !strings.EqualFold(runtime, i.Runtime) {
		// An image built for the alias only stands in for one of the runtime.
		exact, err := s.currentExactImage(ctx, agent.ToolSet, runtime, i.NodeID)
		if err != nil {
			return nil, err
		}
		if exact != "" {
			return nil, fmt.Errorf("its runtime is %q, and image %s of tool set %q is reported for it", runtime, exact, agent.ToolSet)
		}
	}
	vmCtx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	vm, err := s.VMs.GetVM(vmCtx, agent.NexusVMID)
	if err != nil {
		return nil, err
	}
	if err := CheckVMAgent(vm, agent.ID); err != nil {
		return nil, err
	}
	if vm.NodeID != i.NodeID {
		return nil, fmt.Errorf("its VM is on node %q", vm.NodeID)
	}
	if vm.Image == i.Image && !replacing {
		return nil, errors.New("it runs this image already")
	}
	return s.queueToolSet(ctx, agent, prof, i.ReportedBy, i.Image)
}

// currentImage returns the image that agents of set should run, or "". An
// image built for runtime wins over one built for its alias (see
// domain.RuntimesEquivalent).
func (s *Service) currentImage(ctx context.Context, set, runtime, nodeID string) (string, error) {
	return s.findCurrentImage(ctx, set, runtime, nodeID, true)
}

// currentExactImage is currentImage without the alias fallback.
func (s *Service) currentExactImage(ctx context.Context, set, runtime, nodeID string) (string, error) {
	return s.findCurrentImage(ctx, set, runtime, nodeID, false)
}

func (s *Service) findCurrentImage(ctx context.Context, set, runtime, nodeID string, alias bool) (string, error) {
	reports, err := s.Store.ListToolSetImages(ctx, set, "")
	if err != nil {
		return "", fmt.Errorf("%w: %w", errReports, err)
	}
	current := domain.CurrentToolSetImages(reports)
	for _, i := range current {
		if strings.EqualFold(i.Runtime, runtime) && i.NodeID == nodeID {
			return i.Image, nil
		}
	}
	if alias {
		for _, i := range current {
			if domain.RuntimesEquivalent(i.Runtime, runtime) && i.NodeID == nodeID {
				return i.Image, nil
			}
		}
	}
	return "", nil
}

// target returns the image that agent needs in vm for runtime, or "" to keep
// the current one. fromSet means that the agent's tool set decided.
func (s *Service) target(ctx context.Context, agent *domain.Agent, runtime string, vm *nexus.VM) (image string, fromSet bool, err error) {
	reports, err := s.Store.ListToolSetImages(ctx, "", vm.Image)
	if err != nil {
		return "", false, fmt.Errorf("%w: %w", errReports, err)
	}
	if agent.ToolSet != "" {
		current, err := s.currentImage(ctx, agent.ToolSet, runtime, vm.NodeID)
		switch {
		case err != nil:
			return "", false, err
		case current == vm.Image:
			return "", true, nil
		case current != "":
			return current, true, nil
		case len(reports) > 0 && reports[0].ToolSet == agent.ToolSet && domain.RuntimesEquivalent(reports[0].Runtime, runtime):
			return "", false, nil // an older or failed image of the set
		}
	} else if len(reports) > 0 {
		return "", false, fmt.Errorf("image %s belongs to tool set %q, but the agent has no tool set any more; an operator must set a generic image on VM %s first",
			vm.Image, reports[0].ToolSet, vm.ID)
	}
	image, err = s.images(ctx).target(runtime, vm.Image)
	if err != nil && len(reports) > 0 {
		err = fmt.Errorf("image %s was built for runtime %q of tool set %q, and no image of tool set %q is reported for runtime %q on node %q",
			vm.Image, reports[0].Runtime, reports[0].ToolSet, agent.ToolSet, runtime, vm.NodeID)
	}
	return image, false, err
}

// switchTarget is target for an agent that is switched on. That has no
// rollback, so the agent keeps any image of its set that did not fail, also one
// built for the alias of its runtime; followUp then moves it to an image built
// for its runtime itself.
func (s *Service) switchTarget(ctx context.Context, w *switchWork, runtime string) (string, error) {
	if w.ToolSet != "" {
		reports, err := s.Store.ListToolSetImages(ctx, w.ToolSet, w.vm.Image)
		if err != nil {
			return "", fmt.Errorf("%w: %w", errReports, err)
		}
		for _, i := range reports {
			if i.Failed == "" && domain.RuntimesEquivalent(i.Runtime, runtime) {
				return "", nil
			}
		}
	}
	image, _, err := s.target(ctx, w.Agent, runtime, w.vm)
	return image, err
}

// followUp queues the replacement of an agent that is on again, but not on the
// current image of its tool set. It can roll back, which switching on cannot.
func (s *Service) followUp(ctx context.Context, w *switchWork) error {
	if w.ToolSet == "" || w.vm == nil || CheckVMAgent(w.vm, w.ID) != nil {
		return nil
	}
	prof, err := s.Resolve(ctx, w.Agent)
	if err != nil {
		s.log().Warn("switch: the tool set's image was not checked", "agent_id", w.ID, "err", err)
		return nil
	}
	image, err := s.currentImage(ctx, w.ToolSet, s.runtime(ctx, w.Agent, prof), w.vm.NodeID)
	if err != nil || image == "" || image == w.vm.Image {
		return err
	}
	_, err = s.queueToolSet(ctx, w.Agent, prof, w.Switch.ChangedBy, image)
	return err
}

// failImage marks r's image as failed, so that no other agent gets it. It must
// come before the rollback is stored, or a restarted Hive would skip it.
func (s *Service) failImage(ctx context.Context, r *domain.AgentReplacement, reason string) error {
	pending, err := s.Store.FailToolSetImage(ctx, r.TargetImage, reason,
		scrubValues(fmt.Sprintf("Not started: image %s failed on agent %s. %s", r.TargetImage, r.AgentID, reason), nil))
	if err != nil {
		return err
	}
	s.audit("tool_set.image_failed", r, "reason", reason)
	for _, p := range pending {
		s.audit("agent.replacement.failed", p)
		s.failed()
	}
	return nil
}
