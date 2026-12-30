// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/charmbracelet/log"
	"google.golang.org/protobuf/encoding/protojson"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// Organization memory and teams without it (workfort.hive.v1 team_api.proto,
// "Organization memory"). An agent is restricted unless its primary team is
// known to have domain.OrgMemoryFull. A restricted agent reads organization
// memory only with an explicit grant for all teams, never gets it in
// provisioning, and only Fort-wide team:manage can lift the restriction.

// teamReader reads teams: the store, or the transaction of a guarded write.
type teamReader interface {
	GetTeam(ctx context.Context, id string) (*domain.Team, error)
}

// hasOrgMemoryMode reports whether the team is known to have mode. A missing
// team, one that can't be read and an unknown mode are never known.
func hasOrgMemoryMode(ctx context.Context, r teamReader, teamID string, mode domain.OrgMemoryMode) bool {
	if teamID == "" {
		return false
	}
	team, err := r.GetTeam(ctx, teamID)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			log.Warn("organization memory: could not read the team", "team_id", teamID, "error", err)
		}
		return false
	}
	return team.OrgMemory == mode
}

// restrictedFromOrgMemory reports whether an agent with this primary team is
// restricted.
func restrictedFromOrgMemory(ctx context.Context, r teamReader, teamID string) bool {
	return !hasOrgMemoryMode(ctx, r, teamID, domain.OrgMemoryFull)
}

var errOrgMemoryRestricted = fmt.Errorf("%w: the agent's team has no organization memory", domain.ErrPermissionDenied)

// AuthorizeOrgMemoryRead allows holders of memory:read, agent:read or
// agent:manage across all teams, and every registered agent that isn't
// restricted (a scoped API key needs memory:read). Without a policy, which
// lets callers through, there are no grants: a restricted agent is refused.
func (a *AuthzService) AuthorizeOrgMemoryRead(ctx context.Context) error {
	agent, err := a.callerAgent(ctx)
	if err != nil {
		return err
	}
	if agent != nil && !agent.Access.Allowed() {
		return errOrgMemoryRestricted
	}
	granted := a.AuthorizeRESTAny(ctx, "", "memory:read", "agent:read", "agent:manage")
	switch {
	case granted == nil && a.PolicyActive():
		return nil
	case agent == nil:
		if granted == nil {
			return a.refuseRestrictedCredential(ctx)
		}
		return granted
	case restrictedFromOrgMemory(ctx, a.store, agent.TeamID):
		return errOrgMemoryRestricted
	case errors.Is(granted, domain.ErrPermissionDenied) && hasScopeOrUnscoped(callerScopes(ctx), "memory:read"):
		return nil
	}
	return granted
}

// refuseRestrictedCredential refuses, without a policy, a caller whose
// credential names no agent by ID but still belongs to a restricted one: a
// deleted agent, or an agent by its name.
func (a *AuthzService) refuseRestrictedCredential(ctx context.Context) error {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || id.AuthMethod == "oidc" || id.CanonicalName() == "" {
		return nil
	}
	restricted, err := a.store.IsRestrictedAgentID(ctx, id.CanonicalName())
	if err != nil {
		return err
	}
	if !restricted {
		agent, err := a.store.LookupAgentByName(ctx, id.CanonicalName())
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("resolve caller agent: %w", err)
		}
		restricted = restrictedFromOrgMemory(ctx, a.store, agent.TeamID)
	}
	if restricted {
		return errOrgMemoryRestricted
	}
	return nil
}

// AuthorizeOrgMemoryWrite requires agent:manage across all teams, which
// includes reading. Without a policy a restricted agent can't write either.
func (a *AuthzService) AuthorizeOrgMemoryWrite(ctx context.Context) error {
	if err := a.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
		return err
	}
	return a.AuthorizeOrgMemoryRead(ctx)
}

// orgMemoryHidden reports whether the caller is a restricted agent that may
// not read organization memory. For it, a document of organization memory
// doesn't exist.
func (a *AuthzService) orgMemoryHidden(ctx context.Context) (bool, error) {
	err := a.AuthorizeOrgMemoryRead(ctx)
	if errors.Is(err, errOrgMemoryRestricted) {
		return true, nil
	}
	if errors.Is(err, domain.ErrPermissionDenied) {
		return false, nil
	}
	return false, err
}

// authorizeOrgMemoryWidening requires Fort-wide team:manage, which it takes to
// give organization memory to agents that don't get it. Letting callers through
// without a policy is no such authority. Call it on the service of within.
func (a *AuthzService) authorizeOrgMemoryWidening(ctx context.Context, what string) error {
	refused := fmt.Errorf("%w: %s would give organization memory to a restricted agent; that needs team:manage for all teams", domain.ErrPermissionDenied, what)
	if !a.PolicyActive() {
		return refused
	}
	err := a.AuthorizeREST(ctx, "team:manage", "")
	if errors.Is(err, domain.ErrPermissionDenied) {
		return refused
	}
	return err
}

// updateTeamOrgMemory applies u, which sets OrgMemory, and returns the mode
// that the team had. The caller's rights and that mode are read in the
// transaction of the write.
func (a *AuthzService) updateTeamOrgMemory(ctx context.Context, teamID string, u domain.TeamUpdate) (old domain.OrgMemoryMode, err error) {
	// Before the rights, as an invalid mode is neither wider nor narrower.
	if err := u.Validate(); err != nil {
		return "", err
	}
	err = a.store.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		now, err := a.within(ctx, tx)
		if err != nil {
			return err
		}
		if err := now.AuthorizeREST(ctx, "team:manage", teamID); err != nil {
			return err
		}
		team, err := tx.GetTeam(ctx, teamID)
		if err != nil {
			return err
		}
		old = team.OrgMemory
		if *u.OrgMemory == domain.OrgMemoryFull && old != domain.OrgMemoryFull {
			if err := now.authorizeOrgMemoryWidening(ctx, "this change"); err != nil {
				return err
			}
		}
		return tx.UpdateTeam(ctx, teamID, u)
	})
	return old, err
}

// checkAgentMove guards writing teamID as the primary team of an agent that
// the caller read with the primary team readTeamID. It decides with what the
// transaction of the write reads.
func (a *AuthzService) checkAgentMove(ctx context.Context, tx domain.GuardedTx, agentID, readTeamID, teamID string) error {
	cur, err := tx.GetAgent(ctx, agentID)
	if err != nil {
		return err
	}
	if cur.TeamID == teamID && cur.TeamID == readTeamID {
		return nil
	}
	now, err := a.within(ctx, tx)
	if err != nil {
		return err
	}
	if cur.TeamID != readTeamID {
		// The agent was moved meanwhile: the rights were checked for another team.
		for _, team := range []string{cur.TeamID, teamID} {
			for _, c := range []string{"agent:manage", "team:manage"} {
				if err := now.AuthorizeREST(ctx, c, team); err != nil {
					return err
				}
			}
		}
	}
	if cur.TeamID == teamID || !restrictedFromOrgMemory(ctx, tx, cur.TeamID) || hasOrgMemoryMode(ctx, tx, teamID, domain.OrgMemoryNone) {
		return nil
	}
	return now.authorizeOrgMemoryWidening(ctx, "moving the agent")
}

// checkRestrictedAgentID guards creating an agent with the ID of a deleted
// one that was restricted, as credentials of that one may still work.
func (a *AuthzService) checkRestrictedAgentID(ctx context.Context, tx domain.GuardedTx, agentID, teamID string) error {
	restricted, err := tx.IsRestrictedAgentID(ctx, agentID)
	if err != nil || !restricted || hasOrgMemoryMode(ctx, tx, teamID, domain.OrgMemoryNone) {
		return err
	}
	now, err := a.within(ctx, tx)
	if err != nil {
		return err
	}
	return now.authorizeOrgMemoryWidening(ctx, "creating this agent ID again")
}

// checkTeamFields refuses, with 422 like POST /v1/teams, an org_memory of a
// new team that isn't a mode, and fields that Hive doesn't know: the wire
// helpers ignore them, so a misspelled org_memory would give a team with full
// organization memory.
func checkTeamFields(raw []byte) error {
	var body struct {
		Team json.RawMessage `json:"team"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Team) == 0 {
		return nil // reported by the ordinary checks
	}
	var team hivev1.CreateTeamRequest
	refused := refuse(codeInvalid, "team has a field that Hive doesn't know or can't read.")
	refused.status = http.StatusUnprocessableEntity
	if err := (protojson.UnmarshalOptions{}).Unmarshal(body.Team, &team); err != nil {
		return refused
	}
	if team.OrgMemory != nil {
		if _, err := domain.ParseOrgMemoryMode(team.GetOrgMemory()); err != nil {
			refused.msg.Message = err.Error()
			return refused
		}
	}
	return nil
}
