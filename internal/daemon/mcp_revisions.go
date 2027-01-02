// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/internal/domain"
)

// revisionDocument checks that id is a memory document the agent may see the
// versions of: its own agent memory or shared memory, never a role document,
// with the REST checks of authorizeRevisions. Others are not found.
func revisionDocument(ctx context.Context, deps MCPDeps, agent *domain.Agent, id string) (*domain.Document, *mcp.CallToolResult) {
	notFound := mcp.NewToolResultError(fmt.Sprintf("memory document %q not found", id))
	last, err := deps.Store.ListDocumentRevisions(ctx, id, 0, 1)
	if err != nil {
		return nil, errResult("list versions failed", err)
	}
	if len(last) == 0 {
		return nil, notFound
	}
	doc := last[0].Document()
	if doc.Kind == domain.DocumentKindRole || (doc.Kind == domain.DocumentKindMemory && doc.AgentID != agent.ID) {
		return nil, notFound
	}
	if err := authorizeRevisions(ctx, deps.Store, deps.Authz, id); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, notFound
		}
		return nil, errResult("authorize versions failed", err)
	}
	return doc, nil
}

func makeListMemoryRevisions(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "memory:read", ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		id, err := request.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: id"), nil
		}
		if _, errRes := revisionDocument(ctx, deps, agent, id); errRes != nil {
			return errRes, nil
		}
		limit := request.GetInt("limit", 50)
		if limit < 1 || limit > 200 {
			return mcp.NewToolResultError("limit must be between 1 and 200"), nil
		}
		revs, err := deps.Store.ListDocumentRevisions(ctx, id, request.GetInt("before", 0), limit+1)
		if err != nil {
			return errResult("list versions failed", err), nil
		}
		out := revisionListResponse{Revisions: []RevisionSummary{}}
		if len(revs) > limit {
			revs = revs[:limit]
			out.NextBefore = revs[len(revs)-1].Number
		}
		for _, r := range revs {
			out.Revisions = append(out.Revisions, revisionToSummary(r))
		}
		return jsonResult(out)
	}
}

func makeGetMemoryRevision(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "memory:read", ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		id, err := request.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: id"), nil
		}
		number, err := request.RequireInt("number")
		if err != nil || number < 1 {
			return mcp.NewToolResultError("missing or invalid parameter: number"), nil
		}
		if _, errRes := revisionDocument(ctx, deps, agent, id); errRes != nil {
			return errRes, nil
		}
		r, err := deps.Store.GetDocumentRevision(ctx, id, number)
		if err != nil {
			return errResult("get version failed", err), nil
		}
		return jsonResult(revisionResponse{RevisionSummary: revisionToSummary(r), Content: r.Content})
	}
}

func makeRestoreMemoryRevision(deps MCPDeps) server.ToolHandlerFunc {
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
		number, err := request.RequireInt("number")
		if err != nil || number < 1 {
			return mcp.NewToolResultError("missing or invalid parameter: number"), nil
		}
		if _, errRes := revisionDocument(ctx, deps, agent, id); errRes != nil {
			return errRes, nil
		}
		if err := authorizeRestore(ctx, deps.Store, deps.Authz, id); err != nil {
			return errResult("restore failed", err), nil
		}
		doc, err := deps.Store.RestoreDocumentRevision(ctx, id, number, nil, domain.ActorNamed(mcpCallerName(ctx, agent)))
		if err != nil {
			return errResult("restore failed", err), nil
		}
		if doc.Kind != domain.DocumentKindMemory {
			auditTeam(ctx, "mcp.document.restore", documentTeamOf(ctx, deps.Store, doc), "", "document_id", id, "kind", string(doc.Kind), "from_version", number)
		}
		return jsonResult(toMemoryDocResponse(doc))
	}
}

func makePurgeMemoryRevisions(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "history:purge", ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		// A target of the MCP tools is a memory document, or the memory of
		// the agent itself, a team, a project or the organization.
		var tb purgeTargetBody
		tb.Document = request.GetString("document", "")
		tb.Team = request.GetString("team", "")
		tb.Project = request.GetString("project", "")
		tb.Org = request.GetBool("org", false)
		tb.Agent = request.GetString("agent", "")
		if tb.Agent == selfRef {
			tb.Agent = agent.ID
		}
		if tb.Team == selfRef {
			tb.Team = agent.TeamID
		}
		if tb.Project != "" {
			ref := tb.Project
			if ref == selfRef {
				ref = agent.Project
			}
			p, err := authorizedProject(ctx, deps.Store, deps.Authz, ref, func(context.Context, *domain.Project) error { return nil })
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			tb.Project = p.ID
		}
		target, err := purgeTarget(tb)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		switch {
		case target.Kind == domain.PurgeAgent && target.ID != agent.ID:
			return mcp.NewToolResultError("an agent can purge only its own memory: pass agent \"me\""), nil
		case target.Kind == domain.PurgeDocument:
			if _, errRes := revisionDocument(ctx, deps, agent, target.ID); errRes != nil {
				return errRes, nil
			}
		}
		// A purge is final, so nothing is rounded, skipped or guessed.
		var rule domain.PurgeRule
		if v, ok := request.GetArguments()["revisions"]; ok {
			list, isList := v.([]any)
			if !isList {
				return mcp.NewToolResultError("revisions must be a list of whole numbers from 1"), nil
			}
			for _, e := range list {
				n, ok := wholeNumber(e)
				if !ok {
					return mcp.NewToolResultError("revisions must be a list of whole numbers from 1"), nil
				}
				rule.Revisions = append(rule.Revisions, n)
			}
		}
		if v, ok := request.GetArguments()["keep_last"]; ok {
			if rule.KeepLast, ok = wholeNumber(v); !ok {
				return mcp.NewToolResultError("keep_last must be a whole number from 1"), nil
			}
		}
		dryRun := false
		if v, ok := request.GetArguments()["dry_run"]; ok {
			if dryRun, ok = v.(bool); !ok {
				return mcp.NewToolResultError("dry_run must be true or false"), nil
			}
		}
		if v := request.GetString("before", ""); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return mcp.NewToolResultError("before must be an RFC 3339 time, such as 2026-12-01T00:00:00Z"), nil
			}
			rule.Before = &t
		}
		if err := rule.Validate(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		teamID, err := authorizePurge(ctx, deps.Store, deps.Authz, target, rule)
		if err != nil {
			return errResult("purge failed", err), nil
		}
		res, err := purgeRevisions(ctx, deps.Store, "mcp.document.revisions.purge", teamID, target, rule,
			domain.ActorNamed(mcpCallerName(ctx, agent)), request.GetString("reason", ""), dryRun)
		if err != nil {
			return errResult("purge failed", err), nil
		}
		return jsonResult(purgeResponse{Documents: res.Documents, Revisions: res.Revisions, DryRun: dryRun})
	}
}

// wholeNumber reads a JSON number that is a whole number from 1.
func wholeNumber(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, n >= 1
	case float64:
		return int(n), n >= 1 && n <= math.MaxInt32 && n == math.Trunc(n)
	}
	return 0, false
}
