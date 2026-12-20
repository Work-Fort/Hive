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

// RevisionSummary is a document revision without its content. Exported because
// Huma drops the fields of an embedded unexported struct.
type RevisionSummary struct {
	DocumentID string    `json:"DocumentID" doc:"Document ID"`
	Number     int       `json:"Number" doc:"Version number, counting from 1 for each document"`
	Kind       string    `json:"Kind" doc:"Document kind: role, memory, team_memory, org_memory or project_memory"`
	OwnerID    string    `json:"OwnerID,omitempty" doc:"Owning role, agent, team or project ID, depending on Kind; absent for org_memory"`
	Title      string    `json:"Title" doc:"Document title in this version"`
	Load       string    `json:"Load" doc:"Document load in this version" enum:"always,reference"`
	Action     string    `json:"Action" doc:"What produced the version: create, update, delete (holds the last title and content), restore, import (directly into the database) or baseline (the content when Hive started to keep versions)" enum:"create,update,delete,restore,import,baseline"`
	Actor      string    `json:"Actor" doc:"Who made the change: the caller's name, system (Hive itself), import, or unknown"`
	CreatedAt  time.Time `json:"CreatedAt" doc:"When the change was made"`
}

type revisionResponse struct {
	RevisionSummary
	Content string `json:"Content" doc:"Markdown content in this version"`
}

type revisionListResponse struct {
	Revisions  []RevisionSummary `json:"Revisions" doc:"Versions, newest first, without content"`
	NextBefore int               `json:"NextBefore,omitempty" doc:"Pass as before to get the next page; absent on the last page"`
}

type RevisionOutput struct {
	Body revisionResponse
}

type RevisionListOutput struct {
	Body revisionListResponse
}

type ListRevisionsInput struct {
	ID     string `path:"id" doc:"Document ID"`
	Before int    `query:"before" minimum:"1" doc:"Only versions with a lower number"`
	Limit  int    `query:"limit" default:"50" minimum:"1" maximum:"200" doc:"Maximum number of versions"`
}

type RevisionPathInput struct {
	ID     string `path:"id" doc:"Document ID"`
	Number int    `path:"number" minimum:"1" doc:"Version number"`
}

func revisionToSummary(r *domain.DocumentRevision) RevisionSummary {
	return RevisionSummary{
		DocumentID: r.DocumentID, Number: r.Number, Kind: string(r.Kind), OwnerID: r.OwnerID, Title: r.Title,
		Load: string(r.Load), Action: string(r.Action), Actor: r.Actor, CreatedAt: r.CreatedAt,
	}
}

// documentOwnerExists reports whether the owner of doc still exists.
// Organization memory has none, so nothing can be missing.
func documentOwnerExists(ctx context.Context, store domain.Store, doc *domain.Document) (bool, error) {
	var err error
	switch doc.Kind {
	case domain.DocumentKindRole:
		_, err = store.GetRole(ctx, doc.RoleID)
	case domain.DocumentKindMemory:
		_, err = store.GetAgent(ctx, doc.AgentID)
	case domain.DocumentKindTeamMemory:
		_, err = store.GetTeam(ctx, doc.TeamID)
	case domain.DocumentKindProjectMemory:
		_, err = store.GetProject(ctx, doc.ProjectID)
	}
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// authorizeRevisions allows reading the revisions of document id to whoever
// may read the document or, once it is deleted, could read it if it still
// existed. When its owner is gone as well, that takes policy:admin. An unknown
// document and one the caller may not read both give the same ErrNotFound.
func authorizeRevisions(ctx context.Context, store domain.Store, authz *AuthzService, id string) error {
	notFound := fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
	last, err := store.ListDocumentRevisions(ctx, id, 0, 1)
	if err != nil {
		return err
	}
	if len(last) == 0 {
		return notFound
	}
	doc := last[0].Document()
	exists, err := documentOwnerExists(ctx, store, doc)
	if err != nil {
		return err
	}
	if exists {
		err = authorizeDocument(ctx, store, authz, doc, false)
	} else {
		err = authz.AuthorizeREST(ctx, "policy:admin", "")
	}
	if errors.Is(err, domain.ErrPermissionDenied) || errors.Is(err, domain.ErrNotFound) {
		return notFound
	}
	return err
}

func registerRevisionRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	const access = "Needs the permission to read the document, also after its deletion; when its owner is deleted too, policy:admin. Answers 404 for an unknown document and for one the caller may not read."

	huma.Register(api, huma.Operation{
		OperationID: "list-document-revisions",
		Method:      http.MethodGet,
		Path:        "/v1/documents/{id}/revisions",
		Summary:     "List the versions of a document",
		Description: "Newest first, without content. " + access,
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *ListRevisionsInput) (*RevisionListOutput, error) {
		if err := authorizeRevisions(ctx, store, authz, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		// One more than asked for tells whether there is another page.
		revs, err := store.ListDocumentRevisions(ctx, input.ID, input.Before, input.Limit+1)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &RevisionListOutput{Body: revisionListResponse{Revisions: []RevisionSummary{}}}
		if len(revs) > input.Limit {
			revs = revs[:input.Limit]
			out.Body.NextBefore = revs[len(revs)-1].Number
		}
		for _, r := range revs {
			out.Body.Revisions = append(out.Body.Revisions, revisionToSummary(r))
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-document-revision",
		Method:      http.MethodGet,
		Path:        "/v1/documents/{id}/revisions/{number}",
		Summary:     "Get one version of a document, with its content",
		Description: access,
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *RevisionPathInput) (*RevisionOutput, error) {
		if err := authorizeRevisions(ctx, store, authz, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		r, err := store.GetDocumentRevision(ctx, input.ID, input.Number)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &RevisionOutput{Body: revisionResponse{RevisionSummary: revisionToSummary(r), Content: r.Content}}, nil
	})
}
