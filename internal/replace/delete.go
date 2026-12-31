// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/Work-Fort/Hive/internal/domain"
)

// ErrOtherAgentsVM: the VM runs another agent, so Hive won't delete it.
var ErrOtherAgentsVM = errors.New("the VM belongs to another agent")

// ErrNoNexus: Hive has no Nexus that could delete a VM.
var ErrNoNexus = errors.New("Hive has no Nexus URL configured")

// AgentVM is a VM that LocateAgentVM found.
type AgentVM struct {
	id   string
	node interface {
		DeleteVM(context.Context, string) error
	}
	forget func(id string)
}

// LocateAgentVM finds the VM of an agent that is being deleted: on the node at
// nodeURL, else through the configured Nexus, as a wake does. It returns nil
// when neither has the VM any more. The VM may lack the agent's name, but it must
// not name another agent.
func (s *Service) LocateAgentVM(ctx context.Context, nodeURL, vmID, agentID string) (*AgentVM, error) {
	if s == nil {
		return nil, ErrNoNexus
	}
	var nodes []VMs
	if nodeURL != "" && s.Node != nil {
		node, err := s.Node(nodeURL)
		if err != nil {
			return nil, fmt.Errorf("the agent's node can't be used: %w", err)
		}
		nodes = append(nodes, node)
	}
	if s.VMs != nil {
		nodes = append(nodes, s.VMs)
	}
	if len(nodes) == 0 {
		return nil, ErrNoNexus
	}
	for _, node := range nodes {
		vm, err := node.GetVM(ctx, vmID)
		if errors.Is(err, domain.ErrVMNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the agent's VM: %w", err)
		}
		if name := vm.Env[AgentNameEnv]; name != "" && name != agentID {
			return nil, fmt.Errorf("%w according to its %s: %s", ErrOtherAgentsVM, AgentNameEnv, vmID)
		}
		d, ok := node.(interface {
			DeleteVM(context.Context, string) error
		})
		if !ok {
			return nil, ErrNoNexus
		}
		return &AgentVM{id: vmID, node: d, forget: s.mounted.forget}, nil
	}
	return nil, nil
}

// Delete has Nexus stop and delete the VM, which detaches its drives and keeps
// them. A VM that is gone already counts as deleted.
func (v *AgentVM) Delete(ctx context.Context) error {
	v.forget(v.id)
	defer v.forget(v.id)
	err := v.node.DeleteVM(ctx, v.id)
	if err == nil || errors.Is(err, domain.ErrVMNotFound) || domain.RemoteStatus(err) == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("delete the agent's VM: %w", err)
}
