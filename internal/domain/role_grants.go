// SPDX-License-Identifier: Apache-2.0
package domain

import "context"

// RoleGrantStore persists the roles of people: granted to a person directly,
// or to a team, whose "user" members then hold them. Agents have their own
// roles (AgentStore.SetAgentRoles) and never get any from here, and a grant
// gives nobody rights in Hive: other services read the result from
// TeamDirectory.UserRoleIDs.
//
// Only the exact role is held, never its parents: whoever may edit a role
// picks its parent, so inheriting would hand out roles they can't write.
//
// Every change bumps the directory revision in the same transaction.
type RoleGrantStore interface {
	// GrantUserRole grants a role to the person with this exact OIDC subject,
	// who needn't be known yet. ErrNotFound without the role, ErrInvalidRole
	// for a malformed principal or the ID of an agent. Granting again keeps
	// the first grant and changes nothing.
	GrantUserRole(ctx context.Context, principal, roleID string, by Actor) error
	// RevokeUserRole returns ErrNotFound when there is no such direct grant.
	RevokeUserRole(ctx context.Context, principal, roleID string) error
	// ListUserRoles returns the roles granted directly, ordered by name.
	ListUserRoles(ctx context.Context, principal string) ([]*Role, error)

	// GrantTeamRole is GrantUserRole for a live team, else ErrNotFound.
	GrantTeamRole(ctx context.Context, teamID, roleID string, by Actor) error
	// RevokeTeamRole returns ErrNotFound when there is no such grant.
	RevokeTeamRole(ctx context.Context, teamID, roleID string) error
	// ListTeamRoles returns the roles granted to a live team, ordered by name.
	ListTeamRoles(ctx context.Context, teamID string) ([]*Role, error)
}
