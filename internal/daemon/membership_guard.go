// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// Joining a team or a role gives everything that central bundle assignments
// give to it, so without policy:admin nobody may join one that carries a
// protected capability, and nobody may change the teams, roles or assignment
// names of an admin of either tier. Like the other guard checks, these are not
// in one transaction with the write (see policyAPI.guard).

// delegatedGuard returns the guard that a membership change must pass, or nil
// when the caller holds policy:admin or no policy is active.
func (a *AuthzService) delegatedGuard(ctx context.Context) (*policy.Guard, error) {
	if !a.PolicyActive() || a.HasCapability(ctx, "policy:admin") {
		return nil, nil
	}
	guard, err := a.CurrentGuard(ctx)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	return guard, nil
}

// refusePrivilegedTarget refuses gaining or losing what target ("team:<slug>",
// "role:<name>" or an agent name) carries.
func refusePrivilegedTarget(guard *policy.Guard, target string) error {
	if guard.TargetIsPrivileged(target) {
		return forbiddenAdmin(fmt.Sprintf("%q carries a privileged permission", target))
	}
	return nil
}

// memberPrincipal is the typed policy principal of a team member.
func memberPrincipal(kind domain.MemberKind, principal string) string {
	if kind == domain.MemberKindUser {
		return policy.UserPrincipalPrefix + principal
	}
	return policy.AgentPrincipalPrefix + principal
}

func refuseAdminMember(guard *policy.Guard, kind domain.MemberKind, principal string) error {
	if guard.IsPrivilegedPrincipal(memberPrincipal(kind, principal)) {
		return forbiddenAdmin(fmt.Sprintf("%s %q is an admin", kind, principal))
	}
	return nil
}

// authorizeAgentPlacement guards a new agent: its name and its primary team.
func authorizeAgentPlacement(ctx context.Context, authz *AuthzService, name string, team *domain.Team) error {
	guard, err := authz.delegatedGuard(ctx)
	if guard == nil || err != nil {
		return err
	}
	if err := refusePrivilegedTarget(guard, name); err != nil {
		return err
	}
	return refusePrivilegedTarget(guard, "team:"+team.Slug)
}

// authorizeAgentChange guards a new name or primary team of an agent.
func authorizeAgentChange(ctx context.Context, store domain.Store, authz *AuthzService, agent *domain.Agent, name, teamID string) error {
	if name == agent.Name && teamID == agent.TeamID {
		return nil
	}
	guard, err := authz.delegatedGuard(ctx)
	if guard == nil || err != nil {
		return err
	}
	if name != agent.Name {
		for _, n := range []string{agent.Name, name} {
			if err := refusePrivilegedTarget(guard, n); err != nil {
				return err
			}
		}
	}
	if teamID == agent.TeamID {
		return nil
	}
	if err := refuseAdminMember(guard, domain.MemberKindAgent, agent.ID); err != nil {
		return err
	}
	if guard.HasPrivilegedSelfScope(agent.ID) {
		return forbiddenAdmin(fmt.Sprintf("agent %q has a privileged permission on its own team", agent.ID))
	}
	team, err := store.GetTeam(ctx, teamID)
	if err != nil {
		return mapDomainErr(err)
	}
	return refusePrivilegedTarget(guard, "team:"+team.Slug)
}

// authorizeAgentRoles guards replacing the roles of an agent.
func authorizeAgentRoles(ctx context.Context, store domain.Store, authz *AuthzService, agent *domain.Agent, roles []domain.AgentRole) error {
	guard, err := authz.delegatedGuard(ctx)
	if guard == nil || err != nil {
		return err
	}
	current, err := store.GetAgentRoles(ctx, agent.ID)
	if err != nil {
		return mapDomainErr(err)
	}
	had := map[string]bool{}
	for _, r := range current {
		had[r.RoleID] = true
	}
	keeps, added := map[string]bool{}, []string{}
	for _, r := range roles {
		if had[r.RoleID] {
			keeps[r.RoleID] = true
		} else {
			added = append(added, r.RoleID)
		}
	}
	if len(added) > 0 || len(keeps) < len(had) {
		if err := refuseAdminMember(guard, domain.MemberKindAgent, agent.ID); err != nil {
			return err
		}
	}
	for _, id := range added {
		role, err := store.GetRole(ctx, id)
		if errors.Is(err, domain.ErrNotFound) {
			continue // the store reports it
		}
		if err != nil {
			return mapDomainErr(err)
		}
		if err := refusePrivilegedTarget(guard, "role:"+role.Name); err != nil {
			return err
		}
	}
	return nil
}

// authorizeRoleRename guards a new name of a role: assignments target role
// names, so its holders would change what they get.
func authorizeRoleRename(ctx context.Context, authz *AuthzService, role *domain.Role, name string) error {
	if name == role.Name {
		return nil
	}
	guard, err := authz.delegatedGuard(ctx)
	if guard == nil || err != nil {
		return err
	}
	for _, n := range []string{role.Name, name} {
		if err := refusePrivilegedTarget(guard, "role:"+n); err != nil {
			return err
		}
	}
	return nil
}

// authorizeMemberUpsert guards adding or replacing the explicit member m. A
// change that leaves an explicit member's username alone changes no rights.
func authorizeMemberUpsert(ctx context.Context, store domain.Store, authz *AuthzService, m *domain.TeamMember) error {
	guard, err := authz.delegatedGuard(ctx)
	if guard == nil || err != nil {
		return err
	}
	team, err := store.GetTeam(ctx, m.TeamID)
	if err != nil {
		return mapDomainErr(err)
	}
	members, err := store.ListTeamMembers(ctx, m.TeamID)
	if err != nil {
		return mapDomainErr(err)
	}
	for _, cur := range members {
		if cur.Explicit && cur.Kind == m.Kind && cur.Principal == m.Principal &&
			(m.Kind == domain.MemberKindAgent || cur.Username == m.Username) {
			return nil
		}
	}
	if err := refuseAdminMember(guard, m.Kind, m.Principal); err != nil {
		return err
	}
	return refusePrivilegedTarget(guard, "team:"+team.Slug)
}

// authorizeMemberRemove guards removing an explicit member.
func authorizeMemberRemove(ctx context.Context, authz *AuthzService, kind domain.MemberKind, principal string) error {
	guard, err := authz.delegatedGuard(ctx)
	if guard == nil || err != nil {
		return err
	}
	return refuseAdminMember(guard, kind, principal)
}

// authorizeTeamDelete guards deleting a team, which removes its members.
func authorizeTeamDelete(ctx context.Context, store domain.Store, authz *AuthzService, teamID string) error {
	guard, err := authz.delegatedGuard(ctx)
	if guard == nil || err != nil {
		return err
	}
	members, err := store.ListTeamMembers(ctx, teamID)
	if err != nil {
		return mapDomainErr(err)
	}
	for _, m := range members {
		if err := refuseAdminMember(guard, m.Kind, m.Principal); err != nil {
			return err
		}
	}
	return nil
}
