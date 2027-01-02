// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"

	"github.com/charmbracelet/log"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/metrics"
	"github.com/Work-Fort/Hive/internal/replace"
)

// MCPDeps holds the dependencies injected into MCP tool handlers.
type MCPDeps struct {
	Store        domain.Store
	Provisioning *ProvisioningService
	Authz        *AuthzService
	Metrics      *metrics.Metrics // nil: not recorded
	// RuntimeImages backs the runtime image tools; nil hides them.
	RuntimeImages *replace.RuntimeImageCatalog
	// RuntimeEnv backs the runtime environment tools; nil hides them.
	RuntimeEnv *replace.RuntimeEnvCatalog
	// MaxAttachmentBytes limits uploaded files as in ServerConfig.
	MaxAttachmentBytes int64
	// AttachmentObjects is as in ServerConfig. With an object storage files never
	// pass through Hive, and so not through a tool either.
	AttachmentObjects *AttachmentObjects
}

// permissionMap defines which permissions each tool requires (AND logic).
var permissionMap = map[string][]string{
	"get_provisioning":           {"role:read", "memory:read"},
	"list_memory":                {"memory:read"},
	"get_memory":                 {"memory:read"},
	"create_memory":              {"memory:write"},
	"update_memory":              {"memory:write"},
	"delete_memory":              {"memory:write"},
	"search_memory":              {"memory:read"},
	"review_memory":              {"memory:read"},
	"mark_memory":                {"memory:write"},
	"list_memory_revisions":      {"memory:read"},
	"get_memory_revision":        {"memory:read"},
	"restore_memory_revision":    {"memory:write"},
	"purge_memory_revisions":     {"history:purge"},
	"list_document_attachments":  {"memory:read"},
	"get_document_attachment":    {"memory:read"},
	"upload_document_attachment": {"memory:write"},
	"delete_document_attachment": {"memory:write"},
	"list_tasks":                 {"task:read"},
	"get_task":                   {"task:read"},
	"create_task":                {"task:write"},
	"update_task":                {"task:write"},
	"delete_task":                {"task:write"},
	"list_runtime_images":        {"agent:manage"},
	"set_runtime_image":          {"agent:manage"},
	"delete_runtime_image":       {"agent:manage"},
	"list_runtime_env":           {"agent:manage"},
	"set_runtime_env":            {"agent:manage"},
	"delete_runtime_env":         {"agent:manage"},
	"get_keeper_settings":        {"policy:manage"},
	"set_keeper_settings":        {"policy:manage"},
}

// NewMCPHandler creates the mcp-go StreamableHTTPServer and returns it as
// an http.Handler ready to be mounted on /mcp.
func NewMCPHandler(deps MCPDeps) http.Handler {
	deps.Store = guardMemoryWrites(deps.Store)
	mcpServer := server.NewMCPServer(
		"hive",
		"1.0",
		server.WithToolCapabilities(false),
		server.WithToolFilter(toolFilter(deps.Store, deps.Authz)),
		server.WithToolHandlerMiddleware(countToolDenials(deps.Metrics)),
	)

	registerTools(mcpServer, deps)

	httpServer := server.NewStreamableHTTPServer(
		mcpServer,
		server.WithHTTPContextFunc(httpContextFunc()),
	)

	return httpServer
}

// toolFilter returns a ToolFilterFunc that resolves the agent from context
// and filters tools based on the agent's permissions.
func toolFilter(store domain.Store, authz *AuthzService) server.ToolFilterFunc {
	if authz == nil {
		authz = NewAuthzService(store)
	}
	return func(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
		ctx, err := resolveAgent(ctx, store)
		if err != nil {
			log.Warn("mcp tool filter: agent resolution failed", "err", err)
			return nil
		}

		agent := AgentFromContext(ctx)
		if agent == nil {
			return nil
		}

		var filtered []mcp.Tool
		for _, tool := range tools {
			perms, ok := permissionMap[tool.Name]
			if !ok {
				continue
			}
			if hasAllPermissions(ctx, authz, agent.ID, agent.TeamID, perms) {
				filtered = append(filtered, tool)
			}
		}
		return filtered
	}
}

// hasAllPermissions checks that the agent has ALL listed permissions.
// policy:admin counts as policy:manage.
func hasAllPermissions(ctx context.Context, authz *AuthzService, agentID, teamID string, perms []string) bool {
	for _, perm := range perms {
		anyOf := []string{perm}
		if perm == "policy:manage" {
			anyOf = append(anyOf, "policy:admin")
		}
		if err := authz.checkAnyPermission(ctx, agentID, teamID, anyOf...); err != nil {
			log.Warn("permission check failed", "agent", agentID, "perm", perm, "err", err)
			return false
		}
	}
	return true
}

// registerTools registers the MCP tools on the server.
func registerTools(s *server.MCPServer, deps MCPDeps) {
	registerRuntimeImageTools(s, deps)
	registerRuntimeEnvTools(s, deps)
	registerKeeperSettingsTools(s, deps)
	registerAttachmentTools(s, deps)

	// --- Provisioning ---
	s.AddTool(
		mcp.NewTool("get_provisioning",
			mcp.WithDescription("Get your composed role documents and memory (hierarchical), and whether Hive can wake you again after your VM stops (wakeable, wake_blocker)."),
		),
		makeGetProvisioning(deps),
	)

	// --- Memory tools ---
	levelArgs := []mcp.ToolOption{
		mcp.WithString("level",
			mcp.Description("Memory level: org (the organization), team, project or agent (your own, the default)"),
			mcp.Enum(memoryLevelOrg, memoryLevelTeam, memoryLevelProject, memoryLevelAgent)),
		mcp.WithString("team", mcp.Description("Team ID or name for level team (default: your own team)")),
		mcp.WithString("project", mcp.Description("Project ID or name for level project (default: your own project)")),
	}
	s.AddTool(
		mcp.NewTool("list_memory", append([]mcp.ToolOption{
			mcp.WithDescription("List memory documents at a level: your own (default), or the shared memory of the organization, a team or a project."),
		}, levelArgs...)...),
		makeListMemory(deps),
	)
	s.AddTool(
		mcp.NewTool("get_memory",
			mcp.WithDescription("Get a memory document by ID, at any level you may read. attachments lists the files attached to it; read one with get_document_attachment."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Document ID")),
		),
		makeGetMemory(deps),
	)
	s.AddTool(
		mcp.NewTool("create_memory", append([]mcp.ToolOption{
			mcp.WithDescription("Create a memory document at a level: your own (default), or shared with the organization, a team or a project, where you may write it."),
			mcp.WithString("title", mcp.Required(), mcp.Description("Document title")),
			mcp.WithString("content", mcp.Required(), mcp.Description("Markdown content")),
			mcp.WithString("load", mcp.Description("always (in your provisioning at every start, the default) reference (left out of provisioning, only counted; find it with search_memory) or scaffold (examples and procedures: reference for frontier models, loaded for standard and basic ones within their memory budget)"), mcp.Enum("always", "reference", "scaffold")),
		}, levelArgs...)...),
		makeCreateMemory(deps),
	)
	s.AddTool(
		mcp.NewTool("update_memory",
			mcp.WithDescription("Update a memory document, at any level you may write."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Document ID")),
			mcp.WithString("title", mcp.Description("New title (omit to keep current)")),
			mcp.WithString("content", mcp.Description("New content (omit to keep current)")),
			mcp.WithString("load", mcp.Description("New load (omit to keep current): always (in your provisioning at every start, the default) reference (left out of provisioning, only counted; find it with search_memory) or scaffold (examples and procedures: reference for frontier models, loaded for standard and basic ones within their memory budget)"), mcp.Enum("always", "reference", "scaffold")),
			mcp.WithNumber("base_revision", mcp.Description("Revision your change is based on, as get_memory returned it. The update is refused, naming who changed the document and when, if someone changed it since. Omit to overwrite in any case")),
		),
		makeUpdateMemory(deps),
	)
	s.AddTool(
		mcp.NewTool("search_memory",
			mcp.WithDescription("Full-text search the memory you may read (title and content, at every level, including reference documents that your provisioning leaves out), best match first. Returns id, title, level, owner_id, load, snippet and updated_at; get a whole document with get_memory."),
			mcp.WithString("query", mcp.Required(), mcp.Description("Words to find; documents must contain all of them (or words starting with them)")),
			mcp.WithString("level", mcp.Description("Only memory of this level: org, team, project or agent (default: every level)"),
				mcp.Enum(memoryLevelOrg, memoryLevelTeam, memoryLevelProject, memoryLevelAgent)),
			mcp.WithString("owner", mcp.Description("Only memory of this team, project or agent (ID or name); not with level org")),
			mcp.WithNumber("limit", mcp.Description("Maximum number of results, 1 to 100 (default 20)")),
		),
		makeSearchMemory(deps),
	)
	s.AddTool(
		mcp.NewTool("review_memory",
			mcp.WithDescription("For memory reviews (nap time): list the memory of a level together with the levels below it. "+
				"org: organization memory, then every project's and team's memory. project: the project's memory, then its agents'. "+
				"team: the team's memory, then its agents'. agent: the agent's own memory. Each document shows its review marks: "+
				"given_by (a rule a person gave: never delete it on your own judgment) and promoted_from (where a promoted rule came from: "+
				"do not move it back down). Documents you may not read are counted in unreadable."),
			mcp.WithString("level", mcp.Required(), mcp.Description("Reviewer level"),
				mcp.Enum(memoryLevelOrg, memoryLevelProject, memoryLevelTeam, memoryLevelAgent)),
			mcp.WithString("owner", mcp.Description("Project, team or agent under review (ID or name; default: your own); not with level org")),
			mcp.WithBoolean("content", mcp.Description("Include each document's content (default false)")),
		),
		makeReviewMemory(deps),
	)
	s.AddTool(
		mcp.NewTool("mark_memory",
			mcp.WithDescription("Set the review marks of a memory document you may write. given_by names the person who gave the rule "+
				"(memory reviews never delete it on their own judgment); promoted_from records the lower-level documents a promoted rule "+
				"was made from. Omitted marks are kept; each change is a new version."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Memory document ID")),
			mcp.WithString("given_by", mcp.Description("Person who gave the rule; empty string clears it")),
			mcp.WithArray("promoted_from", mcp.Description("Replaces the sources: objects with document_id, level (agent, team or project) and owner_id; empty array clears them"),
				mcp.Items(map[string]any{
					"type": "object",
					"properties": map[string]any{
						"document_id": map[string]any{"type": "string"},
						"level":       map[string]any{"type": "string", "enum": []string{"agent", "team", "project"}},
						"owner_id":    map[string]any{"type": "string"},
					},
					"required": []string{"document_id", "level", "owner_id"},
				})),
		),
		makeMarkMemory(deps),
	)
	s.AddTool(
		mcp.NewTool("delete_memory",
			mcp.WithDescription("Delete a memory document, at any level you may write."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Document ID")),
		),
		makeDeleteMemory(deps),
	)

	s.AddTool(
		mcp.NewTool("list_memory_revisions",
			mcp.WithDescription("List the versions of a memory document you may read, newest first and without content; also works after the document was deleted. Purged versions show no title."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Document ID")),
			mcp.WithNumber("before", mcp.Description("Only versions with a lower number (the next page)")),
			mcp.WithNumber("limit", mcp.Description("Maximum number of versions, 1 to 200 (default 50)")),
		),
		makeListMemoryRevisions(deps),
	)
	s.AddTool(
		mcp.NewTool("get_memory_revision",
			mcp.WithDescription("Get one version of a memory document with its title and content."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Document ID")),
			mcp.WithNumber("number", mcp.Required(), mcp.Description("Version number, from 1")),
		),
		makeGetMemoryRevision(deps),
	)
	s.AddTool(
		mcp.NewTool("restore_memory_revision",
			mcp.WithDescription("Write a version of a memory document as a new version, where you may write the document. A deleted document comes back under its ID if its owner still exists. A purged version cannot be restored."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Document ID")),
			mcp.WithNumber("number", mcp.Required(), mcp.Description("Version number to restore")),
		),
		makeRestoreMemoryRevision(deps),
	)
	s.AddTool(
		mcp.NewTool("purge_memory_revisions",
			mcp.WithDescription("Remove the title and content of old versions of memory documents for good (needs history:purge). The current version of an existing document is never purged. Give exactly one target (document, agent, team, project or org) and exactly one rule (before, keep_last or revisions)."),
			mcp.WithString("document", mcp.Description("Target: a memory document ID")),
			mcp.WithString("agent", mcp.Description("Target: \"me\", all your own memory")),
			mcp.WithString("team", mcp.Description("Target: a team ID, or \"me\" for yours")),
			mcp.WithString("project", mcp.Description("Target: a project ID, or \"me\" for yours")),
			mcp.WithBoolean("org", mcp.Description("Target: all organization memory")),
			mcp.WithString("before", mcp.Description("Rule: versions made before this RFC 3339 time")),
			mcp.WithNumber("keep_last", mcp.Description("Rule: per document, keep the newest N versions (at least 1)")),
			mcp.WithArray("revisions", mcp.Description("Rule: these version numbers of the target document"), mcp.WithNumberItems()),
			mcp.WithString("reason", mcp.Description("Why, for the audit log")),
			mcp.WithBoolean("dry_run", mcp.Description("Count what would be purged without changing anything")),
		),
		makePurgeMemoryRevisions(deps),
	)

	// --- Task tools ---
	s.AddTool(
		mcp.NewTool("list_tasks",
			mcp.WithDescription("List your team's tasks."),
		),
		makeListTasks(deps),
	)
	s.AddTool(
		mcp.NewTool("get_task",
			mcp.WithDescription("Get a specific task by ID."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Task ID")),
		),
		makeGetTask(deps),
	)
	s.AddTool(
		mcp.NewTool("create_task",
			mcp.WithDescription("Create a task for your team."),
			mcp.WithString("title", mcp.Required(), mcp.Description("Task title")),
			mcp.WithString("description", mcp.Description("Task description")),
			mcp.WithString("agent_id", mcp.Description("Agent ID to assign")),
		),
		makeCreateTask(deps),
	)
	s.AddTool(
		mcp.NewTool("update_task",
			mcp.WithDescription("Update a task's status or details."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Task ID")),
			mcp.WithString("title", mcp.Description("New title")),
			mcp.WithString("description", mcp.Description("New description")),
			mcp.WithString("status", mcp.Description("New status: pending, in_progress, or completed"), mcp.Enum("pending", "in_progress", "completed")),
			mcp.WithString("agent_id", mcp.Description("Agent ID to assign")),
		),
		makeUpdateTask(deps),
	)
	s.AddTool(
		mcp.NewTool("delete_task",
			mcp.WithDescription("Delete a task."),
			mcp.WithString("id", mcp.Required(), mcp.Description("Task ID")),
		),
		makeDeleteTask(deps),
	)
}
