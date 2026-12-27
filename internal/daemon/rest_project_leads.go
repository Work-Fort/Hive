// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// CapProjectLeadManage lets a caller choose the Leads of a team's projects.
const CapProjectLeadManage = "project:lead:manage"

// projectIDPrefix starts every project ID. A project name can't have a "_".
const projectIDPrefix = "prj_"

type setProjectLeadsBody struct {
	protoBody[hivev1.SetProjectLeadsRequest, *hivev1.SetProjectLeadsRequest]
}

type SetProjectLeadsInput struct {
	ID   string `path:"id" doc:"Project ID (prj_...); a name is refused"`
	Body setProjectLeadsBody
}

type projectLeadsOutput = provisioningOutput[hivev1.ProjectLeadsResponse, *hivev1.ProjectLeadsResponse]

func projectLeadsToResponse(l *domain.ProjectLeads, err error) (*projectLeadsOutput, error) {
	if err != nil {
		return nil, mapDomainErr(err)
	}
	raw, err := wire.Marshal(&hivev1.ProjectLeadsResponse{ProjectId: l.ProjectID, LeadAgentIds: l.AgentIDs, Revision: l.Revision})
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := &projectLeadsOutput{}
	out.Body.raw = raw
	return out, nil
}

// checkSetProjectLeads refuses requests that could be a mistake: an empty
// list and a missing one look the same.
func checkSetProjectLeads(req *hivev1.SetProjectLeadsRequest) error {
	switch {
	case req.GetExpectedRevision() < 1:
		return huma.Error400BadRequest("expected_revision is required.")
	case req.GetClearAll() && len(req.GetLeadAgentIds()) > 0:
		return huma.Error400BadRequest("clear_all and lead_agent_ids exclude each other.")
	case !req.GetClearAll() && len(req.GetLeadAgentIds()) == 0:
		return huma.Error400BadRequest("Set clear_all to remove all Leads.")
	}
	return nil
}

func registerProjectLeadRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Projects"}

	huma.Register(api, huma.Operation{
		OperationID: "get-project-leads",
		Method:      http.MethodGet,
		Path:        "/v1/projects/{id}/leads",
		Summary:     "Get the Leads of a project",
		Description: "Open to whoever may read the project and to project:lead:manage holders on its team.",
		Tags:        tags,
	}, func(ctx context.Context, input *ProjectPathInput) (*projectLeadsOutput, error) {
		p, err := authorizedProject(ctx, store, authz, input.ID, func(ctx context.Context, p *domain.Project) error {
			denied := authz.AuthorizeProjectRead(ctx, p)
			if errors.Is(denied, domain.ErrPermissionDenied) && authz.AuthorizeREST(ctx, CapProjectLeadManage, p.TeamID) == nil {
				return nil
			}
			return denied
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return projectLeadsToResponse(store.GetProjectLeads(ctx, p.ID))
	})

	huma.Register(api, huma.Operation{
		OperationID: "set-project-leads",
		Method:      http.MethodPut,
		Path:        "/v1/projects/{id}/leads",
		Summary:     "Replace the Leads of a project",
		Description: "Needs project:lead:manage on the project's team; agent:manage and team:manage don't include it, and an agent can't add itself. " +
			"Takes only the project ID. Refused with 409 when expected_revision isn't the current one: read the Leads again and decide again. " +
			"Each Lead must be an active agent of the project's team (422). Removing all Leads takes clear_all.",
		Tags: tags,
	}, func(ctx context.Context, input *SetProjectLeadsInput) (*projectLeadsOutput, error) {
		// A name could belong to another project since the caller read the
		// Leads, with the same revision, so it isn't even looked up.
		if !strings.HasPrefix(input.ID, projectIDPrefix) {
			return nil, huma.Error400BadRequest("Use the project ID (prj_...), not a name.")
		}
		p, err := store.GetProject(ctx, input.ID)
		if errors.Is(err, domain.ErrNotFound) {
			// Only holders for all teams learn that it doesn't exist.
			if authErr := authz.AuthorizeREST(ctx, CapProjectLeadManage, ""); authErr != nil {
				return nil, mapDomainErr(authErr)
			}
		}
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, CapProjectLeadManage, p.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		req := input.Body.Message()
		if err := checkSetProjectLeads(req); err != nil {
			return nil, err
		}
		change := domain.ProjectLeadsChange{
			ProjectID: p.ID, TeamID: p.TeamID, AgentIDs: req.GetLeadAgentIds(), ExpectedRevision: req.GetExpectedRevision(),
		}
		if id, ok := hiveauth.IdentityFromContext(ctx); ok {
			change.AssignedBy, change.CallerAgentID = provisioningCaller(id), id.AgentID()
		}
		leads, err := store.SetProjectLeads(ctx, change)
		if err == nil {
			auditTeam(ctx, "project.leads", p.TeamID, "", "project_id", p.ID, "project", p.Name,
				"lead_agent_ids", leads.AgentIDs, "revision", leads.Revision)
		}
		return projectLeadsToResponse(leads, err)
	})
}
