// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/validate"
)

// --- shared input ---

type IDPathInput struct {
	ID string `path:"id" doc:"Resource ID"`
}

// --- roles ---

type ListRolesInput struct {
	ParentID string `query:"parent_id" doc:"Filter by parent role ID"`
}

type CreateRoleInput struct {
	Body struct {
		Name     string `json:"name" doc:"Role name" minLength:"1"`
		ParentID string `json:"parent_id,omitempty" doc:"Parent role ID for inheritance"`
		// OwnerTeamID and Lock are optional.
		OwnerTeamID string `json:"owner_team_id,omitempty" doc:"Owning team ID; a scoped role:write grant can only create roles of its own team"`
		Lock        string `json:"lock,omitempty" enum:"inherit,locked,unlocked" doc:"Lock setting; default inherit"`
	}
}

type UpdateRoleInput struct {
	ID   string `path:"id" doc:"Role ID"`
	Body struct {
		Name     string `json:"name" doc:"Role name" minLength:"1"`
		ParentID string `json:"parent_id" doc:"Parent role ID (empty to clear)"`
	}
}

type RoleOutput struct {
	Body roleResponse
}

type RoleListOutput struct {
	Body []roleResponse
}

type roleResponse struct {
	ID       string `json:"ID" doc:"Role ID"`
	Name     string `json:"Name" doc:"Role name"`
	ParentID string `json:"ParentID" doc:"Parent role ID (empty if root)"`
	// Built-in roles ship inside Hive and are read-only through the API.
	Builtin        bool      `json:"builtin" doc:"True for a role that ships inside Hive; it cannot be changed or deleted, create a child role instead"`
	BuiltinVersion int       `json:"builtin_version" doc:"Version of the embedded bundle the built-in role matches; 0 for ordinary roles"`
	OwnerTeamID    string    `json:"owner_team_id" doc:"Team that owns the role; empty without an owner"`
	Lock           string    `json:"lock" enum:"inherit,locked,unlocked" doc:"Lock setting: inherit follows the owning team"`
	Locked         bool      `json:"locked" doc:"True while writes to the role also need role:lock"`
	LockedReason   string    `json:"locked_reason" doc:"Why the role is locked now; empty when it is not"`
	CreatedAt      time.Time `json:"CreatedAt" doc:"Creation timestamp"`
	UpdatedAt      time.Time `json:"UpdatedAt" doc:"Last update timestamp"`
}

// --- documents ---

type RoleDocPathInput struct {
	ID string `path:"id" doc:"Role ID"`
}

type CreateRoleDocumentInput struct {
	ID      string `path:"id" doc:"Role ID"`
	IfMatch string `header:"If-Match" doc:"Refused with 400: a new document has no revision"`
	Body    struct {
		Title   string `json:"title" doc:"Document title" minLength:"1"`
		Content string `json:"content" doc:"Markdown content"`
		// BaseRevision is nil when omitted; 0 is not.
		BaseRevision *int `json:"base_revision,omitempty" doc:"Updates only: revision the change is based on, with the same meaning as If-Match; 409 when it is not current, 400 when the two differ or on create"`
	}
}

type CreateAgentMemoryInput struct {
	ID      string `path:"id" doc:"Agent ID"`
	IfMatch string `header:"If-Match" doc:"Refused with 400: a new document has no revision"`
	Body    struct {
		Title   string `json:"title" doc:"Document title" minLength:"1"`
		Content string `json:"content" doc:"Markdown content"`
		Load    string `json:"load,omitempty" enum:"always,reference,scaffold" doc:"When agents get the document: always (in every provisioning response, the default) reference (left out of provisioning, only counted; fetched on demand, such as through memory search) or scaffold (worked examples and procedures: reference for frontier models, loaded at start for standard and basic ones within their memory budget). Omit on update to keep the current load."`
		// BaseRevision is nil when omitted; 0 is not.
		BaseRevision *int `json:"base_revision,omitempty" doc:"Updates only: revision the change is based on, with the same meaning as If-Match; 409 when it is not current, 400 when the two differ or on create"`
	}
}

type UpdateDocumentInput struct {
	ID      string `path:"id" doc:"Document ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
	Body    struct {
		Title   string `json:"title" doc:"Document title" minLength:"1"`
		Content string `json:"content" doc:"Markdown content"`
		Load    string `json:"load,omitempty" enum:"always,reference,scaffold" doc:"Memory documents only. When agents get the document: always (in every provisioning response, the default) reference (left out of provisioning, only counted; fetched on demand, such as through memory search) or scaffold (worked examples and procedures: reference for frontier models, loaded at start for standard and basic ones within their memory budget). Omit on update to keep the current load."`
		// BaseRevision is nil when omitted; 0 is not.
		BaseRevision *int `json:"base_revision,omitempty" doc:"Updates only: revision the change is based on, with the same meaning as If-Match; 409 when it is not current, 400 when the two differ or on create"`
	}
}

// Resolve validates markdown content before the handler runs.
func (i *CreateRoleDocumentInput) Resolve(ctx huma.Context, prefix *huma.PathBuffer) []error {
	if i.Body.Content == "" {
		return nil
	}
	if err := validate.Markdown(i.Body.Content); err != nil {
		return []error{&huma.ErrorDetail{
			Location: prefix.With("body.content"),
			Message:  err.Error(),
			Value:    i.Body.Content,
		}}
	}
	return nil
}

// Resolve validates markdown content before the handler runs.
func (i *CreateAgentMemoryInput) Resolve(ctx huma.Context, prefix *huma.PathBuffer) []error {
	if i.Body.Content == "" {
		return nil
	}
	if err := validate.Markdown(i.Body.Content); err != nil {
		return []error{&huma.ErrorDetail{
			Location: prefix.With("body.content"),
			Message:  err.Error(),
			Value:    i.Body.Content,
		}}
	}
	return nil
}

// Resolve validates markdown content before the handler runs.
func (i *UpdateDocumentInput) Resolve(ctx huma.Context, prefix *huma.PathBuffer) []error {
	if i.Body.Content == "" {
		return nil
	}
	if err := validate.Markdown(i.Body.Content); err != nil {
		return []error{&huma.ErrorDetail{
			Location: prefix.With("body.content"),
			Message:  err.Error(),
			Value:    i.Body.Content,
		}}
	}
	return nil
}

type AgentMemoryPathInput struct {
	ID string `path:"id" doc:"Agent ID"`
}

type DocumentOutput struct {
	ETag     string `header:"ETag" doc:"Revision of the document, for If-Match"`
	Revision int    `header:"X-Document-Revision" doc:"Revision of the document"`
	Body     documentResponse
}

type DocumentListOutput struct {
	Body []documentResponse
}

type documentResponse struct {
	ID        string `json:"ID" doc:"Document ID"`
	Kind      string `json:"Kind" doc:"Document kind: role, memory, team_memory, org_memory or project_memory"`
	Title     string `json:"Title" doc:"Document title"`
	Content   string `json:"Content" doc:"Markdown content"`
	RoleID    string `json:"RoleID" doc:"Owning role ID (set when kind=role)"`
	AgentID   string `json:"AgentID" doc:"Owning agent ID (set when kind=memory)"`
	TeamID    string `json:"TeamID,omitempty" doc:"Owning team ID (set when kind=team_memory)"`
	ProjectID string `json:"ProjectID,omitempty" doc:"Owning project ID (set when kind=project_memory)"`
	AuthorID  string `json:"AuthorID,omitempty" doc:"Caller who created the document (shared memory only)"`
	UpdatedBy string `json:"UpdatedBy,omitempty" doc:"Caller who last changed the document (shared memory only)"`
	Load      string `json:"Load" doc:"When agents get the document: always (provisioned) or reference (only counted; fetched on demand)" enum:"always,reference,scaffold"`
	GivenBy   string `json:"GivenBy,omitempty" doc:"Person who gave the rule this memory document holds; memory reviews never delete it on their own judgment"`
	// PromotedFrom is omitted when empty.
	PromotedFrom []memorySourceBody `json:"PromotedFrom,omitempty" doc:"Lower-level memory documents this promoted rule was made from"`
	CreatedAt    time.Time          `json:"CreatedAt" doc:"Creation timestamp"`
	UpdatedAt    time.Time          `json:"UpdatedAt" doc:"Last update timestamp"`
	Revision     int                `json:"Revision" doc:"Number of the latest version: send it as If-Match or base_revision to change the document only if nobody else did"`
}

// --- agents ---

type ListAgentsInput struct {
	TeamID     string `query:"team_id" doc:"Filter by team ID"`
	Assigned   string `query:"assigned" doc:"Filter by assignment state" enum:"true,false,"`
	WorkflowID string `query:"workflow_id" doc:"Filter by claiming workflow"`
	Role       string `query:"role" doc:"Filter by current role"`
	Project    string `query:"project" doc:"Filter by current project"`
	LeadID     string `query:"lead_id" doc:"Filter to direct reports of this agent"`
}

// --- agent pool ---

// ClaimAgentInput reads a workfort.hive.v1 ClaimAgentRequest.
type ClaimAgentInput struct {
	Body claimAgentBody
}

type claimAgentBody struct {
	protoBody[hivev1.ClaimAgentRequest, *hivev1.ClaimAgentRequest]
}

func (claimAgentBody) Schema(huma.Registry) *huma.Schema {
	s := requireProps(protoSchema(&hivev1.ClaimAgentRequest{}), "role", "project", "workflow_id", "lease_ttl_seconds")
	s.Properties["lease_ttl_seconds"].Description = "Lease duration in seconds, at least 1 (a JSON number or string)"
	return s
}

// ReleaseAgentInput reads a workfort.hive.v1 ReleaseAgentRequest.
type ReleaseAgentInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body releaseAgentBody
}

type releaseAgentBody struct {
	protoBody[hivev1.ReleaseAgentRequest, *hivev1.ReleaseAgentRequest]
}

func (releaseAgentBody) Schema(huma.Registry) *huma.Schema {
	return requireProps(protoSchema(&hivev1.ReleaseAgentRequest{}), "workflow_id")
}

// RenewAgentInput reads a workfort.hive.v1 RenewAgentLeaseRequest.
type RenewAgentInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body renewAgentBody
}

type renewAgentBody struct {
	protoBody[hivev1.RenewAgentLeaseRequest, *hivev1.RenewAgentLeaseRequest]
}

func (renewAgentBody) Schema(huma.Registry) *huma.Schema {
	s := requireProps(protoSchema(&hivev1.RenewAgentLeaseRequest{}), "workflow_id", "lease_ttl_seconds")
	s.Properties["lease_ttl_seconds"].Description = "New lease duration in seconds from now, at least 1 (a JSON number or string)"
	return s
}

type CreateAgentInput struct {
	Body struct {
		ID      string `json:"id" doc:"Canonical agent ID (e.g. agent-<project>-<runtime>)" minLength:"1"`
		Name    string `json:"name" doc:"Agent name" minLength:"1"`
		TeamID  string `json:"team_id" doc:"Team ID" minLength:"1"`
		Model   string `json:"model,omitempty" doc:"LLM model identifier (e.g. claude-sonnet-5-5)"`
		Runtime string `json:"runtime,omitempty" doc:"Adjutant runtime variant (e.g. claude-cli, go-adk)"`
		LeadID  string `json:"lead_id,omitempty" doc:"Agent ID this agent reports to (org hierarchy)"`

		NexusVMID string `json:"nexus_vm_id,omitempty" doc:"Nexus VM the agent runs in; needs org-wide agent:manage"`
		ToolSet   string `json:"tool_set,omitempty" doc:"Tool set whose images the agent runs on; needs org-wide agent:manage"`
		Project   string `json:"project,omitempty" doc:"Name of the project the agent works on; needs agent:manage on the project's team"`
	}
}

type UpdateAgentInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body struct {
		Name    string `json:"name" doc:"Agent name" minLength:"1"`
		TeamID  string `json:"team_id" doc:"Team ID" minLength:"1"`
		Model   string `json:"model,omitempty" doc:"LLM model identifier"`
		Runtime string `json:"runtime,omitempty" doc:"Adjutant runtime variant"`
		// LeadID is tri-state: omitted leaves the existing lead unchanged,
		// "" clears it, and a non-empty value sets it.
		LeadID *string `json:"lead_id,omitempty" doc:"Agent ID this agent reports to; omit to leave unchanged, empty string to clear" required:"false"`
		// NexusVMID is tri-state like LeadID.
		NexusVMID *string `json:"nexus_vm_id,omitempty" doc:"Nexus VM the agent runs in; omit to leave unchanged, empty string to clear; changing it needs org-wide agent:manage" required:"false"`
		// ToolSet is tri-state like LeadID.
		ToolSet *string `json:"tool_set,omitempty" doc:"Tool set whose images the agent runs on, from its next replacement; omit to leave unchanged, empty string to clear; changing it needs org-wide agent:manage" required:"false"`
		// Project is tri-state like LeadID.
		Project *string `json:"project,omitempty" doc:"Name of the project the agent works on; omit to leave unchanged, empty string to clear; setting it needs agent:manage on the project's team" required:"false"`
	}
}

type SetAgentRolesInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body struct {
		Roles []agentRoleEntry `json:"roles" doc:"Role assignments with priority"`
	}
}

type agentRoleEntry struct {
	RoleID   string `json:"role_id" doc:"Role ID" minLength:"1"`
	Priority int    `json:"priority" doc:"Priority (lower = higher precedence)"`
}

type AgentOutput struct {
	Body agentResponse
}

type AgentListOutput struct {
	Body []agentResponse
}

type AgentDetailOutput struct {
	Body agentDetailResponse
}

// MyProvisioningInput carries the optional worker context for
// GET /v1/agents/me/provisioning.
type MyProvisioningInput struct {
	Project  string `query:"project" doc:"Project the worker acts for; must match the caller's lead (<project>-lead)"`
	WorkItem string `query:"work_item" doc:"Flow work item ID (audit/log only)"`
	Model    string `query:"model" doc:"Model the runtime actually runs; selects the memory by its tier and the model-matched base prompts (and their provider when the model is of another provider family). Defaults to the profile's model, then the agent's."`
	// ContextWindow is a string so that an invalid value is a 400, not a 422.
	ContextWindow string `query:"context_window" doc:"Context window in tokens the harness really gets (positive integer); overrides the catalog's for the memory budget"`
}

// AgentProvisioningInput is IDPathInput with the optional model report.
type AgentProvisioningInput struct {
	ID            string `path:"id" doc:"Agent ID"`
	Model         string `query:"model" doc:"Model the runtime actually runs; selects the memory by its tier and the model-matched base prompts (and their provider when the model is of another provider family). Defaults to the profile's model, then the agent's."`
	ContextWindow string `query:"context_window" doc:"Context window in tokens the harness really gets (positive integer); overrides the catalog's for the memory budget"`
}

// provisioningOptions validates the reported model and context window.
func provisioningOptions(model, window string) (ProvisioningOptions, error) {
	opt := ProvisioningOptions{Model: strings.TrimSpace(model)}
	if opt.Model != "" {
		if err := domain.ValidateModelID(opt.Model); err != nil {
			return opt, huma.Error400BadRequest("invalid model: " + err.Error())
		}
	}
	if window = strings.TrimSpace(window); window != "" {
		n, err := strconv.ParseInt(window, 10, 64)
		if err != nil || n <= 0 {
			return opt, huma.Error400BadRequest("context_window must be a positive integer")
		}
		opt.ContextWindow = n
	}
	return opt, nil
}

type ProvisioningOutput struct {
	Body *domain.ProvisioningResponse
}

type agentResponse struct {
	ID                string    `json:"ID" doc:"Agent ID"`
	Name              string    `json:"Name" doc:"Agent name"`
	TeamID            string    `json:"TeamID" doc:"Team ID"`
	Model             string    `json:"Model,omitempty" doc:"LLM model identifier"`
	Runtime           string    `json:"Runtime,omitempty" doc:"Adjutant runtime variant"`
	LeadID            string    `json:"LeadID,omitempty" doc:"Agent ID this agent reports to"`
	NexusVMID         string    `json:"NexusVMID,omitempty" doc:"Nexus VM the agent runs in"`
	ToolSet           string    `json:"ToolSet,omitempty" doc:"Tool set whose images the agent runs on"`
	Project           string    `json:"Project,omitempty" doc:"Project the agent works on"`
	AssignedRole      string    `json:"AssignedRole,omitempty" doc:"Role the agent is filling"`
	CurrentProject    string    `json:"CurrentProject,omitempty" doc:"Project the agent is working on"`
	CurrentWorkflowID string    `json:"CurrentWorkflowID,omitempty" doc:"Flow workflow holding the lease"`
	LeaseExpiresAt    time.Time `json:"LeaseExpiresAt,omitempty" doc:"Lease expiry timestamp"`
	CreatedAt         time.Time `json:"CreatedAt" doc:"Creation timestamp"`
	UpdatedAt         time.Time `json:"UpdatedAt" doc:"Last update timestamp"`

	Switch agentSwitchResponse `json:"Switch" doc:"Whether the agent is switched on"`

	AccessState string `json:"access_state,omitempty" enum:"AGENT_ACCESS_STATE_ACTIVE,AGENT_ACCESS_STATE_DISABLED" doc:"Whether the agent may act; independent of Switch. Only AGENT_ACCESS_STATE_ACTIVE allows it"`
}

// agentSwitchResponse tells tools that act on agents which ones to leave alone.
type agentSwitchResponse struct {
	Enabled   bool       `json:"enabled" doc:"Wanted state; leave an agent alone while it is false"`
	Step      string     `json:"step" enum:"on,queued,draining,stopping,off,resuming,updating,starting,verifying,failed" doc:"Progress; on, off and failed are final. failed: wanted on, but not ready"`
	Now       bool       `json:"now,omitempty" doc:"It is being stopped without waiting for its turn"`
	Error     string     `json:"error,omitempty" doc:"Why the last switch failed, or why this one takes longer"`
	ChangedBy string     `json:"changed_by,omitempty" doc:"Who last switched the agent"`
	ChangedAt *time.Time `json:"changed_at,omitempty" doc:"When; absent if it was never switched"`
}

type agentDetailResponse struct {
	ID                string              `json:"ID" doc:"Agent ID"`
	Name              string              `json:"Name" doc:"Agent name"`
	TeamID            string              `json:"TeamID" doc:"Team ID"`
	Model             string              `json:"Model,omitempty" doc:"LLM model identifier"`
	Runtime           string              `json:"Runtime,omitempty" doc:"Adjutant runtime variant"`
	LeadID            string              `json:"LeadID,omitempty" doc:"Agent ID this agent reports to"`
	NexusVMID         string              `json:"NexusVMID,omitempty" doc:"Nexus VM the agent runs in"`
	ToolSet           string              `json:"ToolSet,omitempty" doc:"Tool set whose images the agent runs on"`
	Project           string              `json:"Project,omitempty" doc:"Project the agent works on"`
	AssignedRole      string              `json:"AssignedRole,omitempty" doc:"Role the agent is filling"`
	CurrentProject    string              `json:"CurrentProject,omitempty" doc:"Project the agent is working on"`
	CurrentWorkflowID string              `json:"CurrentWorkflowID,omitempty" doc:"Flow workflow holding the lease"`
	LeaseExpiresAt    time.Time           `json:"LeaseExpiresAt,omitempty" doc:"Lease expiry timestamp"`
	CreatedAt         time.Time           `json:"CreatedAt" doc:"Creation timestamp"`
	UpdatedAt         time.Time           `json:"UpdatedAt" doc:"Last update timestamp"`
	Roles             []agentRoleResponse `json:"roles" doc:"Assigned roles"`
	Switch            agentSwitchResponse `json:"Switch" doc:"Whether the agent is switched on"`
	AccessState       string              `json:"access_state,omitempty" enum:"AGENT_ACCESS_STATE_ACTIVE,AGENT_ACCESS_STATE_DISABLED" doc:"Whether the agent may act; independent of Switch. Only AGENT_ACCESS_STATE_ACTIVE allows it"`
}

type agentRoleResponse struct {
	AgentID  string `json:"AgentID" doc:"Agent ID"`
	RoleID   string `json:"RoleID" doc:"Role ID"`
	Priority int    `json:"Priority" doc:"Priority ordering"`
}

type AgentRoleListOutput struct {
	Body []agentRoleResponse
}

// --- tasks ---

type TeamTasksPathInput struct {
	ID string `path:"id" doc:"Team ID"`
}

type CreateTaskInput struct {
	Body struct {
		TeamID      string `json:"team_id" doc:"Team ID" minLength:"1"`
		AgentID     string `json:"agent_id,omitempty" doc:"Assigned agent ID"`
		Title       string `json:"title" doc:"Task title" minLength:"1"`
		Description string `json:"description,omitempty" doc:"Task description"`
		Status      string `json:"status,omitempty" doc:"Status: pending, in_progress, completed" enum:"pending,in_progress,completed"`
		FlowTaskRef string `json:"flow_task_ref,omitempty" doc:"Free-form reference to the originating Flow workflow task"`
	}
}

type UpdateTaskInput struct {
	ID   string `path:"id" doc:"Task ID"`
	Body struct {
		Title       string `json:"title,omitempty" doc:"Task title"`
		Description string `json:"description,omitempty" doc:"Task description"`
		Status      string `json:"status,omitempty" doc:"Status: pending, in_progress, completed" enum:"pending,in_progress,completed"`
		AgentID     string `json:"agent_id" doc:"Assigned agent ID (empty to unassign)"`
		FlowTaskRef string `json:"flow_task_ref,omitempty" doc:"Free-form reference to the originating Flow workflow task (empty to clear)"`
	}
}

type TaskOutput struct {
	Body taskResponse
}

type TaskListOutput struct {
	Body []taskResponse
}

type taskResponse struct {
	ID          string    `json:"ID" doc:"Task ID"`
	TeamID      string    `json:"TeamID" doc:"Team ID"`
	AgentID     string    `json:"AgentID" doc:"Assigned agent ID"`
	Title       string    `json:"Title" doc:"Task title"`
	Description string    `json:"Description" doc:"Task description"`
	Status      string    `json:"Status" doc:"Task status"`
	FlowTaskRef string    `json:"FlowTaskRef,omitempty" doc:"Free-form reference to the originating Flow workflow task"`
	CreatedAt   time.Time `json:"CreatedAt" doc:"Creation timestamp"`
	UpdatedAt   time.Time `json:"UpdatedAt" doc:"Last update timestamp"`
}

// --- permissions ---

type SetAgentPermissionsInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body struct {
		Permissions []permissionEntry `json:"permissions" doc:"Permission grants"`
	}
}

type permissionEntry struct {
	Permission  string `json:"permission" doc:"Permission name" minLength:"1"`
	ScopeTeamID string `json:"scope_team_id,omitempty" doc:"Team scope (empty = global)"`
}

type PermissionsOutput struct {
	Body []permissionResponse
}

type permissionResponse struct {
	AgentID      string `json:"AgentID" doc:"Agent ID"`
	PermissionID string `json:"PermissionID" doc:"Permission name"`
	ScopeTeamID  string `json:"ScopeTeamID" doc:"Team scope (empty = global)"`
}

// -- Permission Entities --

type ListPermissionsOutput struct {
	Body []permissionEntityResponse
}

type permissionEntityResponse struct {
	ID   string `json:"ID" doc:"Permission ID"`
	Name string `json:"Name" doc:"Permission name"`
}

type CreatePermissionInput struct {
	Body struct {
		Name string `json:"name" doc:"Permission name" minLength:"1"`
	}
}

type CreatePermissionOutput struct {
	Body permissionEntityResponse
}

// --- API keys ---

// CreateAPIKeyInput reads a workfort.hive.v1 CreateApiKeyRequest.
type CreateAPIKeyInput struct {
	Body createAPIKeyBody
}

type createAPIKeyBody struct {
	protoBody[hivev1.CreateApiKeyRequest, *hivev1.CreateApiKeyRequest]
}

func (createAPIKeyBody) Schema(huma.Registry) *huma.Schema {
	s := requireProps(protoSchema(&hivev1.CreateApiKeyRequest{}), "name", "principal")
	s.Properties["name"].Description = "Descriptive name for the API key"
	s.Properties["principal"].Description = "Target principal (username or agent name)"
	s.Properties["scopes"].Description = "Optional capability scopes (empty = unscoped; narrows policy)"
	s.Properties["expires_at"].Description = "Optional RFC3339 expiration timestamp"
	s.Properties["runtime"].Description = "Adjutant runtime variant to save on the principal's agent; only for local workers in local mode. Omitted or blank keeps the stored one"
	return s
}

type ListAPIKeysInput struct {
	Principal string `query:"principal" doc:"Filter API keys by principal"`
}

// APIKeyFields is the metadata of an API key, never the key itself. It is
// exported because Huma drops the fields of an unexported struct embedded in a
// top-level response body.
type APIKeyFields struct {
	ID         string     `json:"id" doc:"API key ID"`
	Name       string     `json:"name" doc:"Descriptive name"`
	Principal  string     `json:"principal" doc:"Bound principal"`
	KeyPrefix  string     `json:"key_prefix" doc:"Non-secret display prefix"`
	Scopes     []string   `json:"scopes" doc:"Capability scopes (empty = unscoped)"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty" doc:"Optional expiration timestamp"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty" doc:"Revocation timestamp if revoked"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty" doc:"Approximate last use timestamp"`
	CreatedAt  time.Time  `json:"created_at" doc:"Creation timestamp"`
}

type apiKeyResponse struct {
	APIKeyFields
}

type createAPIKeyResponse struct {
	APIKeyFields
	Key string `json:"key" doc:"Plaintext API key (returned once on creation)"`
}

type APIKeyOutput struct {
	Body apiKeyResponse
}

type APIKeyListOutput struct {
	Body []apiKeyResponse
}

type CreateAPIKeyOutput struct {
	Body createAPIKeyResponse
}

// --- base prompts ---

type CreateBasePromptInput struct {
	IfMatch string `header:"If-Match" doc:"Refused with 400: a new base prompt has no revision"`
	Body    struct {
		Name            string `json:"name" doc:"Unique profile name" minLength:"1"`
		ProviderPattern string `json:"provider_pattern,omitempty" doc:"Case-insensitive glob(s) on the inferred provider (anthropic, google, openai); '|' separates alternatives; empty matches all"`
		RuntimePattern  string `json:"runtime_pattern,omitempty" doc:"Case-insensitive glob(s) on the agent runtime; empty matches all"`
		ModelPattern    string `json:"model_pattern,omitempty" doc:"Case-insensitive glob(s) on the agent model; empty matches all"`
		Priority        *int   `json:"priority,omitempty" doc:"Lower values are emitted first (default 100)"`
		Enabled         *bool  `json:"enabled,omitempty" doc:"Whether the profile is active (default true)"`
		Content         string `json:"content" doc:"Markdown prompt content" minLength:"1"`
		TeamID          string `json:"team_id,omitempty" doc:"Limit the profile to members of this team; empty = system-level"`
		BaseRevision    *int   `json:"base_revision,omitempty" doc:"Refused with 400: a new base prompt has no revision"`
	}
}

type UpdateBasePromptInput struct {
	ID      string `path:"id" doc:"Base prompt ID"`
	IfMatch string `header:"If-Match" doc:"Revision the base prompt must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to write in any case"`
	Body    struct {
		Name            *string `json:"name,omitempty" doc:"Unique profile name" minLength:"1"`
		ProviderPattern *string `json:"provider_pattern,omitempty" doc:"Provider glob(s)"`
		RuntimePattern  *string `json:"runtime_pattern,omitempty" doc:"Runtime glob(s)"`
		ModelPattern    *string `json:"model_pattern,omitempty" doc:"Model glob(s)"`
		Priority        *int    `json:"priority,omitempty" doc:"Ordering priority"`
		Enabled         *bool   `json:"enabled,omitempty" doc:"Whether the profile is active"`
		Content         *string `json:"content,omitempty" doc:"Markdown prompt content" minLength:"1"`
		TeamID          *string `json:"team_id,omitempty" doc:"Move the profile to this team; empty string makes it system-level"`
		// BaseRevision is nil when omitted; 0 is not.
		BaseRevision *int `json:"base_revision,omitempty" doc:"Revision the change is based on, with the same meaning as If-Match; 409 when it is not current, 400 when the two differ"`
	}
}

type DeleteBasePromptInput struct {
	ID      string `path:"id" doc:"Base prompt ID"`
	IfMatch string `header:"If-Match" doc:"Revision the base prompt must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to delete in any case"`
}

type ListBasePromptsInput struct {
	TeamID string `query:"team_id" doc:"Only profiles of this team"`
}

type BasePromptOutput struct {
	ETag     string `header:"ETag" doc:"Revision of the base prompt, for If-Match"`
	Revision int    `header:"X-Base-Prompt-Revision" doc:"Revision of the base prompt"`
	Body     basePromptResponse
}

type BasePromptListOutput struct {
	Body []basePromptResponse
}

type basePromptResponse struct {
	ID              string    `json:"id" doc:"Base prompt ID"`
	Name            string    `json:"name" doc:"Unique profile name"`
	ProviderPattern string    `json:"provider_pattern" doc:"Provider glob(s)"`
	RuntimePattern  string    `json:"runtime_pattern" doc:"Runtime glob(s)"`
	ModelPattern    string    `json:"model_pattern" doc:"Model glob(s)"`
	Priority        int       `json:"priority" doc:"Ordering priority (lower first)"`
	Enabled         bool      `json:"enabled" doc:"Whether the profile is active"`
	Content         string    `json:"content" doc:"Markdown prompt content"`
	TeamID          string    `json:"team_id,omitempty" doc:"Owning team ID (absent for system-level profiles)"`
	CreatedAt       time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt       time.Time `json:"updated_at" doc:"Last update timestamp"`
	Revision        int       `json:"revision" doc:"Starts at 1 and goes up with every change"`
	UpdatedBy       string    `json:"updated_by" doc:"Who created it or last changed it; empty when that was before Hive kept it"`
}
