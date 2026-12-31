// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// DeletedDocument is a deleted document, as its last version says.
type DeletedDocument struct {
	DocumentID  string    `json:"DocumentID" doc:"Document ID; restore any version of it under this ID"`
	Kind        string    `json:"Kind" doc:"Document kind: role, memory, team_memory, org_memory or project_memory"`
	OwnerID     string    `json:"OwnerID,omitempty" doc:"Owning role, agent, team or project ID, depending on Kind; absent for org_memory"`
	OwnerExists bool      `json:"OwnerExists" doc:"False when the owner is gone too: the document cannot be restored"`
	Title       string    `json:"Title" doc:"Title at the deletion; empty when purged"`
	Load        string    `json:"Load" doc:"Document load at the deletion" enum:"always,reference"`
	Number      int       `json:"Number" doc:"Number of the deleting version"`
	DeletedAt   time.Time `json:"DeletedAt" doc:"When the document was deleted"`
	DeletedBy   string    `json:"DeletedBy" doc:"Who deleted it"`
	Purged      bool      `json:"Purged,omitempty" doc:"True when the deleting version was purged, so its title is gone"`
}

type deletedListResponse struct {
	Documents  []DeletedDocument `json:"Documents" doc:"Deleted documents, newest deletion first"`
	NextCursor int               `json:"NextCursor,omitempty" doc:"Pass as cursor to get the next page; absent on the last page"`
}

type ListDeletedInput struct {
	Level  string `query:"level" enum:"org,team,project,agent,role," doc:"Only documents of this level"`
	Owner  string `query:"owner" doc:"Only documents of this team, project, agent or role ID"`
	Cursor int    `query:"cursor" minimum:"0" doc:"NextCursor of the previous page"`
	Limit  int    `query:"limit" default:"50" minimum:"1" maximum:"200" doc:"Maximum number of documents"`
}

type ListDeletedOutput struct{ Body deletedListResponse }

var levelKinds = map[string]domain.DocumentKind{
	"org": domain.DocumentKindOrgMemory, "team": domain.DocumentKindTeamMemory, "project": domain.DocumentKindProjectMemory,
	"agent": domain.DocumentKindMemory, "role": domain.DocumentKindRole,
}

// maxDeletedScan bounds the rows read for one page, so that a caller who may
// read few of many deleted documents still gets an answer.
const maxDeletedScan = 2000

func registerDeletedDocumentRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-deleted-documents",
		Method:      http.MethodGet,
		Path:        "/v1/documents/deleted",
		Summary:     "List deleted documents",
		Description: "Documents whose last version is their deletion, newest first, without content. Lists only what the caller could read while the document existed " +
			"(the rules of GET /v1/documents/{id}/revisions): documents whose owner is gone need policy:manage or policy:admin. Restore one with POST /v1/documents/{id}/revisions/{number}/restore. " +
			"A page may hold fewer documents than limit and still have a NextCursor.",
		Tags: []string{"Documents"},
	}, func(ctx context.Context, input *ListDeletedInput) (*ListDeletedOutput, error) {
		kind := levelKinds[input.Level]
		out := &ListDeletedOutput{Body: deletedListResponse{Documents: []DeletedDocument{}}}
		type verdict struct{ owner, readable bool }
		seen := map[string]verdict{}
		offset, scanned := input.Cursor, 0
		const batch = 200
		for scanned < maxDeletedScan {
			revs, err := store.ListDeletedDocuments(ctx, kind, input.Owner, offset, batch)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			for i, r := range revs {
				key := string(r.Kind) + "/" + r.OwnerID
				v, ok := seen[key]
				if !ok {
					doc := r.Document()
					exists, err := documentOwnerExists(ctx, store, doc)
					if err != nil {
						return nil, mapDomainErr(err)
					}
					if exists {
						err = authorizeDocument(ctx, store, authz, doc, false)
					} else {
						err = authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin")
					}
					if err != nil && !errors.Is(err, domain.ErrPermissionDenied) && !errors.Is(err, domain.ErrNotFound) {
						return nil, mapDomainErr(err)
					}
					v = verdict{owner: exists, readable: err == nil}
					seen[key] = v
				}
				if !v.readable {
					continue
				}
				if len(out.Body.Documents) == input.Limit {
					out.Body.NextCursor = offset + i
					return out, nil
				}
				out.Body.Documents = append(out.Body.Documents, DeletedDocument{
					DocumentID: r.DocumentID, Kind: string(r.Kind), OwnerID: r.OwnerID, OwnerExists: v.owner, Title: r.Title,
					Load: string(r.Load), Number: r.Number, DeletedAt: r.CreatedAt, DeletedBy: r.Actor, Purged: r.Purged(),
				})
			}
			offset += len(revs)
			scanned += len(revs)
			if len(revs) < batch {
				return out, nil
			}
		}
		out.Body.NextCursor = offset
		return out, nil
	})
}
