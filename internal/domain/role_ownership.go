// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"fmt"
)

// RoleOwnershipReader is what CheckRoleOwnership reads.
type RoleOwnershipReader interface {
	GetRole(ctx context.Context, id string) (*Role, error)
	ListRoles(ctx context.Context, parentID string) ([]*Role, error)
	GetTeam(ctx context.Context, id string) (*Team, error)
}

// CheckRoleOwnership validates the owner of a role against its parent and its
// children. A role with an owner can only be the parent of roles with the
// same owner, so one team's edit never changes another team's agents; a role
// may always have a parent without an owner. roleID is empty for a new role.
func CheckRoleOwnership(ctx context.Context, r RoleOwnershipReader, roleID, name, ownerTeamID, parentID string) error {
	if ownerTeamID != "" {
		if _, err := r.GetTeam(ctx, ownerTeamID); err != nil {
			return err
		}
	}
	if parentID != "" {
		parent, err := r.GetRole(ctx, parentID)
		if err != nil {
			return err
		}
		if parent.OwnerTeamID != "" && parent.OwnerTeamID != ownerTeamID {
			return fmt.Errorf("%w: parent role %q belongs to another team than %q", ErrInvalidRole, parent.Name, name)
		}
	}
	if roleID != "" && ownerTeamID != "" {
		children, err := r.ListRoles(ctx, roleID)
		if err != nil {
			return err
		}
		for _, c := range children {
			if c.OwnerTeamID != ownerTeamID {
				return fmt.Errorf("%w: child role %q has another owner than %q", ErrInvalidRole, c.Name, name)
			}
		}
	}
	return nil
}
