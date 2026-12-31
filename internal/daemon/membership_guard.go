// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// Joining a team or a role gives everything that central bundle assignments
// give to it, and leaving it takes that away. So without policy:admin nobody
// may join, leave or delete one that carries a protected capability, and
// nobody may change the teams, roles or assignment names of a super-admin, or
// delete a super-admin's agent record. The checks run in the transaction of
// the write (see delegatedWrite), so nobody can make a team, role or principal
// privileged in between.

// guardCheck refuses a write by returning an error. It must read only from r.
type guardCheck func(r domain.GuardReader, guard *policy.Guard) error

// isDelegated reports whether the guard limits the caller: a policy is active
// and they don't hold policy:admin. It may read the store, so call it before
// a guarded write, not in one.
func (a *AuthzService) isDelegated(ctx context.Context) bool {
	return a.PolicyActive() && !a.HasCapability(ctx, "policy:admin")
}

// guardedWrite runs fn in a transaction, with the guard over the state that
// nobody else can change until it ends. fn must use only tx.
func (a *AuthzService) guardedWrite(ctx context.Context, fn func(tx domain.GuardedTx, guard *policy.Guard) error) error {
	return a.store.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		guard, err := a.currentGuardFrom(ctx, tx)
		if err != nil {
			return mapDomainErr(err)
		}
		return fn(tx, guard)
	})
}

// delegatedWrite runs write. For a delegated caller it runs in a guarded write
// and only when check accepts it. write must use only w.
func (a *AuthzService) delegatedWrite(ctx context.Context, check guardCheck, write func(w domain.GuardedWriter) error) error {
	if !a.isDelegated(ctx) {
		return write(a.store)
	}
	return a.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
		if err := check(tx, guard); err != nil {
			return err
		}
		return write(tx)
	})
}

// refusePrivilegedTarget refuses gaining or losing what target ("team:<slug>",
// "role:<name>" or an agent name) carries.
func refusePrivilegedTarget(guard *policy.Guard, target string) error {
	if guard.TargetIsPrivileged(target) {
		return forbiddenAdmin(fmt.Sprintf("%q carries a privileged permission", target))
	}
	return nil
}

// refusePrivilegedTeam is refusePrivilegedTarget for the team with ID teamID.
func refusePrivilegedTeam(ctx context.Context, r domain.GuardReader, guard *policy.Guard, teamID string) error {
	team, err := r.GetTeam(ctx, teamID)
	if err != nil {
		return mapDomainErr(err)
	}
	return refusePrivilegedTarget(guard, "team:"+team.Slug)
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
		return forbiddenAdmin(fmt.Sprintf("%s %q is a super-admin", kind, principal))
	}
	return nil
}

// checkNewAgent guards a new agent: its ID and, for delegated callers, its
// name, its primary team and its roles.
func checkNewAgent(ctx context.Context, r domain.GuardReader, guard *policy.Guard, caller newAgentCaller, agent *domain.Agent, roles []domain.AgentRole) error {
	if err := checkNewAgentID(guard, caller, agent.ID); err != nil || !caller.delegated {
		return err
	}
	if err := refusePrivilegedTarget(guard, agent.Name); err != nil {
		return err
	}
	if err := refusePrivilegedTeam(ctx, r, guard, agent.TeamID); err != nil {
		return err
	}
	return checkAgentRoles(ctx, agent.ID, roles)(r, guard)
}

// checkAgentChange guards a new name or primary team of an agent.
func checkAgentChange(ctx context.Context, changed *domain.Agent) guardCheck {
	return func(r domain.GuardReader, guard *policy.Guard) error {
		cur, err := r.GetAgent(ctx, changed.ID)
		if err != nil {
			return mapDomainErr(err)
		}
		if changed.Name != cur.Name {
			for _, n := range []string{cur.Name, changed.Name} {
				if err := refusePrivilegedTarget(guard, n); err != nil {
					return err
				}
			}
		}
		if changed.TeamID == cur.TeamID {
			return nil
		}
		if err := refuseAdminMember(guard, domain.MemberKindAgent, cur.ID); err != nil {
			return err
		}
		if guard.HasPrivilegedSelfScope(cur.ID) {
			return forbiddenAdmin(fmt.Sprintf("agent %q has a privileged permission on its own team", cur.ID))
		}
		for _, id := range []string{cur.TeamID, changed.TeamID} {
			if err := refusePrivilegedTeam(ctx, r, guard, id); err != nil {
				return err
			}
		}
		return nil
	}
}

// checkAgentDelete guards deleting an agent.
func checkAgentDelete(agentID string) guardCheck {
	return func(_ domain.GuardReader, guard *policy.Guard) error {
		return refuseAdminMember(guard, domain.MemberKindAgent, agentID)
	}
}

// checkAgentRoles guards replacing the roles of an agent.
func checkAgentRoles(ctx context.Context, agentID string, roles []domain.AgentRole) guardCheck {
	return func(r domain.GuardReader, guard *policy.Guard) error {
		current, err := r.GetAgentRoles(ctx, agentID)
		if err != nil {
			return mapDomainErr(err)
		}
		had, keeps := map[string]bool{}, map[string]bool{}
		for _, ar := range current {
			had[ar.RoleID] = true
		}
		changed := []string{} // roles added or removed
		for _, ar := range roles {
			keeps[ar.RoleID] = true
			if !had[ar.RoleID] {
				changed = append(changed, ar.RoleID)
			}
		}
		for _, ar := range current {
			if !keeps[ar.RoleID] {
				changed = append(changed, ar.RoleID)
			}
		}
		if len(changed) == 0 {
			return nil
		}
		if err := refuseAdminMember(guard, domain.MemberKindAgent, agentID); err != nil {
			return err
		}
		for _, id := range changed {
			role, err := r.GetRole(ctx, id)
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
}

// checkRoleRename guards a new name of a role: assignments target role names,
// so its holders would change what they get.
func checkRoleRename(ctx context.Context, roleID, name string) guardCheck {
	return func(r domain.GuardReader, guard *policy.Guard) error {
		role, err := r.GetRole(ctx, roleID)
		if err != nil {
			return mapDomainErr(err)
		}
		if name == role.Name {
			return nil
		}
		for _, n := range []string{role.Name, name} {
			if err := refusePrivilegedTarget(guard, "role:"+n); err != nil {
				return err
			}
		}
		return nil
	}
}

// checkRoleDelete guards deleting a role, which takes it from its holders.
func checkRoleDelete(ctx context.Context, roleID string) guardCheck {
	return func(r domain.GuardReader, guard *policy.Guard) error {
		role, err := r.GetRole(ctx, roleID)
		if err != nil {
			return mapDomainErr(err)
		}
		return refusePrivilegedTarget(guard, "role:"+role.Name)
	}
}

// checkMemberUpsert guards adding or replacing the explicit member m. A change
// that leaves an explicit member's username alone changes no rights.
func checkMemberUpsert(ctx context.Context, m *domain.TeamMember) guardCheck {
	return func(r domain.GuardReader, guard *policy.Guard) error {
		members, err := r.ListTeamMembers(ctx, m.TeamID)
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
		return refusePrivilegedTeam(ctx, r, guard, m.TeamID)
	}
}

// checkMemberRemove guards removing an explicit member.
func checkMemberRemove(ctx context.Context, teamID string, kind domain.MemberKind, principal string) guardCheck {
	return func(r domain.GuardReader, guard *policy.Guard) error {
		if err := refuseAdminMember(guard, kind, principal); err != nil {
			return err
		}
		return refusePrivilegedTeam(ctx, r, guard, teamID)
	}
}

// checkTeamDelete guards deleting a team, which removes its members.
func checkTeamDelete(ctx context.Context, teamID string) guardCheck {
	return func(r domain.GuardReader, guard *policy.Guard) error {
		if err := refusePrivilegedTeam(ctx, r, guard, teamID); err != nil {
			return err
		}
		members, err := r.ListTeamMembers(ctx, teamID)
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
}

// currentPolicy is a policy.Provider of one policy.
type currentPolicy struct{ pol *policy.Policy }

func (p currentPolicy) Current() *policy.Policy { return p.pol }

// within returns the service with every check reading from tx. Nothing is
// cached. It refuses a caller whose agent lost its access meanwhile.
func (a *AuthzService) within(ctx context.Context, tx domain.GuardedTx) (*AuthzService, error) {
	now := *a
	now.reads, now.bundles = tx, newBundleCache(tx)
	if a.PolicyActive() {
		snap, err := a.currentPolicySnapshot(ctx, tx)
		if err != nil {
			return nil, err
		}
		now.policy = currentPolicy{policy.FromSnapshot(snap)}
	}
	if id, ok := hiveauth.IdentityFromContext(ctx); ok && id.AgentID() != "" {
		caller, err := tx.GetAgent(ctx, id.AgentID())
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		if err == nil && !caller.Access.Allowed() {
			return nil, fmt.Errorf("%w: agent access is disabled", domain.ErrPermissionDenied)
		}
	}
	return &now, nil
}

// authorizedWrite runs write in a guarded write, only if the REST caller holds
// all capabilities on the team of the agent there. Nothing is cached, so a
// caller who lost one before the write is refused.
func (a *AuthzService) authorizedWrite(ctx context.Context, agentID string, write func(w domain.GuardedWriter) error, capabilities ...string) error {
	return a.store.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		now, err := a.within(ctx, tx)
		if err != nil {
			return err
		}
		agent, err := tx.GetAgent(ctx, agentID)
		if err != nil {
			return err
		}
		for _, c := range capabilities {
			if err := now.AuthorizeREST(ctx, c, agent.TeamID); err != nil {
				return err
			}
		}
		return write(tx)
	})
}
