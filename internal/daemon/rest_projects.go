// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

type projectResponse struct {
	ID        string    `json:"ID" doc:"Project ID"`
	Name      string    `json:"Name" doc:"Unique project name, such as sharkfin"`
	TeamID    string    `json:"TeamID" doc:"Team the project belongs to"`
	Memory    string    `json:"memory" enum:"enabled,disabled" doc:"The project's memory switch: enabled (default) or disabled"`
	CreatedAt time.Time `json:"CreatedAt" doc:"Creation timestamp"`
	UpdatedAt time.Time `json:"UpdatedAt" doc:"Last update timestamp"`

	SharkfinHandle *string `json:"sharkfin_handle,omitempty" doc:"Sharkfin mention handle, without the @; absent for none"`
}

// optionalString is nil for "".
func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func projectToResponse(p *domain.Project) projectResponse {
	return projectResponse{ID: p.ID, Name: p.Name, TeamID: p.TeamID, Memory: string(p.Memory.Effective()), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
		SharkfinHandle: optionalString(p.SharkfinHandle)}
}

type ProjectOutput struct {
	Body projectResponse
}

type ProjectListOutput struct {
	Body []projectResponse
}

type ListProjectsInput struct {
	TeamID string `query:"team_id" doc:"Only projects of this team"`
}

type CreateProjectInput struct {
	Body struct {
		Name   string `json:"name" doc:"Unique project name: lowercase letters, digits and inner hyphens" minLength:"1" maxLength:"64"`
		TeamID string `json:"team_id" doc:"Team the project belongs to" minLength:"1"`
	}
}

type UpdateProjectInput struct {
	ID   string `path:"id" doc:"Project ID or name"`
	Body struct {
		Name   string `json:"name,omitempty" doc:"New unique project name; omit to keep it. Refused with 409 while agents belong to the project" maxLength:"64"`
		TeamID string `json:"team_id,omitempty" doc:"Team to move the project to; omit to keep it"`
		Memory string `json:"memory,omitempty" enum:"enabled,disabled" doc:"The project's memory switch: disabled gives its agents no memory at any level and refuses memory writes from them or into the project's memory; needs team:manage on the project's team; omit to keep it"`
	}
}

type ProjectPathInput struct {
	ID string `path:"id" doc:"Project ID or name"`
}

type CreateProjectMemoryInput struct {
	ID      string `path:"id" doc:"Project ID or name"`
	IfMatch string `header:"If-Match" doc:"Refused with 400: a new document has no revision"`
	Body    teamMemoryBody
}

// Resolve validates markdown content before the handler runs.
func (i *CreateProjectMemoryInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.validate(prefix)
}

type UpdateProjectMemoryInput struct {
	ID      string `path:"id" doc:"Project ID or name"`
	DocID   string `path:"doc_id" doc:"Document ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
	Body    teamMemoryBody
}

// Resolve validates markdown content before the handler runs.
func (i *UpdateProjectMemoryInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.validate(prefix)
}

type ProjectMemoryPathInput struct {
	ID      string `path:"id" doc:"Project ID or name"`
	DocID   string `path:"doc_id" doc:"Document ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
}

type CreateOrgMemoryInput struct {
	IfMatch string `header:"If-Match" doc:"Refused with 400: a new document has no revision"`
	Body    teamMemoryBody
}

// Resolve validates markdown content before the handler runs.
func (i *CreateOrgMemoryInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.validate(prefix)
}

type UpdateOrgMemoryInput struct {
	DocID   string `path:"doc_id" doc:"Document ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
	Body    teamMemoryBody
}

// Resolve validates markdown content before the handler runs.
func (i *UpdateOrgMemoryInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.validate(prefix)
}

type OrgMemoryPathInput struct {
	DocID   string `path:"doc_id" doc:"Document ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
}

// lookupProject finds a project by ID or, failing that, by name.
func lookupProject(ctx context.Context, store domain.Store, ref string) (*domain.Project, error) {
	p, err := store.GetProject(ctx, ref)
	if errors.Is(err, domain.ErrNotFound) {
		p, err = store.LookupProjectByName(ctx, ref)
	}
	return p, err
}

// authorizedProject finds project ref and checks the caller with check. An
// unknown project is reported only to callers who may manage agents globally.
func authorizedProject(ctx context.Context, store domain.Store, authz *AuthzService, ref string,
	check func(context.Context, *domain.Project) error) (*domain.Project, error) {
	p, err := lookupProject(ctx, store, ref)
	if err != nil {
		if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
			if authErr := authz.AuthorizeRESTAny(ctx, "", "agent:read", "agent:manage"); authErr != nil {
				return nil, authErr
			}
		}
		return nil, err
	}
	if err := check(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func docsToResponse(docs []*domain.Document) []documentResponse {
	resp := make([]documentResponse, len(docs))
	for i, d := range docs {
		resp[i] = docToResponse(d)
	}
	return resp
}

// createSharedMemory stores a new shared memory document, with the caller as
// its author.
func createSharedMemory(ctx context.Context, store domain.Store, doc *domain.Document, action, teamID string) (*DocumentOutput, error) {
	caller := callerName(ctx)
	doc.ID, doc.AuthorID, doc.UpdatedBy = NewID("doc"), caller, caller
	if err := store.CreateDocument(ctx, doc, callerActor(ctx)); err != nil {
		return nil, mapDomainErr(err)
	}
	auditTeam(ctx, action, teamID, "", "document_id", doc.ID, "project_id", doc.ProjectID)
	return documentOutput(doc), nil
}

// getSharedMemory returns document id when it is shared memory of kind owned
// by projectID (ignored for organization memory).
func getSharedMemory(ctx context.Context, store domain.Store, kind domain.DocumentKind, projectID, id string) (*domain.Document, error) {
	doc, err := store.GetDocument(ctx, id)
	if err != nil {
		return nil, err
	}
	if doc.Kind != kind || doc.ProjectID != projectID {
		return nil, fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
	}
	return doc, nil
}

// updateSharedMemory changes an authorized organization or project memory
// document, recording the caller as its last editor.
func updateSharedMemory(ctx context.Context, store domain.Store, doc *domain.Document, teamID string, u domain.DocumentUpdate) (*DocumentOutput, error) {
	if _, err := domain.ParseDocumentLoad(string(u.Load)); err != nil {
		return nil, mapDomainErr(err)
	}
	updated, err := store.UpdateSharedMemory(ctx, doc.Kind, doc.ID, u, callerActor(ctx))
	if err != nil {
		return nil, mapDomainErr(err)
	}
	auditTeam(ctx, string(doc.Kind)+".update", teamID, "", "document_id", doc.ID, "project_id", doc.ProjectID)
	return documentOutput(updated), nil
}

// deleteSharedMemory deletes an authorized organization or project memory
// document.
func deleteSharedMemory(ctx context.Context, store domain.Store, doc *domain.Document, teamID string, base *int) error {
	if err := store.DeleteDocument(ctx, doc.ID, base, callerActor(ctx)); err != nil {
		return mapDomainErr(err)
	}
	auditTeam(ctx, string(doc.Kind)+".delete", teamID, "", "document_id", doc.ID, "project_id", doc.ProjectID)
	return nil
}

func registerProjectRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Projects"}

	huma.Register(api, huma.Operation{
		OperationID: "list-projects",
		Method:      http.MethodGet,
		Path:        "/v1/projects",
		Summary:     "List projects",
		Description: "Only the projects the caller may read: those of teams it may read the memory of or holds agent:read or agent:manage on, and its own.",
		Tags:        tags,
	}, func(ctx context.Context, input *ListProjectsInput) (*ProjectListOutput, error) {
		projects, err := store.ListProjects(ctx, input.TeamID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := []projectResponse{}
		for _, p := range projects {
			err := authz.AuthorizeProjectRead(ctx, p)
			if errors.Is(err, domain.ErrPermissionDenied) {
				continue
			}
			if err != nil {
				return nil, mapDomainErr(err)
			}
			resp = append(resp, projectToResponse(p))
		}
		return &ProjectListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-project",
		Method:        http.MethodPost,
		Path:          "/v1/projects",
		Summary:       "Create a project",
		Description:   "Needs agent:manage on the project's team.",
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *CreateProjectInput) (*ProjectOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", input.Body.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		p := &domain.Project{ID: NewID("prj"), Name: input.Body.Name, TeamID: input.Body.TeamID}
		if err := store.CreateProject(ctx, p); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "project.create", p.TeamID, "", "project_id", p.ID, "project", p.Name)
		return &ProjectOutput{Body: projectToResponse(p)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-project",
		Method:      http.MethodGet,
		Path:        "/v1/projects/{id}",
		Summary:     "Get a project by ID or name",
		Tags:        tags,
	}, func(ctx context.Context, input *ProjectPathInput) (*ProjectOutput, error) {
		p, err := authorizedProject(ctx, store, authz, input.ID, authz.AuthorizeProjectRead)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ProjectOutput{Body: projectToResponse(p)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-project",
		Method:      http.MethodPatch,
		Path:        "/v1/projects/{id}",
		Summary:     "Rename a project, move it to another team or set its memory switch",
		Description: "Needs agent:manage on the project's team, and on the new team when moving it. " +
			"A rename is refused with 409 while agents belong to the project. " +
			"Setting memory needs team:manage on the project's team.",
		Tags: tags,
	}, func(ctx context.Context, input *UpdateProjectInput) (*ProjectOutput, error) {
		changesProject := input.Body.Name != "" || input.Body.TeamID != "" || input.Body.Memory == ""
		p, err := authorizedProject(ctx, store, authz, input.ID, func(ctx context.Context, p *domain.Project) error {
			if input.Body.Memory != "" {
				// Only team:manage on the project's team flips the switch.
				if err := authz.AuthorizeREST(ctx, "team:manage", p.TeamID); err != nil {
					return err
				}
			}
			if !changesProject {
				return nil
			}
			return authz.AuthorizeREST(ctx, "agent:manage", p.TeamID)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if input.Body.TeamID != "" && input.Body.TeamID != p.TeamID {
			if err := authz.AuthorizeREST(ctx, "agent:manage", input.Body.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		updated := p
		if changesProject {
			if updated, err = store.UpdateProject(ctx, p.ID, input.Body.Name, input.Body.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
			auditTeam(ctx, "project.update", updated.TeamID, "", "project_id", p.ID, "project", updated.Name,
				"old_project", p.Name, "old_team_id", p.TeamID)
		}
		if input.Body.Memory != "" {
			mode, err := domain.ParseMemoryMode(input.Body.Memory)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			if updated, err = store.SetProjectMemory(ctx, p.ID, mode); err != nil {
				return nil, mapDomainErr(err)
			}
			if old := p.Memory.Effective(); old != mode {
				auditTeam(ctx, "project.memory", updated.TeamID, "", "project_id", p.ID, "project", updated.Name,
					"memory", string(mode), "old_memory", string(old))
			}
		}
		return &ProjectOutput{Body: projectToResponse(updated)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-project",
		Method:        http.MethodDelete,
		Path:          "/v1/projects/{id}",
		Summary:       "Delete a project and its memory",
		Description:   "Needs agent:manage on the project's team. Refused with 409 while agents belong to the project.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *ProjectPathInput) (*struct{}, error) {
		p, err := authorizedProject(ctx, store, authz, input.ID, func(ctx context.Context, p *domain.Project) error {
			return authz.AuthorizeREST(ctx, "agent:manage", p.TeamID)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.DeleteProject(ctx, p.ID, callerActor(ctx)); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "project.delete", p.TeamID, "", "project_id", p.ID, "project", p.Name)
		return nil, nil
	})

	docTags := []string{"Documents"}

	huma.Register(api, huma.Operation{
		OperationID: "list-project-memory",
		Method:      http.MethodGet,
		Path:        "/v1/projects/{id}/memory",
		Summary:     "List the shared memory documents of a project",
		Description: "Most recently updated first. Open to the project's agents and to whoever may read the memory of its team.",
		Tags:        docTags,
	}, func(ctx context.Context, input *ProjectPathInput) (*DocumentListOutput, error) {
		p, err := authorizedProject(ctx, store, authz, input.ID, authz.AuthorizeProjectMemoryRead)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		docs, err := store.ListProjectMemory(ctx, p.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &DocumentListOutput{Body: docsToResponse(docs)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-project-memory",
		Method:        http.MethodPost,
		Path:          "/v1/projects/{id}/memory",
		Summary:       "Create a shared memory document for a project",
		Description:   "Open to the project's agents and to agent:manage holders on its team.",
		DefaultStatus: http.StatusCreated,
		Tags:          docTags,
	}, func(ctx context.Context, input *CreateProjectMemoryInput) (*DocumentOutput, error) {
		p, err := authorizedProject(ctx, store, authz, input.ID, authz.AuthorizeProjectMemoryWrite)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseCreateBase("document", input.IfMatch, input.Body.BaseRevision); err != nil {
			return nil, err
		}
		return createSharedMemory(ctx, store, &domain.Document{
			Kind: domain.DocumentKindProjectMemory, ProjectID: p.ID, Title: input.Body.Title, Content: input.Body.Content,
			Load: domain.DocumentLoad(input.Body.Load),
		}, "project_memory.create", p.TeamID)
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-project-memory",
		Method:      http.MethodPut,
		Path:        "/v1/projects/{id}/memory/{doc_id}",
		Summary:     "Update a shared memory document of a project",
		Tags:        docTags,
	}, func(ctx context.Context, input *UpdateProjectMemoryInput) (*DocumentOutput, error) {
		p, err := authorizedProject(ctx, store, authz, input.ID, authz.AuthorizeProjectMemoryWrite)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		doc, err := getSharedMemory(ctx, store, domain.DocumentKindProjectMemory, p.ID, input.DocID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		u, err := input.Body.update(input.IfMatch)
		if err != nil {
			return nil, err
		}
		return updateSharedMemory(ctx, store, doc, p.TeamID, u)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-project-memory",
		Method:        http.MethodDelete,
		Path:          "/v1/projects/{id}/memory/{doc_id}",
		Summary:       "Delete a shared memory document of a project",
		DefaultStatus: http.StatusNoContent,
		Tags:          docTags,
	}, func(ctx context.Context, input *ProjectMemoryPathInput) (*struct{}, error) {
		p, err := authorizedProject(ctx, store, authz, input.ID, authz.AuthorizeProjectMemoryWrite)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		doc, err := getSharedMemory(ctx, store, domain.DocumentKindProjectMemory, p.ID, input.DocID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		base, err := documentBase(input.IfMatch, nil)
		if err != nil {
			return nil, err
		}
		return nil, deleteSharedMemory(ctx, store, doc, p.TeamID, base)
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-org-memory",
		Method:      http.MethodGet,
		Path:        "/v1/org/memory",
		Summary:     "List the organization memory documents",
		Description: "Memory shared by every agent, most recently updated first. Open to every registered agent, unless its primary team has org_memory none, and to memory:read, agent:read or agent:manage holders across all teams.",
		Tags:        docTags,
	}, func(ctx context.Context, _ *struct{}) (*DocumentListOutput, error) {
		if err := authz.AuthorizeOrgMemoryRead(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		docs, err := store.ListOrgMemory(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &DocumentListOutput{Body: docsToResponse(docs)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-org-memory",
		Method:        http.MethodPost,
		Path:          "/v1/org/memory",
		Summary:       "Create an organization memory document",
		Description:   "Needs agent:manage across all teams.",
		DefaultStatus: http.StatusCreated,
		Tags:          docTags,
	}, func(ctx context.Context, input *CreateOrgMemoryInput) (*DocumentOutput, error) {
		if err := authz.AuthorizeOrgMemoryWrite(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseCreateBase("document", input.IfMatch, input.Body.BaseRevision); err != nil {
			return nil, err
		}
		return createSharedMemory(ctx, store, &domain.Document{
			Kind: domain.DocumentKindOrgMemory, Title: input.Body.Title, Content: input.Body.Content,
			Load: domain.DocumentLoad(input.Body.Load),
		}, "org_memory.create", "")
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-org-memory",
		Method:      http.MethodPut,
		Path:        "/v1/org/memory/{doc_id}",
		Summary:     "Update an organization memory document",
		Tags:        docTags,
	}, func(ctx context.Context, input *UpdateOrgMemoryInput) (*DocumentOutput, error) {
		if err := authz.AuthorizeOrgMemoryWrite(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		doc, err := getSharedMemory(ctx, store, domain.DocumentKindOrgMemory, "", input.DocID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		u, err := input.Body.update(input.IfMatch)
		if err != nil {
			return nil, err
		}
		return updateSharedMemory(ctx, store, doc, "", u)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-org-memory",
		Method:        http.MethodDelete,
		Path:          "/v1/org/memory/{doc_id}",
		Summary:       "Delete an organization memory document",
		DefaultStatus: http.StatusNoContent,
		Tags:          docTags,
	}, func(ctx context.Context, input *OrgMemoryPathInput) (*struct{}, error) {
		if err := authz.AuthorizeOrgMemoryWrite(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		doc, err := getSharedMemory(ctx, store, domain.DocumentKindOrgMemory, "", input.DocID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		base, err := documentBase(input.IfMatch, nil)
		if err != nil {
			return nil, err
		}
		return nil, deleteSharedMemory(ctx, store, doc, "", base)
	})
}
