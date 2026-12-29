// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
)

// maxAccessReason bounds the reason of an access change, in characters.
const maxAccessReason = 1024

// accessStates are the only states that a caller may set.
var accessStates = map[hivev1.AgentAccessState]domain.AgentAccessState{
	hivev1.AgentAccessState_AGENT_ACCESS_STATE_ACTIVE:   domain.AgentAccessActive,
	hivev1.AgentAccessState_AGENT_ACCESS_STATE_DISABLED: domain.AgentAccessDisabled,
}

// accessStateProto maps anything unknown to UNSPECIFIED, which denies.
func accessStateProto(s domain.AgentAccessState) hivev1.AgentAccessState {
	for p, d := range accessStates {
		if d == s {
			return p
		}
	}
	return hivev1.AgentAccessState_AGENT_ACCESS_STATE_UNSPECIFIED
}

// accessStateName is the ProtoJSON name of the state, "" (left out) for an
// unknown one.
func accessStateName(s domain.AgentAccessState) string {
	if p := accessStateProto(s); p != hivev1.AgentAccessState_AGENT_ACCESS_STATE_UNSPECIFIED {
		return p.String()
	}
	return ""
}

// agentAccessBody reads a workfort.hive.v1 SetAgentAccessRequest. The state may
// also be given by its short name, "active" or "disabled".
type agentAccessBody struct {
	protoBody[hivev1.SetAgentAccessRequest, *hivev1.SetAgentAccessRequest]
}

func (b *agentAccessBody) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for _, key := range []string{"access_state", "accessState"} {
		var short string
		if json.Unmarshal(fields[key], &short) != nil {
			continue
		}
		if name := accessStateName(domain.AgentAccessState(short)); name != "" {
			fields[key] = json.RawMessage(`"` + name + `"`)
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return b.protoBody.UnmarshalJSON(data)
}

func (agentAccessBody) Schema(huma.Registry) *huma.Schema {
	s := maxLengths(protoSchema(&hivev1.SetAgentAccessRequest{}), map[string]int{"reason": maxAccessReason})
	// Not marked required: the handler refuses a missing state with 400.
	s.Properties["access_state"].Description = `Required. AGENT_ACCESS_STATE_ACTIVE or AGENT_ACCESS_STATE_DISABLED, or short "active" or "disabled"`
	s.Properties["reason"].Description = "Why; kept with the state and in the audit log"
	return s
}

// SetAgentAccessInput is the input of PUT /v1/agents/{id}/access.
type SetAgentAccessInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body agentAccessBody
}

type agentAccessOutput = provisioningOutput[hivev1.SetAgentAccessResponse, *hivev1.SetAgentAccessResponse]

func registerAgentAccessRoute(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "set-agent-access",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/access",
		Summary:     "Disable or enable an agent's access",
		Description: "Disabled quarantines the agent: Hive refuses its requests by every authentication method (403) and removes its handoff, which enabling doesn't restore. " +
			"Access is independent of the switch: switching an agent off leaves its access active, and switching it on never ends a quarantine. " +
			"Needs agent:manage on the agent's team, and policy:admin for an agent that is an admin. An agent can't change its own access.",
		Tags: []string{"Agents"},
	}, func(ctx context.Context, input *SetAgentAccessInput) (*agentAccessOutput, error) {
		state, ok := accessStates[input.Body.Message().GetAccessState()]
		if !ok {
			return nil, huma.Error400BadRequest("access_state must be AGENT_ACCESS_STATE_ACTIVE or AGENT_ACCESS_STATE_DISABLED")
		}
		if strings.ContainsRune(input.Body.Message().GetReason(), 0) {
			return nil, huma.Error400BadRequest("reason must not contain NUL characters")
		}
		target, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := refuseSelf(ctx, store, target, "change the access of"); err != nil {
			return nil, mapDomainErr(err)
		}
		access := domain.AgentAccess{
			State: state, Reason: strings.TrimSpace(input.Body.Message().GetReason()),
			ChangedBy: callerName(ctx), ChangedAt: time.Now().UTC(),
		}
		// Everything is decided in the transaction of the change: the caller's
		// rights, the agent's team and whether the agent is an admin.
		var before *domain.Agent
		err = store.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
			now, err := authz.within(ctx, tx)
			if err != nil {
				return err
			}
			if before, err = tx.GetAgent(ctx, input.ID); err != nil {
				return err
			}
			if err := now.AuthorizeREST(ctx, "agent:manage", before.TeamID); err != nil {
				return err
			}
			if now.isDelegated(ctx) {
				guard, err := authz.currentGuardFrom(ctx, tx)
				if err != nil {
					return err
				}
				if err := refuseAdminMember(guard, domain.MemberKindAgent, before.ID); err != nil {
					return err
				}
			}
			return tx.SetAgentAccess(ctx, before.ID, access)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "agent.access", before.TeamID, before.ID, "agent_id", before.ID,
			"access_state", string(access.State), "from_access_state", string(before.Access.State), "reason", access.Reason)

		out := &agentAccessOutput{}
		if out.Body.raw, err = wire.Marshal(&hivev1.SetAgentAccessResponse{
			AgentId: before.ID, AccessState: accessStateProto(access.State), Reason: access.Reason,
			ChangedBy: access.ChangedBy, ChangedAt: timestamppb.New(access.ChangedAt),
		}); err != nil {
			return nil, mapDomainErr(err)
		}
		return out, nil
	})
}
