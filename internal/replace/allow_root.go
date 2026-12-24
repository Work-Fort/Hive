// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// setImageOptions asks Nexus to allow a root (USER 0) image when the wake
// spec says so; otherwise it sends nothing, so Nexus keeps the VM's setting.
func setImageOptions(spec *domain.AgentWakeSpec) nexus.SetImageOptions {
	if spec == nil || !spec.AllowRoot {
		return nexus.SetImageOptions{}
	}
	return nexus.SetImageOptions{AllowRoot: true, AllowRootReason: spec.AllowRootReason}
}

// targetImageOptions are the SetImage options for moving the agent's VM to a
// new image, from its wake spec; an agent without one gets none. A rollback
// to the VM's previous image uses none, so Nexus keeps the VM's setting.
func (s *Service) targetImageOptions(ctx context.Context, agentID string) (nexus.SetImageOptions, error) {
	spec, err := s.Store.GetAgentWakeSpec(ctx, agentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nexus.SetImageOptions{}, nil
	}
	if err != nil {
		return nexus.SetImageOptions{}, fmt.Errorf("read the wake spec: %w", err)
	}
	return setImageOptions(spec), nil
}
