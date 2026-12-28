// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Roles of people. They are read by other services from role_ids in
// GET /v1/directory/teams and give nobody rights in Hive.

type UserRolesInput struct {
	Principal string `path:"principal" doc:"The person's exact OIDC sub, percent-encoded"`
}

type UserRoleInput struct {
	Principal string `path:"principal" doc:"The person's exact OIDC sub, percent-encoded"`
	RoleID    string `path:"role_id" doc:"Role ID"`
}

type TeamRoleInput struct {
	ID     string `path:"id" doc:"Team ID"`
	RoleID string `path:"role_id" doc:"Role ID"`
}

// roleRecords is a JSON array of workfort.hive.v1.RoleRecord.
type roleRecords struct{ raw []byte }

func (r roleRecords) MarshalJSON() ([]byte, error) { return r.raw, nil }

// Schema describes the array.
func (roleRecords) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeArray, Items: protoSchema(&hivev1.RoleRecord{})}
}

type RoleRecordsOutput struct {
	Body roleRecords
}

func rolesToRecords(ctx context.Context, store domain.Store, roles []*domain.Role) (*RoleRecordsOutput, error) {
	items := make([][]byte, len(roles))
	for i, r := range roles {
		resp, err := roleResp(ctx, store, r)
		if err != nil {
			return nil, err
		}
		rec, err := asRecord(resp, &hivev1.RoleRecord{})
		if err != nil {
			return nil, err
		}
		if items[i], err = wire.Marshal(rec); err != nil {
			return nil, err
		}
	}
	raw := append([]byte("["), bytes.Join(items, []byte(","))...)
	return &RoleRecordsOutput{Body: roleRecords{raw: append(raw, ']')}}, nil
}

// authorizeRoleGrant returns the role when the caller may grant and revoke it,
// which takes the same rights as changing it.
func authorizeRoleGrant(ctx context.Context, store domain.Store, authz *AuthzService, roleID string) (*domain.Role, error) {
	role, err := loadRoleForWrite(ctx, store, authz, roleID)
	if err != nil {
		return nil, err
	}
	return role, authorizeRoleWrite(ctx, store, authz, role)
}

// authorizeTeamRoleGrant is authorizeRoleGrant for a grant to a team, which
// takes team:manage on that team as well.
func authorizeTeamRoleGrant(ctx context.Context, store domain.Store, authz *AuthzService, teamID, roleID string) (*domain.Role, error) {
	role, err := authorizeRoleGrant(ctx, store, authz, roleID)
	if err != nil {
		return nil, err
	}
	if err := authz.AuthorizeREST(ctx, "team:manage", teamID); err != nil {
		return nil, fmt.Errorf("%w: team:manage on team %q is needed besides the rights on role %q (%v)",
			domain.ErrPermissionDenied, teamID, role.Name, err)
	}
	return role, nil
}

func registerRoleGrantRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Roles"}
	const rights = "Needs role:write on the role's owning team (a \"*\" grant without an owner), and role:lock while the role is locked. "
	const teamRights = rights + "Also needs team:manage on the team. "
	const people = "For people only: agents never get roles from this. It gives no rights in Hive; other services read role_ids in GET /v1/directory/teams. "

	huma.Register(api, huma.Operation{
		OperationID: "list-user-roles",
		Method:      http.MethodGet,
		Path:        "/v1/users/{principal}/roles",
		Summary:     "List the roles granted directly to a person",
		Description: "Roles that the person holds through a team are not included. Needs role:read, and team:read or team:manage for all teams.",
		Tags:        tags,
	}, func(ctx context.Context, input *UserRolesInput) (*RoleRecordsOutput, error) {
		if err := authz.AuthorizeRESTReadRole(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, "", "team:read", "team:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		roles, err := store.ListUserRoles(ctx, input.Principal)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out, err := rolesToRecords(ctx, store, roles)
		return out, mapDomainErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "grant-user-role",
		Method:        http.MethodPut,
		Path:          "/v1/users/{principal}/roles/{role_id}",
		Summary:       "Grant a role to a person",
		Description:   rights + people + "Granting it again changes nothing.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *UserRoleInput) (*struct{}, error) {
		role, err := authorizeRoleGrant(ctx, store, authz, input.RoleID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.GrantUserRole(ctx, input.Principal, role.ID, callerActor(ctx)); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "role.user.grant", role.OwnerTeamID, input.Principal, "role_id", role.ID, "role", role.Name)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "revoke-user-role",
		Method:        http.MethodDelete,
		Path:          "/v1/users/{principal}/roles/{role_id}",
		Summary:       "Revoke a role granted directly to a person",
		Description:   rights + "The person still holds the role while a team they are in has it.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *UserRoleInput) (*struct{}, error) {
		role, err := authorizeRoleGrant(ctx, store, authz, input.RoleID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.RevokeUserRole(ctx, input.Principal, role.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "role.user.revoke", role.OwnerTeamID, input.Principal, "role_id", role.ID, "role", role.Name)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-team-roles",
		Method:      http.MethodGet,
		Path:        "/v1/teams/{id}/roles",
		Summary:     "List the roles granted to the people of a team",
		Description: "Not the roles that the team owns. Needs role:read, and team:read or team:manage on the team.",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*RoleRecordsOutput, error) {
		if err := authz.AuthorizeRESTReadRole(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, input.ID, "team:read", "team:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		roles, err := store.ListTeamRoles(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out, err := rolesToRecords(ctx, store, roles)
		return out, mapDomainErr(err)
	})

	huma.Register(api, huma.Operation{
		OperationID: "grant-team-role",
		Method:      http.MethodPut,
		Path:        "/v1/teams/{id}/roles/{role_id}",
		Summary:     "Grant a role to the people of a team",
		Description: "Every user member of the team holds the role while they are in it, so anyone who can add members to the team (team:manage) can hand out the role. " +
			teamRights + people + "Granting it again changes nothing.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *TeamRoleInput) (*struct{}, error) {
		role, err := authorizeTeamRoleGrant(ctx, store, authz, input.ID, input.RoleID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.GrantTeamRole(ctx, input.ID, role.ID, callerActor(ctx)); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "role.team.grant", input.ID, "", "role_id", role.ID, "role", role.Name, "owner_team_id", role.OwnerTeamID)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "revoke-team-role",
		Method:        http.MethodDelete,
		Path:          "/v1/teams/{id}/roles/{role_id}",
		Summary:       "Revoke a role from the people of a team",
		Description:   teamRights + "People with a direct grant, or in another team that has the role, still hold it.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *TeamRoleInput) (*struct{}, error) {
		role, err := authorizeTeamRoleGrant(ctx, store, authz, input.ID, input.RoleID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.RevokeTeamRole(ctx, input.ID, role.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "role.team.revoke", input.ID, "", "role_id", role.ID, "role", role.Name, "owner_team_id", role.OwnerTeamID)
		return nil, nil
	})
}
