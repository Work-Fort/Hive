// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

type toolSetImageResponse struct {
	Runtime     string    `json:"runtime" doc:"Runtime the image is for, as in the runtime images"`
	NodeID      string    `json:"node_id" doc:"Nexus node that has the image"`
	Image       string    `json:"image"`
	SetRevision int64     `json:"set_revision" doc:"Revision of the set the build read"`
	ReportedBy  string    `json:"reported_by,omitempty"`
	ReportedAt  time.Time `json:"reported_at"`
}

type toolSetResponse struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	domain.ToolSetContent
	Revision  int64                  `json:"revision" doc:"Starts at 1 and rises when the content changes"`
	Images    []toolSetImageResponse `json:"images" doc:"Current image per runtime and node: the latest report that did not fail"`
	CreatedAt time.Time              `json:"created_at"`
	UpdatedAt time.Time              `json:"updated_at"`
}

type ToolSetOutput struct {
	Body toolSetResponse
}

type ToolSetListOutput struct {
	Body []toolSetResponse
}

type ToolSetPathInput struct {
	Name string `path:"name" doc:"Tool set name"`
}

type PutToolSetInput struct {
	Name string `path:"name" doc:"Tool set name: lower-case letters, digits, dot, dash and underscore"`
	Body struct {
		Description string `json:"description,omitempty"`
		domain.ToolSetContent
	}
}

type ReportToolSetImageInput struct {
	Name string `path:"name" doc:"Tool set name"`
	Body struct {
		Runtime     string `json:"runtime" doc:"Runtime the image is for, as in the runtime images"`
		NodeID      string `json:"node_id" doc:"Nexus node that has the image"`
		Image       string `json:"image" doc:"Image as Nexus lists it"`
		SetRevision int64  `json:"set_revision" doc:"Revision of the set the build read"`
	}
}

type ReportToolSetImageOutput struct {
	Body struct {
		Image   toolSetImageResponse   `json:"image"`
		Queued  []replace.QueuedAgent  `json:"queued" doc:"Agents that get the image"`
		Skipped []replace.SkippedAgent `json:"skipped" doc:"Other agents of the set and why they do not get it now"`
	}
}

func toolSetImageToResponse(i *domain.ToolSetImage) toolSetImageResponse {
	return toolSetImageResponse{
		Runtime: i.Runtime, NodeID: i.NodeID, Image: i.Image, SetRevision: i.SetRevision, ReportedBy: i.ReportedBy, ReportedAt: i.ReportedAt,
	}
}

// toolSetToResponse picks the set's images from current.
func toolSetToResponse(t *domain.ToolSet, current []*domain.ToolSetImage) toolSetResponse {
	out := toolSetResponse{
		Name: t.Name, Description: t.Description, ToolSetContent: t.ToolSetContent, Revision: t.Revision,
		Images: []toolSetImageResponse{}, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
	for _, i := range current {
		if i.ToolSet == t.Name {
			out.Images = append(out.Images, toolSetImageToResponse(i))
		}
	}
	return out
}

func reportErr(err error) error {
	switch {
	case errors.Is(err, replace.ErrDisabled):
		return huma.Error503ServiceUnavailable("Hive cannot check images: no Nexus URL is configured")
	case errors.Is(err, replace.ErrNexus):
		return huma.Error503ServiceUnavailable(err.Error())
	case errors.Is(err, replace.ErrImageNotOnNode):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, replace.ErrImageListed):
		return huma.Error409Conflict(err.Error())
	}
	return mapDomainErr(err)
}

// registerToolSetRoutes exposes the tool sets and the reports of the images
// built from them. Both decide what runs in the agents' VMs, so changes need
// org-wide agent:manage.
func registerToolSetRoutes(api huma.API, store domain.Store, svc *replace.Service, authz *AuthzService) {
	tags := []string{"Tool sets"}

	huma.Register(api, huma.Operation{
		OperationID: "list-tool-sets",
		Method:      http.MethodGet,
		Path:        "/v1/tool-sets",
		Summary:     "List tool sets",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*ToolSetListOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, "agent:read", "agent:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		sets, err := store.ListToolSets(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		reports, err := store.ListToolSetImages(ctx, "", "")
		if err != nil {
			return nil, mapDomainErr(err)
		}
		current := domain.CurrentToolSetImages(reports)
		out := &ToolSetListOutput{Body: make([]toolSetResponse, len(sets))}
		for i, t := range sets {
			out.Body[i] = toolSetToResponse(t, current)
		}
		return out, nil
	})

	// output returns t with its current images.
	output := func(ctx context.Context, t *domain.ToolSet) (*ToolSetOutput, error) {
		reports, err := store.ListToolSetImages(ctx, t.Name, "")
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ToolSetOutput{Body: toolSetToResponse(t, domain.CurrentToolSetImages(reports))}, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-tool-set",
		Method:      http.MethodGet,
		Path:        "/v1/tool-sets/{name}",
		Summary:     "Get a tool set with its current images",
		Tags:        tags,
	}, func(ctx context.Context, input *ToolSetPathInput) (*ToolSetOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, "agent:read", "agent:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		t, err := store.GetToolSet(ctx, input.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return output(ctx, t)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-tool-set",
		Method:      http.MethodPut,
		Path:        "/v1/tool-sets/{name}",
		Summary:     "Create or replace a tool set",
		Description: "Hive stores the set and builds nothing. The revision rises when the content changes.",
		Tags:        tags,
	}, func(ctx context.Context, input *PutToolSetInput) (*ToolSetOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		t := &domain.ToolSet{Name: input.Name, Description: input.Body.Description, ToolSetContent: input.Body.ToolSetContent}
		if err := store.PutToolSet(ctx, t); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_set.put", "", "", "tool_set", t.Name, "revision", t.Revision)
		return output(ctx, t)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-tool-set",
		Method:        http.MethodDelete,
		Path:          "/v1/tool-sets/{name}",
		Summary:       "Delete a tool set and its reported images",
		Description:   "Returns 409 while an agent refers to the set.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *ToolSetPathInput) (*struct{}, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.DeleteToolSet(ctx, input.Name); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_set.delete", "", "", "tool_set", input.Name)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "report-tool-set-image",
		Method:      http.MethodPost,
		Path:        "/v1/tool-sets/{name}/images",
		Summary:     "Report an image built from a tool set",
		Description: "Makes the image current for its runtime and node and queues the replacement of the agents that should run it. " +
			"Reporting an image again makes it current again and clears its failure. " +
			"Returns 422 when the image is not on the node, 409 when it belongs to another set or runtime, and 503 without Nexus.",
		Tags: tags,
	}, func(ctx context.Context, input *ReportToolSetImageInput) (*ReportToolSetImageOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		i := &domain.ToolSetImage{
			ToolSet: input.Name, SetRevision: input.Body.SetRevision, Runtime: input.Body.Runtime,
			NodeID: input.Body.NodeID, Image: input.Body.Image, ReportedBy: callerName(ctx),
		}
		// An agent reporting an image for its own set is not replaced by it.
		self := ""
		if caller := callerAgent(ctx, store); caller != nil {
			self = caller.ID
		}
		queued, skipped, err := svc.ReportImage(ctx, i, self)
		if !i.ReportedAt.IsZero() { // stored, even if queueing failed
			auditTeam(ctx, "tool_set.image_report", "", "", "tool_set", i.ToolSet, "set_revision", i.SetRevision,
				"runtime", i.Runtime, "node_id", i.NodeID, "image", i.Image, "queued", len(queued), "skipped", len(skipped))
		}
		if err != nil {
			return nil, reportErr(err)
		}
		out := &ReportToolSetImageOutput{}
		out.Body.Image = toolSetImageToResponse(i)
		out.Body.Queued = append([]replace.QueuedAgent{}, queued...)
		out.Body.Skipped = append([]replace.SkippedAgent{}, skipped...)
		return out, nil
	})
}
