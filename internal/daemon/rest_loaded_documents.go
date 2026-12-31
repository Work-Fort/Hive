// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// LoadedDocumentResponse is one document version provisioning served to an agent.
type LoadedDocumentResponse struct {
	DocumentID string `json:"DocumentID" doc:"Document ID"`
	Number     int    `json:"Number" doc:"Version number the agent was served"`
	Kind       string `json:"Kind,omitempty" doc:"Document kind: role, memory, team_memory, org_memory or project_memory"`
	Title      string `json:"Title,omitempty" doc:"Title of that version; empty when it was purged"`
	HasContent bool   `json:"HasContent" doc:"False when the title and content of this version were purged, so it can no longer be read or restored"`
}

type loadedDocumentsResponse struct {
	AgentID    string                   `json:"AgentID" doc:"Agent ID"`
	At         time.Time                `json:"At" doc:"The time asked for"`
	RecordedAt time.Time                `json:"RecordedAt" doc:"When this set was first served; it held until the next one was recorded"`
	Documents  []LoadedDocumentResponse `json:"Documents" doc:"Document versions served, those the caller may read"`
	Hidden     int                      `json:"Hidden" doc:"Number of served versions left out because the caller may not read their documents; never counts organization memory"`
}

type LoadedDocumentsOutput struct {
	Body loadedDocumentsResponse
}

type LoadedDocumentsInput struct {
	ID string    `path:"id" doc:"Agent ID"`
	At time.Time `query:"at" doc:"RFC 3339 time; the newest set recorded at or before it. Default: now"`
}

func registerLoadedDocumentsRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "get-agent-loaded-documents",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/loaded-documents",
		Summary:     "Get the document versions an agent had loaded at a time",
		Description: "Provisioning records which versions of which documents it served to an agent, when that set changes. " +
			"This returns the set that held at the given time, with titles. A version that was purged has no title or content (HasContent is false). " +
			"Documents the caller may not read are left out and counted in Hidden, except organization memory and versions of an unknown kind, which are left out without a count. Needs the permissions to read the agent's provisioning.",
		Tags: []string{"Agents"},
	}, func(ctx context.Context, input *LoadedDocumentsInput) (*LoadedDocumentsOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "role:read", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "memory:read", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if id, ok := auth.IdentityFromContext(ctx); ok && id.AgentID() != agent.ID {
			if err := authz.AuthorizeREST(ctx, "agent:manage", agent.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		at := input.At
		if at.IsZero() {
			at = time.Now().UTC()
		}
		set, err := store.GetLoadedDocuments(ctx, agent.ID, at)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := loadedDocumentsResponse{AgentID: agent.ID, At: at.UTC(), RecordedAt: set.RecordedAt, Documents: []LoadedDocumentResponse{}}
		// Left out without a count, as the number says something too. Once a
		// version is gone its kind isn't known: it may have been one.
		readsOrgMemory := authz.AuthorizeOrgMemoryRead(ctx) == nil
		for _, d := range set.Documents {
			if !readsOrgMemory && (d.Gone || d.Kind == "" || d.Kind == domain.DocumentKindOrgMemory) {
				continue
			}
			if !d.Gone {
				doc := (&domain.DocumentRevision{DocumentID: d.DocumentID, Kind: d.Kind, OwnerID: d.OwnerID}).Document()
				if !mayReadLoaded(ctx, store, authz, doc) {
					out.Hidden++
					continue
				}
			}
			out.Documents = append(out.Documents, LoadedDocumentResponse{
				DocumentID: d.DocumentID, Number: d.Number, Kind: string(d.Kind),
				Title: d.Title, HasContent: !d.Purged && !d.Gone,
			})
		}
		return &LoadedDocumentsOutput{Body: out}, nil
	})
}

// mayReadLoaded reports whether the caller may read doc, or once its owner is
// gone, holds policy:manage or policy:admin, as for reading its revisions.
func mayReadLoaded(ctx context.Context, store domain.Store, authz *AuthzService, doc *domain.Document) bool {
	exists, err := documentOwnerExists(ctx, store, doc)
	if err != nil {
		return false
	}
	if exists {
		err = authorizeDocument(ctx, store, authz, doc, false)
	} else {
		err = authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin")
	}
	return err == nil
}
