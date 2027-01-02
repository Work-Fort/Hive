// SPDX-License-Identifier: Apache-2.0
package daemon

// Support for memory reviews ("nap time"): a reviewer at one level lists the
// memory of that level together with the levels below it, and marks the
// documents it keeps with who gave the rule and where a promoted rule came
// from.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/internal/domain"
)

type memorySourceBody struct {
	DocumentID string `json:"document_id" minLength:"1" doc:"ID of the lower-level memory document"`
	Level      string `json:"level" enum:"agent,team,project" doc:"Memory level the source was at"`
	OwnerID    string `json:"owner_id" minLength:"1" doc:"Agent, team or project that held the source"`
}

func memorySourcesToBody(srcs []domain.MemorySource) []memorySourceBody {
	if len(srcs) == 0 {
		return nil
	}
	out := make([]memorySourceBody, len(srcs))
	for i, s := range srcs {
		out[i] = memorySourceBody{DocumentID: s.DocumentID, Level: s.Level, OwnerID: s.OwnerID}
	}
	return out
}

func memorySourcesFromBody(srcs []memorySourceBody) []domain.MemorySource {
	out := make([]domain.MemorySource, len(srcs))
	for i, s := range srcs {
		out[i] = domain.MemorySource{DocumentID: s.DocumentID, Level: s.Level, OwnerID: s.OwnerID}
	}
	return out
}

// --- review listing ---

type ReviewMemoryInput struct {
	Level   string `query:"level" required:"true" enum:"org,project,team,agent" doc:"Level of the reviewer"`
	Owner   string `query:"owner" doc:"Team, project or agent (ID or name) under review; required except for level org"`
	Content bool   `query:"content" doc:"Include each document's content"`
}

type memoryReviewDocument struct {
	ID           string             `json:"id" doc:"Document ID"`
	Title        string             `json:"title" doc:"Document title"`
	Level        string             `json:"level" enum:"org,project,team,agent" doc:"Memory level of the document"`
	OwnerID      string             `json:"owner_id" doc:"Owning team, project or agent ID; empty for organization memory"`
	OwnerName    string             `json:"owner_name" doc:"Name of the owner; empty for organization memory"`
	Load         string             `json:"load" enum:"always,reference,scaffold" doc:"When agents get the document"`
	GivenBy      string             `json:"given_by,omitempty" doc:"Person who gave the rule; never delete it on the reviewer's own judgment"`
	PromotedFrom []memorySourceBody `json:"promoted_from,omitempty" doc:"Lower-level documents this promoted rule was made from"`
	AuthorID     string             `json:"author_id,omitempty" doc:"Creator (shared memory only)"`
	UpdatedBy    string             `json:"updated_by,omitempty" doc:"Last editor (shared memory only)"`
	UpdatedAt    time.Time          `json:"updated_at" doc:"Last update timestamp"`
	Content      string             `json:"content,omitempty" doc:"Markdown content, when content=true"`
}

type memoryReviewBody struct {
	Level     string                 `json:"level" doc:"Level of the reviewer"`
	OwnerID   string                 `json:"owner_id" doc:"Team, project or agent under review; empty for org"`
	OwnerName string                 `json:"owner_name" doc:"Its name; empty for org"`
	Documents []memoryReviewDocument `json:"documents" doc:"The level's own memory first, then the levels below it, each by owner name and title"`
	// Unreadable counts documents in scope the caller may not read.
	Unreadable int `json:"unreadable" doc:"Documents in scope left out because the caller may not read them"`
}

type ReviewMemoryOutput struct {
	Body memoryReviewBody
}

// reviewSlice is the memory of one kind in a review, held by owners (nil for
// every owner of the kind).
type reviewSlice struct {
	kind   domain.DocumentKind
	owners []string
}

// reviewScope resolves the slices of memory a reviewer at level sees, with
// the owner under review and the names of every owner involved. It checks the
// caller may read the memory of the level itself.
func reviewScope(ctx context.Context, store domain.Store, authz *AuthzService, level, ref string) (
	ownerID, ownerName string, slicesOut []reviewSlice, names map[string]string, err error) {
	names = map[string]string{}
	switch level {
	case memoryLevelOrg:
		if err = authz.AuthorizeOrgMemoryRead(ctx); err != nil {
			return
		}
		teams, e := store.ListTeams(ctx)
		if e != nil {
			return "", "", nil, nil, e
		}
		for _, t := range teams {
			names[t.ID] = t.Name
		}
		projects, e := store.ListProjects(ctx, "")
		if e != nil {
			return "", "", nil, nil, e
		}
		for _, p := range projects {
			names[p.ID] = p.Name
		}
		slicesOut = []reviewSlice{
			{kind: domain.DocumentKindOrgMemory},
			{kind: domain.DocumentKindProjectMemory},
			{kind: domain.DocumentKindTeamMemory},
		}
		return
	case memoryLevelProject:
		p, e := authorizedProject(ctx, store, authz, ref, authz.AuthorizeProjectMemoryRead)
		if e != nil {
			return "", "", nil, nil, e
		}
		agents, e := store.ListAgents(ctx, "")
		if e != nil {
			return "", "", nil, nil, e
		}
		ids := []string{}
		for _, a := range agents {
			if a.Project == p.Name {
				ids = append(ids, a.ID)
				names[a.ID] = a.Name
			}
		}
		names[p.ID] = p.Name
		return p.ID, p.Name, []reviewSlice{
			{kind: domain.DocumentKindProjectMemory, owners: []string{p.ID}},
			{kind: domain.DocumentKindMemory, owners: ids},
		}, names, nil
	case memoryLevelTeam:
		id, ok, e := resolveMemoryOwner(ctx, store, memoryLevelTeam, ref)
		if e == nil && !ok {
			e = fmt.Errorf("%w: team %q", domain.ErrNotFound, ref)
		}
		if e != nil {
			return "", "", nil, nil, e
		}
		if err = authz.AuthorizeTeamMemoryRead(ctx, id); err != nil {
			return
		}
		t, e := store.GetTeam(ctx, id)
		if e != nil {
			return "", "", nil, nil, e
		}
		agents, e := store.ListAgents(ctx, id)
		if e != nil {
			return "", "", nil, nil, e
		}
		ids := []string{}
		for _, a := range agents {
			ids = append(ids, a.ID)
			names[a.ID] = a.Name
		}
		names[t.ID] = t.Name
		return t.ID, t.Name, []reviewSlice{
			{kind: domain.DocumentKindTeamMemory, owners: []string{t.ID}},
			{kind: domain.DocumentKindMemory, owners: ids},
		}, names, nil
	case memoryLevelAgent:
		id, ok, e := resolveMemoryOwner(ctx, store, memoryLevelAgent, ref)
		if e == nil && !ok {
			e = fmt.Errorf("%w: agent %q", domain.ErrNotFound, ref)
		}
		if e != nil {
			return "", "", nil, nil, e
		}
		if err = authorizeDocument(ctx, store, authz, &domain.Document{Kind: domain.DocumentKindMemory, AgentID: id}, false); err != nil {
			return
		}
		a, e := store.GetAgent(ctx, id)
		if e != nil {
			return "", "", nil, nil, e
		}
		names[a.ID] = a.Name
		return a.ID, a.Name, []reviewSlice{{kind: domain.DocumentKindMemory, owners: []string{a.ID}}}, names, nil
	}
	return "", "", nil, nil, fmt.Errorf("%w: unknown level %q", domain.ErrInvalidMemoryMarks, level)
}

// reviewMemory lists the memory a reviewer at level sees.
func reviewMemory(ctx context.Context, store domain.Store, authz *AuthzService, level, ref string, content bool) (*memoryReviewBody, error) {
	if level != memoryLevelOrg && ref == "" {
		return nil, huma.Error422UnprocessableEntity("owner is required except for level org")
	}
	if level == memoryLevelOrg && ref != "" {
		return nil, huma.Error422UnprocessableEntity("owner cannot be combined with level org")
	}
	ownerID, ownerName, scope, names, err := reviewScope(ctx, store, authz, level, ref)
	if err != nil {
		return nil, err
	}
	out := &memoryReviewBody{Level: level, OwnerID: ownerID, OwnerName: ownerName, Documents: []memoryReviewDocument{}}
	// Reading is decided per owner, not per document.
	readable := map[string]bool{}
	for i, sl := range scope {
		docs, err := store.ListMemoryOf(ctx, sl.kind, sl.owners)
		if err != nil {
			return nil, err
		}
		var part []memoryReviewDocument
		for _, d := range docs {
			owner := memoryOwnerID(d)
			key := string(d.Kind) + "/" + owner
			ok, seen := readable[key]
			if !seen {
				err := authorizeDocument(ctx, store, authz, d, false)
				if err != nil && !errors.Is(err, domain.ErrPermissionDenied) && !errors.Is(err, domain.ErrNotFound) {
					return nil, err
				}
				ok = err == nil
				readable[key] = ok
			}
			if !ok {
				out.Unreadable++
				continue
			}
			rd := memoryReviewDocument{
				ID: d.ID, Title: d.Title, Level: memoryKindLevel(d.Kind), OwnerID: owner, OwnerName: names[owner],
				Load: string(documentLoad(d)), GivenBy: d.GivenBy, PromotedFrom: memorySourcesToBody(d.PromotedFrom),
				AuthorID: d.AuthorID, UpdatedBy: d.UpdatedBy, UpdatedAt: d.UpdatedAt.UTC(),
			}
			if content {
				rd.Content = d.Content
			}
			part = append(part, rd)
		}
		// The level's own memory (first slice) stays by title; the levels
		// below are grouped by owner name.
		if i > 0 {
			slices.SortStableFunc(part, func(a, b memoryReviewDocument) int {
				return cmp.Or(cmp.Compare(a.OwnerName, b.OwnerName), cmp.Compare(a.OwnerID, b.OwnerID))
			})
		}
		out.Documents = append(out.Documents, part...)
	}
	return out, nil
}

// --- marks ---

type memoryMarksBody struct {
	GivenBy      *string             `json:"given_by,omitempty" maxLength:"200" doc:"Person who gave the rule the document holds; empty string clears it; omit to keep it"`
	PromotedFrom *[]memorySourceBody `json:"promoted_from,omitempty" maxItems:"100" doc:"Lower-level documents a promoted rule was made from; replaces the list (empty clears it); omit to keep it"`
}

type SetMemoryMarksInput struct {
	ID      string `path:"id" doc:"Memory document ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
	Body    memoryMarksBody
}

// setMemoryMarks changes the marks of an authorized memory document.
func setMemoryMarks(ctx context.Context, store domain.Store, authz *AuthzService, id, ifMatch string, body memoryMarksBody) (*domain.Document, error) {
	doc, err := findDocument(ctx, store, authz, id, true)
	if err != nil {
		return nil, err
	}
	if !doc.Kind.IsMemory() {
		return nil, fmt.Errorf("%w: document %q is not a memory document", domain.ErrNotFound, id)
	}
	if err := authorizeDocument(ctx, store, authz, doc, true); err != nil {
		return nil, err
	}
	base, err := documentBase(ifMatch, nil)
	if err != nil {
		return nil, err
	}
	m := domain.DocumentMarks{GivenBy: body.GivenBy, BaseRevision: base}
	if body.PromotedFrom != nil {
		srcs := memorySourcesFromBody(*body.PromotedFrom)
		m.PromotedFrom = &srcs
	}
	updated, err := store.SetDocumentMarks(ctx, id, m, callerActor(ctx))
	if err != nil {
		return nil, err
	}
	auditTeam(ctx, string(doc.Kind)+".marks", cmp.Or(doc.TeamID, documentTeam(ctx, store, doc)), "",
		"document_id", doc.ID, "given_by", updated.GivenBy, "promoted_from", len(updated.PromotedFrom))
	return updated, nil
}

func registerMemoryReviewRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "review-memory",
		Method:      http.MethodGet,
		Path:        "/v1/memory/review",
		Summary:     "List the memory a reviewer at one level sees",
		Description: "For memory reviews: the memory of a level together with the levels below it. " +
			"org: organization memory, then every project's and team's memory. " +
			"project: the project's memory, then the memory of the agents working on it. " +
			"team: the team's memory, then the memory of the agents whose primary team it is. " +
			"agent: the agent's own memory. Needs read access to the level's own memory; documents below " +
			"that the caller may not read are left out and counted in unreadable. Each document carries " +
			"its review marks (given_by, promoted_from).",
		Tags: []string{"Documents"},
	}, func(ctx context.Context, input *ReviewMemoryInput) (*ReviewMemoryOutput, error) {
		body, err := reviewMemory(ctx, store, authz, input.Level, input.Owner, input.Content)
		if err != nil {
			var se huma.StatusError
			if errors.As(err, &se) {
				return nil, err
			}
			return nil, mapDomainErr(err)
		}
		return &ReviewMemoryOutput{Body: *body}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "set-memory-marks",
		Method:      http.MethodPatch,
		Path:        "/v1/memory/{id}/marks",
		Summary:     "Set the review marks of a memory document",
		Description: "given_by names the person who gave the rule the document holds: memory reviews never delete " +
			"such a rule on their own judgment. promoted_from records the lower-level documents a promoted rule " +
			"was made from, so later reviews do not move it back down. Omitted marks are kept. Needs write access " +
			"to the document; a change is recorded as a new version, so a restore brings the marks back.",
		Tags: []string{"Documents"},
	}, func(ctx context.Context, input *SetMemoryMarksInput) (*DocumentOutput, error) {
		doc, err := setMemoryMarks(ctx, store, authz, input.ID, input.IfMatch, input.Body)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return documentOutput(doc), nil
	})
}

// --- MCP ---

func makeReviewMemory(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "memory:read", ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		level, err := request.RequireString("level")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: level"), nil
		}
		if _, ok := memoryLevelKinds[level]; !ok {
			return mcp.NewToolResultError(fmt.Sprintf("invalid level %q: must be one of: org, project, team, agent", level)), nil
		}
		owner := request.GetString("owner", "")
		if owner == "" && level != memoryLevelOrg {
			// Default to the caller's own project, team or agent.
			owner = map[string]string{memoryLevelProject: agent.Project, memoryLevelTeam: agent.TeamID, memoryLevelAgent: agent.ID}[level]
			if owner == "" {
				return mcp.NewToolResultError(fmt.Sprintf("you belong to no %s: pass owner", level)), nil
			}
		}
		body, err := reviewMemory(ctx, deps.Store, deps.Authz, level, owner, request.GetBool("content", false))
		if err != nil {
			return errResult("review memory failed", err), nil
		}
		return jsonResult(body)
	}
}

func makeMarkMemory(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "memory:write", ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		id, err := request.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: id"), nil
		}
		var body memoryMarksBody
		args := request.GetArguments()
		if v, ok := args["given_by"]; ok {
			s, ok := v.(string)
			if !ok {
				return mcp.NewToolResultError("given_by must be a string"), nil
			}
			body.GivenBy = &s
		}
		if v, ok := args["promoted_from"]; ok {
			raw, err := json.Marshal(v)
			if err != nil {
				return mcp.NewToolResultError("invalid promoted_from"), nil
			}
			srcs := []memorySourceBody{}
			if err := json.Unmarshal(raw, &srcs); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("invalid promoted_from: %v", err)), nil
			}
			body.PromotedFrom = &srcs
		}
		if body.GivenBy == nil && body.PromotedFrom == nil {
			return mcp.NewToolResultError("nothing to change: pass given_by or promoted_from"), nil
		}
		doc, err := setMemoryMarks(ctx, deps.Store, deps.Authz, id, "", body)
		if err != nil {
			return errResult("mark memory failed", err), nil
		}
		return jsonResult(docToResponse(doc))
	}
}
