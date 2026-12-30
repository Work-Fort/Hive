// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
	"github.com/Work-Fort/Hive/internal/replace"
)

// AgentEnrollments retires the credentials of agents (workfort.hive.v1
// agent_enrollment.proto).
type AgentEnrollments interface {
	// RevokeForCleanup stops renewal and revokes the certificates of an agent
	// that operationID has fenced. It is called again until it returns true:
	// the revocation is confirmed.
	RevokeForCleanup(ctx context.Context, agentID, operationID string) (confirmed bool, err error)
}

// provisioner serves the /v1/provisioning routes.
type provisioner struct {
	delegator
	replacements *replace.Service
	images       *replace.RuntimeImageCatalog
	profiles     *ProfileService
	drives       func(nodeURL string) (NexusDrives, error)
	limits       ProvisioningLimits
	enrollments  AgentEnrollments
	enrollment   *EnrollmentService
	local        bool
}

type provisioningInput[M any, PM interface {
	*M
	proto.Message
}] struct {
	Body provisioningBody[M, PM]
}

type provisioningIDInput[M any, PM interface {
	*M
	proto.Message
}] struct {
	ID   string `path:"id" doc:"Agent or project ID; the same as in the body"`
	Body provisioningBody[M, PM]
}

type provisioningOutput[M any, PM interface {
	*M
	proto.Message
}] struct {
	Body provisioningAnswer[M, PM]
}

func answer[M any, PM interface {
	*M
	proto.Message
}](raw []byte, err error) (*provisioningOutput[M, PM], error) {
	if err != nil {
		return nil, provisioningErr(err)
	}
	return &provisioningOutput[M, PM]{Body: provisioningAnswer[M, PM]{raw: raw}}, nil
}

// asRecord fills m from the JSON of Hive's own response type v.
func asRecord[M proto.Message](v any, m M) (M, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return m, err
	}
	return m, wire.Unmarshal(b, m)
}

func registerProjectProvisioningRoutes(api huma.API, cfg ServerConfig, authz *AuthzService) {
	images := cfg.RuntimeImages
	if images == nil {
		images = replace.NewRuntimeImageCatalog(cfg.Store)
	}
	p := &provisioner{
		delegator:    delegator{store: cfg.Store, authz: authz, issuer: cfg.OIDCIssuer},
		replacements: cfg.Replacements, images: images, profiles: NewProfileService(cfg.Store),
		drives: cfg.Drives, limits: cfg.ProvisioningLimits.withDefaults(), enrollments: cfg.Enrollments, enrollment: cfg.Enrollment, local: cfg.LocalWorkers != nil,
	}
	const refusals = " Refused calls answer a workfort.common.v1.ProvisioningError."
	const delegated = " For a service that acts for a person: the caller needs provisioning:delegate for the team from a policy rule that names it, or a setup grant for this operation and team (/v1/policy/setup-grants), and the person's own rights decide." + refusals
	op := func(id, path, summary, description string, status int) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: http.MethodPost, Path: "/v1/provisioning/" + path, Summary: summary, Description: description,
			DefaultStatus: status, Tags: []string{"Provisioning"}, SkipValidateBody: true,
		}
	}

	huma.Register(api, op("provision-team", "teams", "Create a team with the caller as its first member",
		"Only for a person who is signed in directly and holds team:manage for all teams."+refusals, http.StatusCreated),
		func(ctx context.Context, in *provisioningInput[hivev1.ProvisionTeamRequest, *hivev1.ProvisionTeamRequest]) (*provisioningOutput[hivev1.ProvisionTeamResponse, *hivev1.ProvisionTeamResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if err := checkTeamFields(in.Body.raw); err != nil {
				return nil, err
			}
			return answer[hivev1.ProvisionTeamResponse](p.team(ctx, req))
		})
	huma.Register(api, op("preview-provisioning", "preview", "Preview a project with its agents",
		"Changes nothing."+delegated, http.StatusOK),
		func(ctx context.Context, in *provisioningInput[hivev1.PreviewProjectProvisioningRequest, *hivev1.PreviewProjectProvisioningRequest]) (*provisioningOutput[hivev1.PreviewProjectProvisioningResponse, *hivev1.PreviewProjectProvisioningResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			return answer[hivev1.PreviewProjectProvisioningResponse](p.preview(ctx, req, in.Body.raw))
		})
	huma.Register(api, op("provision-project", "projects", "Create a project of a provisioning run", "Idempotent."+delegated, http.StatusCreated),
		func(ctx context.Context, in *provisioningInput[hivev1.ProvisionProjectRequest, *hivev1.ProvisionProjectRequest]) (*provisioningOutput[hivev1.ProvisionProjectResponse, *hivev1.ProvisionProjectResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			return answer[hivev1.ProvisionProjectResponse](p.project(ctx, req))
		})
	huma.Register(api, op("provision-role", "roles", "Create a role of a provisioning run", "Idempotent."+delegated, http.StatusCreated),
		func(ctx context.Context, in *provisioningInput[hivev1.ProvisionRoleRequest, *hivev1.ProvisionRoleRequest]) (*provisioningOutput[hivev1.ProvisionRoleResponse, *hivev1.ProvisionRoleResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			return answer[hivev1.ProvisionRoleResponse](p.role(ctx, req))
		})
	huma.Register(api, op("provision-agent", "agents", "Create a sleeping agent of a provisioning run", "Idempotent."+delegated, http.StatusCreated),
		func(ctx context.Context, in *provisioningInput[hivev1.ProvisionAgentRequest, *hivev1.ProvisionAgentRequest]) (*provisioningOutput[hivev1.ProvisionAgentResponse, *hivev1.ProvisionAgentResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			return answer[hivev1.ProvisionAgentResponse](p.agent(ctx, req))
		})
	huma.Register(api, op("provision-agent-runtime", "agents/{id}/runtime", "Create an agent's drives and wake spec",
		"Idempotent; the agent stays asleep. When Nexus's answer is lost the call answers OUTCOME_UNKNOWN: repeat it with the same key."+delegated, http.StatusCreated),
		func(ctx context.Context, in *provisioningIDInput[hivev1.ProvisionAgentRuntimeRequest, *hivev1.ProvisionAgentRuntimeRequest]) (*provisioningOutput[hivev1.ProvisionAgentRuntimeResponse, *hivev1.ProvisionAgentRuntimeResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetAgentId() != in.ID {
				return nil, refuse(codeInvalid, "agent_id must be the agent of the path.")
			}
			return answer[hivev1.ProvisionAgentRuntimeResponse](p.runtime(ctx, req))
		})
	huma.Register(api, op("cleanup-provisioned-agent", "agents/{id}/conditional-delete", "Remove an agent that was never used or changed",
		"Fences the agent first, then removes its drives and the agent. State RUNNING: repeat the call with the same key."+delegated, http.StatusOK),
		func(ctx context.Context, in *provisioningIDInput[hivev1.ConditionalDeleteAgentRequest, *hivev1.ConditionalDeleteAgentRequest]) (*provisioningOutput[hivev1.ConditionalDeleteAgentResponse, *hivev1.ConditionalDeleteAgentResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetAgentId() != in.ID {
				return nil, refuse(codeInvalid, "agent_id must be the agent of the path.")
			}
			return answer[hivev1.ConditionalDeleteAgentResponse](p.cleanupAgent(ctx, req))
		})
	huma.Register(api, op("cleanup-provisioned-project", "projects/{id}/conditional-delete", "Remove a project that was never used or changed",
		"Hive can't see references to the project in other services; the caller must."+delegated, http.StatusOK),
		func(ctx context.Context, in *provisioningIDInput[hivev1.ConditionalDeleteProjectRequest, *hivev1.ConditionalDeleteProjectRequest]) (*provisioningOutput[hivev1.ConditionalDeleteProjectResponse, *hivev1.ConditionalDeleteProjectResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetProjectId() != in.ID {
				return nil, refuse(codeInvalid, "project_id must be the project of the path.")
			}
			return answer[hivev1.ConditionalDeleteProjectResponse](p.cleanupProject(ctx, req))
		})
	registerEnrollmentRoutes(api, p)
	registerWorkerEnrollmentRoutes(api, p)
}

func (p *provisioner) team(ctx context.Context, req *hivev1.ProvisionTeamRequest) ([]byte, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || !id.IsHuman() || id.Subject == "" {
		return nil, denied()
	}
	if err := p.authz.AuthorizeREST(ctx, "team:manage", ""); err != nil {
		return nil, err
	}
	if err := checkIdempotencyKey(req.GetIdempotencyKey()); err != nil {
		return nil, err
	}
	hash, err := requestHash(req)
	if err != nil {
		return nil, err
	}
	call := domain.ProvisioningCall{
		ProvisioningKey: domain.ProvisioningKey{
			Caller: provisioningCaller(id), ActorIssuer: p.issuer, ActorSubject: id.Subject,
			Operation: domain.OpProvisionTeam, IdempotencyKey: req.GetIdempotencyKey(),
		},
		OperationID: NewID("op"), RequestHash: hash,
	}
	if raw, done, err := p.replay(ctx, call); done || err != nil {
		return raw, err
	}
	in := req.GetTeam()
	team := &domain.Team{ID: NewID("tm"), Name: in.GetName(), Slug: in.GetSlug(), DisplayName: in.GetDisplayName(), SharkfinHandle: in.GetSharkfinHandle()}
	if in != nil && in.OrgMemory != nil {
		if team.OrgMemory, err = domain.ParseOrgMemoryMode(in.GetOrgMemory()); err != nil {
			return nil, err
		}
	}
	if err := team.Normalize(); err != nil {
		return nil, err
	}
	// Joining a team that the policy gives protected rights takes policy:admin.
	check := func(_ domain.GuardReader, guard *policy.Guard) error {
		return refusePrivilegedTarget(guard, "team:"+team.Slug)
	}
	first := &domain.TeamMember{Kind: domain.MemberKindUser, Principal: id.Subject, Username: id.CanonicalName()}
	encode := func() ([]byte, error) {
		record, err := asRecord(teamToResponse(team), &hivev1.TeamRecord{})
		if err != nil {
			return nil, err
		}
		return wire.Marshal(&hivev1.ProvisionTeamResponse{Team: record, FirstMember: &hivev1.TeamMember{
			Kind: string(first.Kind), Principal: first.Principal, Username: first.Username, CanHoldHandle: first.CanHoldHandle, Explicit: true,
		}})
	}
	var op *domain.ProvisioningOperation
	var replayed bool
	err = p.authz.delegatedWrite(ctx, check, func(w domain.GuardedWriter) (err error) {
		op, replayed, err = w.ProvisionTeam(ctx, call, team, first, encode)
		return err
	})
	if err != nil {
		return nil, err
	}
	auditTeam(ctx, "provisioning."+call.Operation, op.ResourceID, id.Subject, "slug", team.Slug, "org_memory", string(team.OrgMemory), "replayed", replayed)
	return op.Response, nil
}

// replay returns the recorded answer of call, if it was done before.
func (p *provisioner) replay(ctx context.Context, call domain.ProvisioningCall) ([]byte, bool, error) {
	op, err := p.store.GetProvisioningOperation(ctx, call)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return op.Response, op.Done, nil
}

func (p *provisioner) project(ctx context.Context, req *hivev1.ProvisionProjectRequest) ([]byte, error) {
	d, call, err := p.execution(ctx, req.GetContext(), req.GetIdempotencyKey(), domain.OpProvisionProject, req)
	if err != nil {
		return nil, err
	}
	if req.GetProject().GetTeamId() != d.teamID {
		return nil, denied()
	}
	if err := p.may(d, "agent:manage"); err != nil {
		return nil, err
	}
	if err := p.useSetupGrant(ctx, d); err != nil {
		return nil, err
	}
	project := &domain.Project{
		ID: NewID("prj"), Name: req.GetProject().GetName(), TeamID: d.teamID,
		SharkfinHandle: req.GetSharkfinHandle(), HandleHolders: req.GetEligibleHolderAgentIds(),
	}
	op, replayed, err := p.store.ProvisionProject(ctx, call, project, func() ([]byte, error) {
		record, err := asRecord(projectToResponse(project), &hivev1.ProjectRecord{})
		if err != nil {
			return nil, err
		}
		return wire.Marshal(&hivev1.ProvisionProjectResponse{Project: record, Revision: 1})
	})
	if err != nil {
		return nil, err
	}
	auditDelegated(d, call, op.ResourceID, replayed, "project", project.Name)
	return op.Response, nil
}

func (p *provisioner) role(ctx context.Context, req *hivev1.ProvisionRoleRequest) ([]byte, error) {
	d, call, err := p.execution(ctx, req.GetContext(), req.GetIdempotencyKey(), domain.OpProvisionRole, req)
	if err != nil {
		return nil, err
	}
	in := req.GetRole()
	if in.GetOwnerTeamId() != d.teamID {
		return nil, denied()
	}
	if err := p.may(d, "role:write"); err != nil {
		return nil, err
	}
	role := &domain.Role{ID: NewID("rl"), Name: in.GetName(), ParentID: in.GetParentId(), OwnerTeamID: d.teamID, LockMode: in.GetLock()}
	if role.Name == "" || !domain.ValidRoleLockMode(role.LockMode) {
		return nil, refuse(codeInvalid, "The role needs a name and a valid lock.")
	}
	if err := authorizeRoleEntry(d.ctx, p.store, p.authz, role); err != nil {
		return nil, err
	}
	if err := p.useSetupGrant(ctx, d); err != nil {
		return nil, err
	}
	team, err := p.store.GetTeam(ctx, d.teamID)
	if err != nil {
		return nil, err
	}
	op, replayed, err := p.store.ProvisionRole(ctx, call, role, func() ([]byte, error) {
		record, err := asRecord(roleToResponse(role, team), &hivev1.RoleRecord{})
		if err != nil {
			return nil, err
		}
		return wire.Marshal(&hivev1.ProvisionRoleResponse{Role: record, Revision: 1})
	})
	if err != nil {
		return nil, err
	}
	auditDelegated(d, call, op.ResourceID, replayed, "role", role.Name)
	return op.Response, nil
}

func (p *provisioner) agent(ctx context.Context, req *hivev1.ProvisionAgentRequest) ([]byte, error) {
	d, call, err := p.execution(ctx, req.GetContext(), req.GetIdempotencyKey(), domain.OpProvisionAgent, req)
	if err != nil {
		return nil, err
	}
	in := req.GetAgent()
	if in.GetTeamId() != d.teamID {
		return nil, denied()
	}
	// As for POST /v1/agents: the primary team makes the agent a member.
	if err := p.may(d, "agent:manage", "team:manage"); err != nil {
		return nil, err
	}
	if err := authorizeToolSet(d.ctx, p.authz, "", in.GetToolSet()); err != nil {
		return nil, err
	}
	if req.GetIsProjectLead() {
		if req.GetProjectId() == "" {
			return nil, refuse(codeInvalid, "is_project_lead needs project_id.")
		}
		if err := p.may(d, CapProjectLeadManage); err != nil {
			return nil, err
		}
		// An agent can't make itself a Lead, also not by creating itself.
		if d.caller == "agent:"+in.GetId() {
			return nil, denied()
		}
	}
	if id := req.GetProjectId(); id != "" {
		project, err := p.store.GetProject(ctx, id)
		if errors.Is(err, domain.ErrNotFound) || (err == nil && project.TeamID != d.teamID) {
			return nil, denied()
		}
		if err != nil {
			return nil, err
		}
	}
	raw, done, replayErr := p.replay(ctx, call)
	if !done && replayErr == nil && d.setupGrant != nil {
		// Somebody who may not create this agent gets no setup grant issued. The
		// check is made again with the write.
		agent, roles := requestedAgent(req, d.teamID)
		if err := p.authz.guardedWrite(ctx, p.checkRequestedAgent(d, agent, roles)); err != nil {
			return nil, err
		}
	}
	if err := p.useSetupGrant(ctx, d); err != nil {
		return nil, err
	}
	if done || replayErr != nil {
		if replayErr == nil {
			auditDelegated(d, call, in.GetId(), true)
		}
		return raw, replayErr
	}
	switch {
	case in.GetNexusVmId() != "" || in.GetProject() != "":
		return nil, refuse(codeInvalid, "agent.nexus_vm_id and agent.project must be empty; use project_id.")
	case req.GetCanHoldProjectHandle() && req.GetProjectId() == "":
		return nil, refuse(codeInvalid, "can_hold_project_handle needs project_id.")
	case in.GetName() == "":
		return nil, refuse(codeInvalid, "agent.name is required.")
	}
	if err := validateNewAgentID(p.authz, in.GetId()); err != nil {
		return nil, err
	}
	if err := checkNewAgentIDFormat(in.GetId()); err != nil {
		return nil, err
	}
	if _, err := p.store.GetTeam(ctx, d.teamID); err != nil {
		return nil, err
	}
	agent, roles := requestedAgent(req, d.teamID)
	seen := map[string]bool{}
	for _, r := range req.GetRoles() {
		if r.GetAgentId() != "" || r.GetRoleId() == "" || seen[r.GetRoleId()] {
			return nil, refuse(codeInvalid, "Each of roles needs its own role_id and an empty agent_id.")
		}
		seen[r.GetRoleId()] = true
	}
	place := domain.ProjectPlacement{ProjectID: req.GetProjectId(), HoldsHandle: req.GetCanHoldProjectHandle(), IsLead: req.GetIsProjectLead()}
	encode := func() ([]byte, error) {
		record, err := asRecord(agentToResponse(agent), &hivev1.AgentRecord{})
		if err != nil {
			return nil, err
		}
		for _, r := range roles {
			record.Roles = append(record.Roles, &hivev1.AgentRoleAssignment{AgentId: agent.ID, RoleId: r.RoleID, Priority: int32(r.Priority)}) //nolint:gosec // came from an int32
		}
		return wire.Marshal(&hivev1.ProvisionAgentResponse{Agent: record, Revision: 1, ProjectLeadAssigned: place.IsLead})
	}
	var op *domain.ProvisioningOperation
	var replayed bool
	check := p.checkRequestedAgent(d, agent, roles)
	err = p.authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) (err error) {
		if err := check(tx, guard); err != nil {
			return err
		}
		op, replayed, err = tx.ProvisionAgent(ctx, call, agent, place, roles, encode)
		return err
	})
	if err != nil {
		return nil, err
	}
	auditDelegated(d, call, op.ResourceID, replayed, "project_id", req.GetProjectId(), "tool_set", agent.ToolSet, "lead_id", agent.LeadID,
		"project_lead", place.IsLead)
	return op.Response, nil
}

// requestedAgent is the agent that req describes, with its roles.
func requestedAgent(req *hivev1.ProvisionAgentRequest, teamID string) (*domain.Agent, []domain.AgentRole) {
	in := req.GetAgent()
	roles := make([]domain.AgentRole, 0, len(req.GetRoles()))
	for _, r := range req.GetRoles() {
		roles = append(roles, domain.AgentRole{AgentID: in.GetId(), RoleID: r.GetRoleId(), Priority: int(r.GetPriority())})
	}
	return &domain.Agent{
		ID: in.GetId(), Name: in.GetName(), TeamID: teamID, Model: in.GetModel(), Runtime: in.GetRuntime(),
		LeadID: in.GetLeadId(), ToolSet: in.GetToolSet(),
	}, roles
}

// checkRequestedAgent checks in a guarded write that the person may create the
// agent with these roles.
func (p *provisioner) checkRequestedAgent(d *delegation, agent *domain.Agent, roles []domain.AgentRole) func(domain.GuardedTx, *policy.Guard) error {
	delegated := p.authz.isDelegated(d.ctx)
	return func(tx domain.GuardedTx, guard *policy.Guard) error {
		if err := checkNewAgent(d.ctx, tx, guard, delegated, agent, roles); err != nil {
			return err
		}
		return p.authz.checkRestrictedAgentID(d.ctx, tx, agent.ID, agent.TeamID)
	}
}

func (p *provisioner) cleanupProject(ctx context.Context, req *hivev1.ConditionalDeleteProjectRequest) ([]byte, error) {
	d, call, err := p.execution(ctx, req.GetContext(), req.GetIdempotencyKey(), domain.OpCleanupProject, req)
	if err != nil {
		return nil, err
	}
	target, err := cleanupTarget(req.GetProjectId(), req.GetExpectedIdempotencyKey(), req.GetExpectedRevision())
	if err != nil {
		return nil, err
	}
	project, err := p.store.GetProject(ctx, target.ResourceID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	if project != nil && project.TeamID != d.teamID {
		return nil, denied()
	}
	if err := p.may(d, "agent:manage"); err != nil {
		return nil, err
	}
	if err := p.useSetupGrant(ctx, d); err != nil {
		return nil, err
	}
	out := &hivev1.ConditionalDeleteProjectResponse{ProjectId: target.ResourceID}
	raw, err := wire.Marshal(out)
	if err != nil {
		return nil, err
	}
	op, gone, err := p.store.CleanupProject(ctx, call, target, callerActor(d.ctx), raw)
	if err != nil {
		return nil, err
	}
	auditDelegated(d, call, target.ResourceID, false, "already_removed", gone)
	if gone {
		out.AlreadyRemoved = true
		return wire.Marshal(out)
	}
	return op.Response, nil
}

func cleanupTarget(id, key string, revision int64) (domain.CleanupTarget, error) {
	if key == "" || revision <= 0 {
		return domain.CleanupTarget{}, refuse(codeInvalid, "expected_idempotency_key and expected_revision are required.")
	}
	return domain.CleanupTarget{ResourceID: id, ExpectedKey: key, ExpectedRevision: revision}, nil
}

func (p *provisioner) cleanupAgent(ctx context.Context, req *hivev1.ConditionalDeleteAgentRequest) ([]byte, error) {
	d, call, err := p.execution(ctx, req.GetContext(), req.GetIdempotencyKey(), domain.OpCleanupAgent, req)
	if err != nil {
		return nil, err
	}
	target, err := cleanupTarget(req.GetAgentId(), req.GetExpectedIdempotencyKey(), req.GetExpectedRevision())
	if err != nil {
		return nil, err
	}
	agent, err := p.store.GetAgent(ctx, target.ResourceID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	if agent != nil && agent.TeamID != d.teamID {
		return nil, denied()
	}
	if err := p.may(d, "agent:manage", "team:manage"); err != nil {
		return nil, err
	}
	if agent != nil && d.setupGrant != nil {
		// Somebody who may not remove this agent gets no setup grant issued. The
		// check is made again with the write.
		if err := p.authz.delegatedWrite(d.ctx, checkAgentDelete(agent.ID), func(domain.GuardedWriter) error { return nil }); err != nil {
			return nil, err
		}
	}
	if err := p.useSetupGrant(ctx, d); err != nil {
		return nil, err
	}
	// A caller that goes away must not leave the agent half removed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), provisioningTimeout)
	defer cancel()
	var op *domain.ProvisioningOperation
	var drives []domain.ProvisionedDrive
	var gone bool
	fence := func(w domain.GuardedWriter) (err error) {
		op, drives, gone, err = w.FenceAgentCleanup(ctx, call, target, provisioningLease)
		return err
	}
	if agent != nil {
		err = p.authz.delegatedWrite(d.ctx, checkAgentDelete(agent.ID), fence)
	} else {
		err = fence(p.store)
	}
	if err != nil {
		return nil, err
	}
	out := &hivev1.ConditionalDeleteAgentResponse{AgentId: target.ResourceID, State: commonv1.ProvisioningStepState_PROVISIONING_STEP_STATE_SUCCEEDED}
	if gone {
		out.AlreadyRemoved = true
		return wire.Marshal(out)
	}
	if op.Done {
		return op.Response, nil
	}
	finished := false
	defer func() {
		if !finished {
			p.release(op.OperationID, false)
		}
	}()
	if p.enrollments != nil {
		confirmed, err := p.enrollments.RevokeForCleanup(ctx, target.ResourceID, op.OperationID)
		if err != nil {
			log.Warn("revoke credentials of a removed agent", "agent_id", target.ResourceID, "err", err)
		}
		if err != nil || !confirmed {
			out.State = commonv1.ProvisioningStepState_PROVISIONING_STEP_STATE_RUNNING
			return wire.Marshal(out)
		}
	}
	if out.Retained, err = p.cleanupDrives(ctx, op.OperationID, call.IdempotencyKey, drives); err != nil {
		return nil, err
	}
	raw, err := wire.Marshal(out)
	if err != nil {
		return nil, err
	}
	if op, err = p.store.FinishAgentCleanup(ctx, op.OperationID, callerActor(d.ctx), raw); err != nil {
		return nil, err
	}
	finished = true
	auditDelegated(d, call, target.ResourceID, false, "retained_drives", len(out.Retained))
	return op.Response, nil
}
