// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// maxPlannedAgents is how many agents one preview may plan.
const maxPlannedAgents = 32

func blocked(code, field, message string) *commonv1.BlockedReason {
	return &commonv1.BlockedReason{Code: code, Field: field, Message: message}
}

// namesExecutionContext reports whether a preview was sent with the context
// of a run, which has fields that the preview context lacks.
func namesExecutionContext(raw []byte) bool {
	var body struct {
		Context map[string]json.RawMessage `json:"context"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return false
	}
	for _, k := range []string{"plan_id", "planId", "run_id", "runId", "step_id", "stepId"} {
		if _, ok := body.Context[k]; ok {
			return true
		}
	}
	return false
}

// preview says what provisioning would do for the person now. It stores
// nothing but a setup grant for the call itself.
func (p *provisioner) preview(ctx context.Context, req *hivev1.PreviewProjectProvisioningRequest, raw []byte) ([]byte, error) {
	c := req.GetContext()
	if err := checkContextFields(map[string]string{
		"actor_issuer": c.GetActorIssuer(), "actor_subject": c.GetActorSubject(), "team_id": c.GetTeamId(),
	}); err != nil {
		return nil, err
	}
	if namesExecutionContext(raw) {
		return nil, refuse(codeInvalid, "A preview takes a preview context.")
	}
	d, err := p.accept(ctx, c.GetActorIssuer(), c.GetActorSubject(), c.GetTeamId(), domain.SetupOpPreview)
	if err != nil {
		return nil, err
	}
	// The answer describes the team, so it is only for somebody who may see it.
	if member, err := p.authz.isTeamMember(d.ctx, d.teamID); err != nil {
		return nil, err
	} else if !member {
		if err := p.authz.AuthorizeRESTAny(d.ctx, "", "team:read", "team:manage", "agent:manage"); err != nil {
			return nil, err
		}
	}
	if err := p.useSetupGrant(ctx, d); err != nil {
		return nil, err
	}
	if len(req.GetAgents()) > maxPlannedAgents {
		return nil, refuse(codeLimit, "A project may start with at most %d agents.", maxPlannedAgents)
	}
	out := &hivev1.PreviewProjectProvisioningResponse{
		ProjectLeadAssignmentSupported: true,
	}
	// Planned agents get the default node.
	var node ProvisioningNode
	if len(p.limits.Nodes) > 0 {
		node = p.limits.Nodes[0]
	}
	out.EnrollmentMode = enrollmentModes[p.enrollmentMode(ctx, node)]

	switch req.GetRequestedAudience() {
	case commonv1.AudienceScope_AUDIENCE_SCOPE_TEAM:
	case commonv1.AudienceScope_AUDIENCE_SCOPE_MEMBERS:
		out.BlockedReasons = append(out.BlockedReasons, blocked("isolation_unsupported", "requested_audience",
			"Hive can't limit a project to named members: the whole team sees it and its memory."))
	case commonv1.AudienceScope_AUDIENCE_SCOPE_FORT, commonv1.AudienceScope_AUDIENCE_SCOPE_PUBLIC:
		out.BlockedReasons = append(out.BlockedReasons, blocked("audience_unsupported", "requested_audience",
			"Hive shows a project to its team only."))
	default:
		return nil, refuse(codeAudience, "requested_audience is missing or unknown.")
	}

	missing := func(capability, field string) error {
		err := p.may(d, capability)
		if errors.Is(err, domain.ErrPermissionDenied) {
			out.BlockedReasons = append(out.BlockedReasons, blocked("missing_right", field, "You need "+capability+" on the team."))
			return nil
		}
		return err
	}
	if err := missing("agent:manage", "project_name"); err != nil {
		return nil, err
	}
	if len(req.GetAgents()) > 0 {
		if err := missing("team:manage", "agents"); err != nil {
			return nil, err
		}
	}
	if err := p.previewNames(ctx, req, out); err != nil {
		return nil, err
	}
	prof, err := p.teamDefault(ctx, d.teamID)
	if err != nil {
		return nil, err
	}
	if out.Runtime, err = p.previewRuntime(ctx, prof); err != nil {
		return nil, err
	}
	for i, a := range req.GetAgents() {
		ready, err := p.previewAgent(ctx, d, a, i, prof, out)
		if err != nil {
			return nil, err
		}
		out.Agents = append(out.Agents, ready)
	}
	if out.Audience, err = p.previewAudience(ctx, d.teamID, req.GetAgents()); err != nil {
		return nil, err
	}
	return wire.Marshal(out)
}

// exists turns a lookup into whether it found something.
func exists(err error) (bool, error) {
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (p *provisioner) previewNames(ctx context.Context, req *hivev1.PreviewProjectProvisioningRequest, out *hivev1.PreviewProjectProvisioningResponse) error {
	taken := func(field string, found bool, err error) error {
		if found {
			out.Conflicts = append(out.Conflicts, blocked("name_taken", field, "The name is taken."))
		}
		return err
	}
	if err := domain.ValidateProjectName(req.GetProjectName()); err != nil {
		out.BlockedReasons = append(out.BlockedReasons, blocked("invalid_name", "project_name", err.Error()))
	} else {
		_, err := p.store.LookupProjectByName(ctx, req.GetProjectName())
		found, err := exists(err)
		if err := taken("project_name", found, err); err != nil {
			return err
		}
	}
	if h := req.GetSharkfinHandle(); h != "" {
		if err := domain.ValidateProjectHandle(h); err != nil {
			out.BlockedReasons = append(out.BlockedReasons, blocked("invalid_name", "sharkfin_handle", err.Error()))
		} else {
			found, err := p.store.HandleTaken(ctx, h)
			if err := taken("sharkfin_handle", found, err); err != nil {
				return err
			}
		}
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for i, a := range req.GetAgents() {
		_, err := p.store.GetAgent(ctx, a.GetAgentId())
		found, err := exists(err)
		if err := taken(fmt.Sprintf("agents[%d].agent_id", i), found || ids[a.GetAgentId()], err); err != nil {
			return err
		}
		_, err = p.store.LookupAgentByName(ctx, a.GetName())
		found, err = exists(err)
		if err := taken(fmt.Sprintf("agents[%d].name", i), found || names[a.GetName()], err); err != nil {
			return err
		}
		ids[a.GetAgentId()], names[a.GetName()] = true, true
	}
	return nil
}

// previewRuntime describes the team's default profile. Hive has no default
// for the whole fort, so source is "team" or empty.
func (p *provisioner) previewRuntime(ctx context.Context, prof *domain.ResolvedProfile) (*hivev1.RuntimeReadiness, error) {
	out := &hivev1.RuntimeReadiness{}
	if prof == nil || prof.Account == "" {
		return out, nil
	}
	out.Source, out.CredentialRef = "team", prof.CredentialRef
	// Hive has no limit of agents per account.
	out.PoolAvailable = true
	for _, source := range []string{domain.CredentialSourceAuthShare, domain.CredentialSourceSecret} {
		if prof.CredentialRef == "" || (prof.CredentialSource != "" && prof.CredentialSource != source) {
			continue
		}
		entries, err := p.store.ListCredentialInventory(ctx, source)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			out.CredentialAvailable = out.CredentialAvailable || e.Ref == prof.CredentialRef
		}
	}
	images, err := p.images.Images(ctx)
	if err != nil {
		return nil, err
	}
	// Local agents run on this machine, without an image.
	out.ImageAvailable = p.local || len(images[prof.Runtime]) > 0
	return out, nil
}

func (p *provisioner) previewAgent(ctx context.Context, d *delegation, a *hivev1.PlannedAgent, i int, prof *domain.ResolvedProfile, out *hivev1.PreviewProjectProvisioningResponse) (*hivev1.PlannedAgentReadiness, error) {
	r := &hivev1.PlannedAgentReadiness{AgentId: a.GetAgentId()}
	field := func(name string) string { return fmt.Sprintf("agents[%d].%s", i, name) }
	// What stops the agent from being created also blocks the plan.
	block := func(code, name, message string) {
		b := blocked(code, field(name), message)
		r.BlockedReasons = append(r.BlockedReasons, b)
		out.BlockedReasons = append(out.BlockedReasons, b)
	}
	if checkNewAgentIDFormat(a.GetAgentId()) != nil {
		block("invalid_name", "agent_id", "The agent ID isn't valid.")
	} else if err := authorizeNewAgentID(d.ctx, p.authz, a.GetAgentId()); err != nil {
		var pe *provisioningError
		if errors.As(provisioningErr(err), &pe) && pe.msg.GetCode() == codeUnavailable {
			return nil, err
		}
		block("missing_right", "agent_id", "You may not use this agent ID.")
	}
	if a.GetName() == "" {
		block("invalid_name", "name", "The agent needs a name.")
	}
	if a.GetRoleId() != "" {
		_, err := p.store.GetRole(ctx, a.GetRoleId())
		if found, err := exists(err); err != nil {
			return nil, err
		} else if !found {
			block("role_unknown", "role_id", "The role doesn't exist.")
		}
	}
	if a.GetToolSet() != "" {
		err := authorizeToolSet(d.ctx, p.authz, "", a.GetToolSet())
		if errors.Is(err, domain.ErrPermissionDenied) {
			block("missing_right", "tool_set", "You need agent:manage for all teams to choose a tool set.")
		} else if err != nil {
			return nil, err
		}
	}
	if a.GetIsProjectLead() {
		err := p.may(d, CapProjectLeadManage, "agent:manage", "team:manage")
		if errors.Is(err, domain.ErrPermissionDenied) {
			block("missing_right", "is_project_lead", "You may not assign project Leads in this team.")
		} else if err != nil {
			return nil, err
		}
	}
	// The rest only keeps the agent from working by itself.
	wait := func(code, name, message string) {
		r.BlockedReasons = append(r.BlockedReasons, blocked(code, field(name), message))
	}
	switch {
	case out.Runtime.GetSource() == "":
		wait("runtime_missing", "agent_id", "The team has no default runtime.")
	case !out.Runtime.GetCredentialAvailable():
		wait("credential_unavailable", "agent_id", "The credential of the default runtime isn't available.")
	case !p.local && (p.replacements == nil || !out.Runtime.GetImageAvailable()):
		wait("image_unavailable", "tool_set", "There is no image for the default runtime.")
	case !p.local && a.GetToolSet() != "":
		if _, err := p.replacements.ResolveRuntimeImage(ctx, prof.Runtime, a.GetToolSet(), ""); err != nil {
			wait("image_unavailable", "tool_set", "There is no image for the default runtime and this tool set.")
		}
	}
	if out.EnrollmentMode == hivev1.EnrollmentMode_ENROLLMENT_MODE_MANUAL {
		wait("enrollment_unavailable", "agent_id", "A person must place the agent's credential.")
	}
	r.Ready = len(r.BlockedReasons) == 0
	return r, nil
}

// audienceCapabilities let somebody outside the team see a project.
var audienceCapabilities = []string{"team:read", "team:manage", "agent:read", "agent:manage", "memory:read"}

// previewAudience counts the team with the planned agents. The digest covers
// who they are and the policy rules that let others in, so it is the same
// after the plan created its agents and changes with anything else.
func (p *provisioner) previewAudience(ctx context.Context, teamID string, planned []*hivev1.PlannedAgent) (*commonv1.EffectiveAudience, error) {
	members, err := p.store.ListTeamMembers(ctx, teamID)
	if err != nil {
		return nil, err
	}
	who := map[string]bool{}
	for _, m := range members {
		who[string(m.Kind)+":"+m.Principal] = true
	}
	for _, a := range planned {
		who[string(domain.MemberKindAgent)+":"+a.GetAgentId()] = true
	}
	out := &commonv1.EffectiveAudience{Scope: commonv1.AudienceScope_AUDIENCE_SCOPE_TEAM}
	names := make([]string, 0, len(who))
	for n := range who {
		names = append(names, n)
		if strings.HasPrefix(n, string(domain.MemberKindAgent)+":") {
			out.AgentCount++
		} else {
			out.HumanCount++
		}
	}
	slices.Sort(names)
	rules := []policy.Rule{}
	var groups map[string][]string
	if provider := p.authz.Provider(); provider != nil {
		if pol := provider.Current(); pol != nil {
			groups = pol.Groups
			for _, r := range pol.Hive {
				if slices.ContainsFunc(r.Capabilities, func(c string) bool {
					return c == "*" || slices.Contains(audienceCapabilities, policy.CanonicalCapability(c))
				}) {
					rules = append(rules, r)
				}
			}
		}
	}
	content, err := json.Marshal(map[string]any{"team": teamID, "scope": "team", "members": names, "rules": rules, "groups": groups})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(content)
	out.Digest = "sha256:" + hex.EncodeToString(sum[:])
	out.Summary = fmt.Sprintf("Everyone in the team, also in its other projects: %d people and %d agents.", out.HumanCount, out.AgentCount)
	return out, nil
}
