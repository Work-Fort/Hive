// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// SetRoleOwnerInput changes the owning team of a role.
type SetRoleOwnerInput struct {
	ID   string `path:"id" doc:"Role ID"`
	Body struct {
		OwnerTeamID string `json:"owner_team_id" doc:"ID of the owning team; empty removes the owner"`
	}
}

// SetRoleLockInput changes the lock setting of a role.
type SetRoleLockInput struct {
	ID   string `path:"id" doc:"Role ID"`
	Body struct {
		Lock string `json:"lock" enum:"inherit,locked,unlocked" doc:"inherit follows the owning team; locked and unlocked override it"`
	}
}

// roleOwnerTeam returns the team that owns role, or nil without an owner. A
// team that no longer exists counts as no owner, so such a role needs a "*"
// grant and one bad row doesn't break the list of all roles.
func roleOwnerTeam(ctx context.Context, store domain.Store, role *domain.Role) (*domain.Team, error) {
	if role.OwnerTeamID == "" {
		return nil, nil
	}
	team, err := store.GetTeam(ctx, role.OwnerTeamID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	return team, err
}

// teamScope is the team a grant is checked against; "" needs a "*" grant.
func teamScope(team *domain.Team) string {
	if team == nil {
		return ""
	}
	return team.ID
}

func scopeLabel(team *domain.Team) string {
	if team == nil {
		return `all teams (a rule with team "*")`
	}
	return "team " + team.Name
}

// authorizeRoleWrite is the one check for every write to a role or its
// documents: role:write on the owning team (a "*" grant without an owner),
// plus role:lock while the role is locked. The denial says which one it is.
func authorizeRoleWrite(ctx context.Context, store domain.Store, authz *AuthzService, role *domain.Role) error {
	team, err := roleOwnerTeam(ctx, store, role)
	if err != nil {
		return err
	}
	if err := authz.AuthorizeREST(ctx, "role:write", teamScope(team)); err != nil {
		return fmt.Errorf("%w: role:write on %s is needed to change role %q; ask a holder of role:write for it (%v)",
			domain.ErrPermissionDenied, scopeLabel(team), role.Name, err)
	}
	if locked, why := role.EffectiveLock(team); locked {
		return requireRoleLock(ctx, authz, role, team, why)
	}
	return nil
}

// authorizeRoleEntry guards a role that a team gets, by creation or by a move.
// A role that is explicitly unlocked is exempt from the team's lock, so
// bringing one in takes role:lock like changing the lock does.
func authorizeRoleEntry(ctx context.Context, store domain.Store, authz *AuthzService, role *domain.Role) error {
	if role.OwnerTeamID != "" {
		if _, err := store.GetTeam(ctx, role.OwnerTeamID); err != nil {
			return err
		}
	}
	if err := authorizeRoleWrite(ctx, store, authz, role); err != nil {
		return err
	}
	if role.LockMode != domain.RoleLockUnlocked {
		return nil
	}
	team, err := roleOwnerTeam(ctx, store, role)
	if err != nil {
		return err
	}
	return requireRoleLock(ctx, authz, role, team, "an unlocked role is exempt from the lock of its team")
}

func requireRoleLock(ctx context.Context, authz *AuthzService, role *domain.Role, team *domain.Team, why string) error {
	if err := authz.AuthorizeREST(ctx, "role:lock", teamScope(team)); err != nil {
		return fmt.Errorf("%w: %s, so role:lock on %s is needed besides role:write to change role %q; ask a holder of role:lock (%v)",
			domain.ErrPermissionDenied, why, scopeLabel(team), role.Name, err)
	}
	return nil
}

// authorizeRoleLockChange guards a change of the lock of a role: role:write
// and role:lock, whether or not the role is locked now.
func authorizeRoleLockChange(ctx context.Context, store domain.Store, authz *AuthzService, role *domain.Role) error {
	team, err := roleOwnerTeam(ctx, store, role)
	if err != nil {
		return err
	}
	if err := authz.AuthorizeREST(ctx, "role:write", teamScope(team)); err != nil {
		return fmt.Errorf("%w: role:write on %s is needed to change role %q; ask a holder of role:write for it (%v)",
			domain.ErrPermissionDenied, scopeLabel(team), role.Name, err)
	}
	return requireRoleLock(ctx, authz, role, team, "changing the lock needs it")
}

// authorizeRoleOwnerChange guards moving a role to newOwner: write access for
// the old and the new owner, and role:lock where the role is locked.
func authorizeRoleOwnerChange(ctx context.Context, store domain.Store, authz *AuthzService, role *domain.Role, newOwner string) error {
	if err := authorizeRoleWrite(ctx, store, authz, role); err != nil {
		return err
	}
	if newOwner == role.OwnerTeamID {
		return nil
	}
	moved := *role
	moved.OwnerTeamID = newOwner
	return authorizeRoleEntry(ctx, store, authz, &moved)
}

// loadRoleForWrite returns the role id for a write. A missing role is only
// reported to callers that may write roles at all.
func loadRoleForWrite(ctx context.Context, store domain.Store, authz *AuthzService, id string) (*domain.Role, error) {
	role, err := store.GetRole(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		if authErr := authz.AuthorizeRESTAny(ctx, "", "role:write"); authErr != nil {
			return nil, authErr
		}
	}
	return role, err
}

// roleResp renders a role with its lock state.
func roleResp(ctx context.Context, store domain.Store, r *domain.Role) (roleResponse, error) {
	team, err := roleOwnerTeam(ctx, store, r)
	if err != nil {
		return roleResponse{}, err
	}
	return roleToResponse(r, team), nil
}

func registerRoleOwnerLockRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "set-role-owner",
		Method:      http.MethodPut,
		Path:        "/v1/roles/{id}/owner",
		Summary:     "Change the owning team of a role",
		Description: "Needs role:write for the old and the new owner (a \"*\" grant for no owner), and role:lock while the role is locked.",
		Tags:        []string{"Roles"},
	}, func(ctx context.Context, input *SetRoleOwnerInput) (*RoleOutput, error) {
		role, err := loadRoleForWrite(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeRoleOwnerChange(ctx, store, authz, role, input.Body.OwnerTeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseBuiltinRole(ctx, store, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.SetRoleOwner(ctx, input.ID, input.Body.OwnerTeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "role.owner", input.Body.OwnerTeamID, "", "role_id", role.ID, "role", role.Name, "old_owner_team_id", role.OwnerTeamID)
		return roleOutput(ctx, store, input.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID: "set-role-lock",
		Method:      http.MethodPut,
		Path:        "/v1/roles/{id}/lock",
		Summary:     "Lock or unlock a role",
		Description: "inherit follows the owning team's setting. Needs role:write and role:lock, in either direction.",
		Tags:        []string{"Roles"},
	}, func(ctx context.Context, input *SetRoleLockInput) (*RoleOutput, error) {
		role, err := loadRoleForWrite(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeRoleLockChange(ctx, store, authz, role); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseBuiltinRole(ctx, store, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.SetRoleLock(ctx, input.ID, input.Body.Lock); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "role.lock", role.OwnerTeamID, "", "role_id", role.ID, "role", role.Name,
			"old_lock", role.LockMode, "lock", input.Body.Lock)
		return roleOutput(ctx, store, input.ID)
	})
}

func roleOutput(ctx context.Context, store domain.Store, id string) (*RoleOutput, error) {
	r, err := store.GetRole(ctx, id)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	resp, err := roleResp(ctx, store, r)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	return &RoleOutput{Body: resp}, nil
}
