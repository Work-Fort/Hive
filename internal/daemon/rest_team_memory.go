// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/validate"
)

type teamMemoryBody struct {
	Title   string `json:"title" doc:"Document title" minLength:"1"`
	Content string `json:"content" doc:"Markdown content"`
	Load    string `json:"load,omitempty" enum:"always,reference,scaffold" doc:"When agents get the document: always (in every provisioning response, the default) reference (left out of provisioning, only counted; fetched on demand, such as through memory search) or scaffold (worked examples and procedures: reference for frontier models, loaded at start for standard and basic ones within their memory budget). Omit on update to keep the current load."`
	// BaseRevision is nil when omitted; 0 is not.
	BaseRevision *int `json:"base_revision,omitempty" doc:"Updates only: revision the change is based on, with the same meaning as If-Match; 409 when it is not current, 400 when the two differ or on create"`
}

func (b teamMemoryBody) validate(prefix *huma.PathBuffer) []error {
	if b.Content == "" {
		return nil
	}
	if err := validate.Markdown(b.Content); err != nil {
		return []error{&huma.ErrorDetail{Location: prefix.With("body.content"), Message: err.Error(), Value: b.Content}}
	}
	return nil
}

type CreateTeamMemoryInput struct {
	ID      string `path:"id" doc:"Team ID"`
	IfMatch string `header:"If-Match" doc:"Refused with 400: a new document has no revision"`
	Body    teamMemoryBody
}

// Resolve validates markdown content before the handler runs.
func (i *CreateTeamMemoryInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.validate(prefix)
}

type UpdateTeamMemoryInput struct {
	ID      string `path:"id" doc:"Team ID"`
	DocID   string `path:"doc_id" doc:"Document ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
	Body    teamMemoryBody
}

// Resolve validates markdown content before the handler runs.
func (i *UpdateTeamMemoryInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.validate(prefix)
}

type TeamMemoryPathInput struct {
	ID      string `path:"id" doc:"Team ID"`
	DocID   string `path:"doc_id" doc:"Document ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
}

// updateTeamMemory changes an authorized team memory document, recording the
// caller as its last editor.
func updateTeamMemory(ctx context.Context, store domain.Store, teamID, docID string, u domain.DocumentUpdate) (*DocumentOutput, error) {
	if _, err := domain.ParseDocumentLoad(string(u.Load)); err != nil {
		return nil, mapDomainErr(err)
	}
	updated, err := store.UpdateTeamMemory(ctx, teamID, docID, u, callerActor(ctx))
	if err != nil {
		return nil, mapDomainErr(err)
	}
	auditTeam(ctx, "team.memory.update", teamID, "", "document_id", docID)
	return documentOutput(updated), nil
}

// documentUpdate is the store update for a request body; an empty load keeps
// the current load.
func documentUpdate(title, content, load string, base *int) domain.DocumentUpdate {
	return domain.DocumentUpdate{Title: title, Content: content, Load: domain.DocumentLoad(load), BaseRevision: base}
}

// update is the store update for an authorized request with b and If-Match.
func (b teamMemoryBody) update(ifMatch string) (domain.DocumentUpdate, error) {
	base, err := documentBase(ifMatch, b.BaseRevision)
	return documentUpdate(b.Title, b.Content, b.Load, base), err
}

// deleteTeamMemory deletes an authorized team memory document.
func deleteTeamMemory(ctx context.Context, store domain.Store, teamID, docID string, base *int) error {
	doc, err := store.GetDocument(ctx, docID)
	if err == nil && doc.TeamID != teamID {
		err = fmt.Errorf("%w: document %q", domain.ErrNotFound, docID)
	}
	if err == nil {
		err = store.DeleteDocument(ctx, docID, base, callerActor(ctx))
	}
	if err != nil {
		return mapDomainErr(err)
	}
	auditTeam(ctx, "team.memory.delete", teamID, "", "document_id", docID)
	return nil
}

func registerTeamMemoryRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Documents"}

	huma.Register(api, huma.Operation{
		OperationID: "list-team-memory",
		Method:      http.MethodGet,
		Path:        "/v1/teams/{id}/memory",
		Summary:     "List the shared memory documents of a team",
		Description: "Most recently updated first. Open to members of the team and to team:read or team:manage holders.",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*DocumentListOutput, error) {
		if err := authz.AuthorizeTeamMemoryRead(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := store.GetTeam(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		docs, err := store.ListTeamMemory(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]documentResponse, len(docs))
		for i, d := range docs {
			resp[i] = docToResponse(d)
		}
		return &DocumentListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-team-memory",
		Method:        http.MethodPost,
		Path:          "/v1/teams/{id}/memory",
		Summary:       "Create a shared memory document for a team",
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *CreateTeamMemoryInput) (*DocumentOutput, error) {
		if err := authz.AuthorizeTeamMemoryWrite(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseCreateBase("document", input.IfMatch, input.Body.BaseRevision); err != nil {
			return nil, err
		}
		caller := callerName(ctx)
		doc := &domain.Document{
			ID: NewID("doc"), Kind: domain.DocumentKindTeamMemory, TeamID: input.ID,
			Title: input.Body.Title, Content: input.Body.Content, AuthorID: caller, UpdatedBy: caller,
			Load: domain.DocumentLoad(input.Body.Load),
		}
		if err := store.CreateDocument(ctx, doc, callerActor(ctx)); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "team.memory.create", input.ID, "", "document_id", doc.ID)
		return documentOutput(doc), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-team-memory",
		Method:      http.MethodPut,
		Path:        "/v1/teams/{id}/memory/{doc_id}",
		Summary:     "Update a shared memory document of a team",
		Tags:        tags,
	}, func(ctx context.Context, input *UpdateTeamMemoryInput) (*DocumentOutput, error) {
		if err := authz.AuthorizeTeamMemoryWrite(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		u, err := input.Body.update(input.IfMatch)
		if err != nil {
			return nil, err
		}
		return updateTeamMemory(ctx, store, input.ID, input.DocID, u)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-team-memory",
		Method:        http.MethodDelete,
		Path:          "/v1/teams/{id}/memory/{doc_id}",
		Summary:       "Delete a shared memory document of a team",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *TeamMemoryPathInput) (*struct{}, error) {
		if err := authz.AuthorizeTeamMemoryWrite(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		base, err := documentBase(input.IfMatch, nil)
		if err != nil {
			return nil, err
		}
		return nil, deleteTeamMemory(ctx, store, input.ID, input.DocID, base)
	})
}
