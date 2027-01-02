// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/validate"
)

// requireAgent resolves the agent from context, returning an MCP error result
// if resolution fails.
func requireAgent(ctx context.Context, store domain.Store) (context.Context, *domain.Agent, *mcp.CallToolResult) {
	ctx, err := resolveAgent(ctx, store)
	if err != nil {
		return ctx, nil, mcp.NewToolResultError(fmt.Sprintf("authentication failed: %v", err))
	}
	agent := AgentFromContext(ctx)
	if agent == nil {
		return ctx, nil, mcp.NewToolResultError("authentication failed: agent not found in context")
	}
	return ctx, agent, nil
}

// jsonResult serializes v to indented JSON and returns it as an MCP text result.
func jsonResult(v any) (*mcp.CallToolResult, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal result: %w", err)
	}
	return mcp.NewToolResultText(string(data)), nil
}

// --- get_provisioning ---

func makeGetProvisioning(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errResult := requireAgent(ctx, deps.Store)
		if errResult != nil {
			return errResult, nil
		}
		if err := deps.Authz.RequireAny(ctx, agent.ID,
			PermCheck{Name: "role:read"},
			PermCheck{Name: "memory:read"},
		); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		resp, err := deps.Provisioning.Serve(ctx, agent.ID)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("provisioning resolve failed: %v", err)), nil
		}
		return jsonResult(resp)
	}
}

// --- Memory tools ---

type memoryDocResponse struct {
	ID        string `json:"id"`
	Kind      string `json:"kind,omitempty"`
	Title     string `json:"title"`
	Content   string `json:"content,omitempty"`
	TeamID    string `json:"team_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	AuthorID  string `json:"author_id,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
	Load      string `json:"load"`
	// Revision is what update_memory takes as base_revision.
	Revision  int       `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Attachments is set by get_memory only.
	Attachments []attachmentInfoResponse `json:"attachments,omitempty"`
}

func toMemoryDocResponse(d *domain.Document) memoryDocResponse {
	return memoryDocResponse{
		ID:        d.ID,
		Kind:      string(d.Kind),
		Title:     d.Title,
		Content:   d.Content,
		TeamID:    d.TeamID,
		ProjectID: d.ProjectID,
		AuthorID:  d.AuthorID,
		UpdatedBy: d.UpdatedBy,
		Load:      string(documentLoad(d)),
		Revision:  d.Revision,
		CreatedAt: d.CreatedAt,
		UpdatedAt: d.UpdatedAt,
	}
}

// Memory levels taken by the level argument of the memory tools.
const (
	memoryLevelAgent   = "agent"
	memoryLevelTeam    = "team"
	memoryLevelProject = "project"
	memoryLevelOrg     = "org"
)

// memoryTarget is the memory level a memory tool call addresses.
type memoryTarget struct {
	kind    domain.DocumentKind
	teamID  string          // team memory
	project *domain.Project // project memory
}

// errResult turns an error into an MCP tool error result.
func errResult(prefix string, err error) *mcp.CallToolResult {
	return mcp.NewToolResultError(fmt.Sprintf("%s: %v", prefix, err))
}

// resolveMemoryTarget reads the level, team and project arguments. The team
// and project default to (or are named "me" for) the agent's own. An unknown
// team or project is reported only to callers who may read all teams or
// agents, as over REST; others are denied.
func resolveMemoryTarget(ctx context.Context, deps MCPDeps, agent *domain.Agent, request mcp.CallToolRequest) (memoryTarget, error) {
	switch level := request.GetString("level", memoryLevelAgent); level {
	case memoryLevelAgent, "":
		return memoryTarget{kind: domain.DocumentKindMemory}, nil
	case memoryLevelOrg:
		return memoryTarget{kind: domain.DocumentKindOrgMemory}, nil
	case memoryLevelTeam:
		ref := request.GetString("team", "")
		if ref == "" || ref == selfRef {
			if agent.TeamID == "" {
				return memoryTarget{}, errors.New("you are on no team: pass team")
			}
			return memoryTarget{kind: domain.DocumentKindTeamMemory, teamID: agent.TeamID}, nil
		}
		team, err := deps.Store.GetTeam(ctx, ref)
		if errors.Is(err, domain.ErrNotFound) {
			team, err = deps.Store.LookupTeamByName(ctx, ref)
		}
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) && deps.Authz.PolicyActive() {
				if authErr := deps.Authz.AuthorizeRESTAny(ctx, "", "team:read", "team:manage"); authErr != nil {
					return memoryTarget{}, authErr
				}
			}
			return memoryTarget{}, err
		}
		return memoryTarget{kind: domain.DocumentKindTeamMemory, teamID: team.ID}, nil
	case memoryLevelProject:
		ref := request.GetString("project", "")
		if ref == "" || ref == selfRef {
			if agent.Project == "" {
				return memoryTarget{}, errors.New("you have no project: pass project")
			}
			ref = agent.Project
		}
		p, err := authorizedProject(ctx, deps.Store, deps.Authz, ref, func(context.Context, *domain.Project) error { return nil })
		if err != nil {
			return memoryTarget{}, err
		}
		return memoryTarget{kind: domain.DocumentKindProjectMemory, project: p}, nil
	default:
		return memoryTarget{}, fmt.Errorf("invalid level %q: must be one of: org, team, project, agent", level)
	}
}

// selfRef names the agent's own team or project.
const selfRef = "me"

// authorizeTarget applies the REST checks of t's level. Agent memory is the
// calling agent's own and needs only the tool's permission.
func authorizeTarget(ctx context.Context, authz *AuthzService, t memoryTarget, write bool) error {
	switch t.kind {
	case domain.DocumentKindOrgMemory:
		if write {
			return authz.AuthorizeOrgMemoryWrite(ctx)
		}
		return authz.AuthorizeOrgMemoryRead(ctx)
	case domain.DocumentKindTeamMemory:
		if write {
			return authz.AuthorizeTeamMemoryWrite(ctx, t.teamID)
		}
		return authz.AuthorizeTeamMemoryRead(ctx, t.teamID)
	case domain.DocumentKindProjectMemory:
		if write {
			return authz.AuthorizeProjectMemoryWrite(ctx, t.project)
		}
		return authz.AuthorizeProjectMemoryRead(ctx, t.project)
	}
	return nil
}

// memoryDoc fetches memory document id for the agent: its own agent memory,
// or shared memory at any level that the REST rules (authorizeDocument) let
// it read or, with write, change. Others are not found.
func memoryDoc(ctx context.Context, deps MCPDeps, agent *domain.Agent, id string, write bool) (*domain.Document, *mcp.CallToolResult) {
	notFound := mcp.NewToolResultError(fmt.Sprintf("memory document %q not found", id))
	doc, err := deps.Store.GetDocument(ctx, id)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, notFound
		}
		return nil, errResult("get memory failed", err)
	}
	switch doc.Kind {
	case domain.DocumentKindMemory:
		if doc.AgentID != agent.ID {
			return nil, notFound
		}
	case domain.DocumentKindTeamMemory, domain.DocumentKindOrgMemory, domain.DocumentKindProjectMemory:
		if err := authorizeDocument(ctx, deps.Store, deps.Authz, doc, write); err != nil {
			if !errors.Is(err, domain.ErrPermissionDenied) {
				return nil, errResult("authorize memory failed", err)
			}
			// Documents the agent may not even read are not found.
			if !write || authorizeDocument(ctx, deps.Store, deps.Authz, doc, false) != nil {
				return nil, notFound
			}
			return nil, mcp.NewToolResultError(err.Error())
		}
	default:
		return nil, notFound
	}
	return doc, nil
}

func makeListMemory(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "memory:read", ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		target, err := resolveMemoryTarget(ctx, deps, agent, request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := authorizeTarget(ctx, deps.Authz, target, false); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		var docs []*domain.Document
		switch target.kind {
		case domain.DocumentKindOrgMemory:
			docs, err = deps.Store.ListOrgMemory(ctx)
		case domain.DocumentKindTeamMemory:
			docs, err = deps.Store.ListTeamMemory(ctx, target.teamID)
		case domain.DocumentKindProjectMemory:
			docs, err = deps.Store.ListProjectMemory(ctx, target.project.ID)
		default:
			docs, err = deps.Store.ListAgentMemory(ctx, agent.ID)
		}
		if err != nil {
			return errResult("list memory failed", err), nil
		}
		type listItem struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Load  string `json:"load"`
			// Revision is what update_memory takes as base_revision.
			Revision int `json:"revision"`
		}
		items := make([]listItem, len(docs))
		for i, d := range docs {
			items[i] = listItem{ID: d.ID, Title: d.Title, Load: string(documentLoad(d)), Revision: d.Revision}
		}
		return jsonResult(items)
	}
}

func makeGetMemory(deps MCPDeps) server.ToolHandlerFunc {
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
		doc, errRes := memoryDoc(ctx, deps, agent, id, false)
		if errRes != nil {
			return errRes, nil
		}
		attachments, err := deps.Store.ListDocumentAttachments(ctx, doc.ID)
		if err != nil {
			return errResult("list attachments failed", err), nil
		}
		resp := toMemoryDocResponse(doc)
		resp.Attachments = attachmentInfos(attachments)
		return jsonResult(resp)
	}
}

func makeCreateMemory(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "memory:write", ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		title, err := request.RequireString("title")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: title"), nil
		}
		content, err := request.RequireString("content")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: content"), nil
		}
		if err := validate.Markdown(content); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("invalid content: %v", err)), nil
		}
		load, err := domain.ParseDocumentLoad(request.GetString("load", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		target, err := resolveMemoryTarget(ctx, deps, agent, request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := authorizeTarget(ctx, deps.Authz, target, true); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		doc := &domain.Document{ID: NewID("doc"), Kind: target.kind, Title: title, Content: content, Load: load}
		auditTeamID := ""
		switch target.kind {
		case domain.DocumentKindMemory:
			doc.AgentID = agent.ID
		case domain.DocumentKindTeamMemory:
			doc.TeamID, auditTeamID = target.teamID, target.teamID
		case domain.DocumentKindProjectMemory:
			doc.ProjectID, auditTeamID = target.project.ID, target.project.TeamID
		}
		if target.kind != domain.DocumentKindMemory {
			doc.AuthorID, doc.UpdatedBy = mcpCallerName(ctx, agent), mcpCallerName(ctx, agent)
		}
		if err := deps.Store.CreateDocument(ctx, doc, domain.ActorNamed(mcpCallerName(ctx, agent))); err != nil {
			return errResult("create memory failed", err), nil
		}
		if target.kind != domain.DocumentKindMemory {
			auditTeam(ctx, "mcp."+string(doc.Kind)+".create", auditTeamID, "", "document_id", doc.ID, "project_id", doc.ProjectID)
		}
		return jsonResult(toMemoryDocResponse(doc))
	}
}

// baseRevisionArg reads the optional base_revision argument; nil when it is
// not set.
func baseRevisionArg(request mcp.CallToolRequest) (*int, error) {
	v, ok := request.GetArguments()["base_revision"]
	if !ok || v == nil {
		return nil, nil
	}
	f, ok := v.(float64)
	if !ok || f < 0 || f > math.MaxInt32 || f != math.Trunc(f) {
		return nil, fmt.Errorf("invalid base_revision %v: must be the revision number from get_memory", v)
	}
	n := int(f)
	return &n, nil
}

func makeUpdateMemory(deps MCPDeps) server.ToolHandlerFunc {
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
		existing, errRes := memoryDoc(ctx, deps, agent, id, true)
		if errRes != nil {
			return errRes, nil
		}
		title := request.GetString("title", existing.Title)
		content := request.GetString("content", existing.Content)
		if err := validate.Markdown(content); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("invalid content: %v", err)), nil
		}
		load := request.GetString("load", "")
		if _, err := domain.ParseDocumentLoad(load); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		base, err := baseRevisionArg(request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		update, actor := documentUpdate(title, content, load, base), domain.ActorNamed(mcpCallerName(ctx, agent))
		var updated *domain.Document
		switch existing.Kind {
		case domain.DocumentKindMemory:
			updated, err = deps.Store.UpdateDocument(ctx, id, update, actor)
		case domain.DocumentKindTeamMemory:
			updated, err = deps.Store.UpdateTeamMemory(ctx, existing.TeamID, id, update, actor)
		default:
			updated, err = deps.Store.UpdateSharedMemory(ctx, existing.Kind, id, update, actor)
		}
		if c, ok := errors.AsType[*domain.DocumentRevisionConflictError](err); ok {
			return mcp.NewToolResultError(fmt.Sprintf("conflict: nothing was saved. %s changed the document at %s: "+
				"its current revision is %d, not your base_revision %d. Read it with get_memory, put your change into the current text, "+
				"and update it with base_revision %d.", c.UpdatedBy, c.UpdatedAt.UTC().Format(time.RFC3339), c.Current, c.Base, c.Current)), nil
		}
		if err != nil {
			return errResult("update memory failed", err), nil
		}
		if existing.Kind != domain.DocumentKindMemory {
			auditTeam(ctx, "mcp."+string(existing.Kind)+".update", documentTeamOf(ctx, deps.Store, existing), "", "document_id", id, "project_id", existing.ProjectID)
		}
		return jsonResult(toMemoryDocResponse(updated))
	}
}

func makeSearchMemory(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errRes := requireAgent(ctx, deps.Store)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "memory:read", ""); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		text, err := request.RequireString("query")
		if err != nil || strings.TrimSpace(text) == "" {
			return mcp.NewToolResultError("missing required parameter: query"), nil
		}
		level := request.GetString("level", "")
		if _, ok := memoryLevelKinds[level]; level != "" && !ok {
			return mcp.NewToolResultError(fmt.Sprintf("invalid level %q: must be one of: org, team, project, agent", level)), nil
		}
		limit := request.GetInt("limit", 20)
		if limit < 1 || limit > 100 {
			return mcp.NewToolResultError("limit must be between 1 and 100"), nil
		}
		q, ok, err := memorySearchQuery(ctx, deps.Store, text, level, request.GetString("owner", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if !ok {
			return jsonResult([]memorySearchResult{})
		}
		// The memory an agent may read through get_memory: its own agent
		// memory and shared memory that the REST rules let it read.
		results, err := searchMemory(ctx, deps.Store, q, limit, func(d *domain.Document) (bool, error) {
			if d.Kind == domain.DocumentKindMemory {
				return d.AgentID == agent.ID, nil
			}
			err := authorizeDocument(ctx, deps.Store, deps.Authz, d, false)
			if errors.Is(err, domain.ErrPermissionDenied) || errors.Is(err, domain.ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		})
		if err != nil {
			return errResult("search memory failed", err), nil
		}
		return jsonResult(results)
	}
}

func makeDeleteMemory(deps MCPDeps) server.ToolHandlerFunc {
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
		existing, errRes := memoryDoc(ctx, deps, agent, id, true)
		if errRes != nil {
			return errRes, nil
		}
		if err := deps.Store.DeleteDocument(ctx, id, nil, domain.ActorNamed(mcpCallerName(ctx, agent))); err != nil {
			return errResult("delete memory failed", err), nil
		}
		if existing.Kind != domain.DocumentKindMemory {
			auditTeam(ctx, "mcp."+string(existing.Kind)+".delete", documentTeamOf(ctx, deps.Store, existing), "", "document_id", id, "project_id", existing.ProjectID)
		}
		return mcp.NewToolResultText("deleted"), nil
	}
}

// mcpCallerName names the caller as REST does (its authenticated identity),
// falling back to the agent's ID.
func mcpCallerName(ctx context.Context, agent *domain.Agent) string {
	if name := callerName(ctx); name != "" {
		return name
	}
	return agent.ID
}

// documentTeamOf returns the team of a team or project memory document for
// audit logs, or "" for organization memory.
func documentTeamOf(ctx context.Context, store domain.Store, doc *domain.Document) string {
	if doc.TeamID != "" {
		return doc.TeamID
	}
	return documentTeam(ctx, store, doc)
}

// --- Task tools ---

type mcpTaskResponse struct {
	ID          string    `json:"id"`
	TeamID      string    `json:"team_id"`
	AgentID     string    `json:"agent_id,omitempty"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func toMCPTaskResponse(t *domain.Task) mcpTaskResponse {
	return mcpTaskResponse{
		ID:          t.ID,
		TeamID:      t.TeamID,
		AgentID:     t.AgentID,
		Title:       t.Title,
		Description: t.Description,
		Status:      string(t.Status),
		CreatedAt:   t.CreatedAt,
		UpdatedAt:   t.UpdatedAt,
	}
}

func makeListTasks(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errResult := requireAgent(ctx, deps.Store)
		if errResult != nil {
			return errResult, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "task:read", agent.TeamID); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		tasks, err := deps.Store.ListTeamTasks(ctx, agent.TeamID)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("list tasks failed: %v", err)), nil
		}
		items := make([]mcpTaskResponse, len(tasks))
		for i, t := range tasks {
			items[i] = toMCPTaskResponse(t)
		}
		return jsonResult(items)
	}
}

func makeGetTask(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errResult := requireAgent(ctx, deps.Store)
		if errResult != nil {
			return errResult, nil
		}
		id, err := request.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: id"), nil
		}
		task, err := deps.Store.GetTask(ctx, id)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return mcp.NewToolResultError(fmt.Sprintf("task %q not found", id)), nil
			}
			return mcp.NewToolResultError(fmt.Sprintf("get task failed: %v", err)), nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "task:read", task.TeamID); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if task.TeamID != agent.TeamID {
			return mcp.NewToolResultError(fmt.Sprintf("task %q not found", id)), nil
		}
		return jsonResult(toMCPTaskResponse(task))
	}
}

func makeCreateTask(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errResult := requireAgent(ctx, deps.Store)
		if errResult != nil {
			return errResult, nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "task:write", agent.TeamID); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		title, err := request.RequireString("title")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: title"), nil
		}
		description := request.GetString("description", "")
		assignee := request.GetString("agent_id", "")
		task := &domain.Task{
			ID:          NewID("tk"),
			TeamID:      agent.TeamID,
			AgentID:     assignee,
			Title:       title,
			Description: description,
			Status:      domain.TaskStatusPending,
		}
		if err := deps.Store.CreateTask(ctx, task); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("create task failed: %v", err)), nil
		}
		return jsonResult(toMCPTaskResponse(task))
	}
}

func makeUpdateTask(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errResult := requireAgent(ctx, deps.Store)
		if errResult != nil {
			return errResult, nil
		}
		id, err := request.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: id"), nil
		}
		existing, err := deps.Store.GetTask(ctx, id)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return mcp.NewToolResultError(fmt.Sprintf("task %q not found", id)), nil
			}
			return mcp.NewToolResultError(fmt.Sprintf("get task failed: %v", err)), nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "task:write", existing.TeamID); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if existing.TeamID != agent.TeamID {
			return mcp.NewToolResultError(fmt.Sprintf("task %q not found", id)), nil
		}
		updated := &domain.Task{
			ID:          existing.ID,
			TeamID:      existing.TeamID,
			AgentID:     request.GetString("agent_id", existing.AgentID),
			Title:       request.GetString("title", existing.Title),
			Description: request.GetString("description", existing.Description),
			Status:      existing.Status,
		}
		if statusStr := request.GetString("status", ""); statusStr != "" {
			switch domain.TaskStatus(statusStr) {
			case domain.TaskStatusPending, domain.TaskStatusInProgress, domain.TaskStatusCompleted:
				updated.Status = domain.TaskStatus(statusStr)
			default:
				return mcp.NewToolResultError(fmt.Sprintf("invalid status: must be one of: pending, in_progress, completed")), nil
			}
		}
		if err := deps.Store.UpdateTask(ctx, id, updated); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("update task failed: %v", err)), nil
		}
		result, err := deps.Store.GetTask(ctx, id)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("re-fetch task failed: %v", err)), nil
		}
		return jsonResult(toMCPTaskResponse(result))
	}
}

func makeDeleteTask(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, agent, errResult := requireAgent(ctx, deps.Store)
		if errResult != nil {
			return errResult, nil
		}
		id, err := request.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError("missing required parameter: id"), nil
		}
		existing, err := deps.Store.GetTask(ctx, id)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return mcp.NewToolResultError(fmt.Sprintf("task %q not found", id)), nil
			}
			return mcp.NewToolResultError(fmt.Sprintf("get task failed: %v", err)), nil
		}
		if err := deps.Authz.CheckPermission(ctx, agent.ID, "task:write", existing.TeamID); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if existing.TeamID != agent.TeamID {
			return mcp.NewToolResultError(fmt.Sprintf("task %q not found", id)), nil
		}
		if err := deps.Store.DeleteTask(ctx, id); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("delete task failed: %v", err)), nil
		}
		return mcp.NewToolResultText("deleted"), nil
	}
}
