// SPDX-License-Identifier: Apache-2.0
package client

import "time"

// Team is an organisational unit returned by the Teams endpoints.
type Team struct {
	ID   string `json:"ID"`
	Name string `json:"Name"`
	// Slug is the immutable cross-service identifier; it is never reused.
	Slug           string `json:"Slug"`
	DisplayName    string `json:"DisplayName"`
	SharkfinHandle string `json:"SharkfinHandle"`
	// RolesLocked is true when the team's roles are locked.
	RolesLocked bool `json:"roles_locked"`
	// Memory is the team's memory switch: "enabled" or "disabled".
	Memory string `json:"memory,omitempty"`
	// OrgMemory says whether agents whose primary team it is get organization
	// memory: OrgMemoryFull or OrgMemoryNone. Empty from an older Hive. Rely
	// on the restriction only when WithoutOrgMemory is true.
	OrgMemory string    `json:"org_memory,omitempty"`
	CreatedAt time.Time `json:"CreatedAt"`
	UpdatedAt time.Time `json:"UpdatedAt"`
}

// Values of Team.OrgMemory.
const (
	OrgMemoryFull = "full"
	OrgMemoryNone = "none"
)

// WithoutOrgMemory reports whether the team is known to keep organization
// memory from its agents. Check it on the answer of GetTeam before adding
// agents that must not get it: an older Hive may ignore OrgMemory in a request
// and still answer with success.
func (t Team) WithoutOrgMemory() bool { return t.OrgMemory == OrgMemoryNone }

// CreateTeamInput holds the fields of a new team. An empty Slug or DisplayName
// is derived from Name.
type CreateTeamInput struct {
	Name           string `json:"name"`
	Slug           string `json:"slug,omitempty"`
	DisplayName    string `json:"display_name,omitempty"`
	SharkfinHandle string `json:"sharkfin_handle,omitempty"`
	// OrgMemory is OrgMemoryFull or OrgMemoryNone; empty means OrgMemoryFull.
	// See Team.WithoutOrgMemory.
	OrgMemory string `json:"org_memory,omitempty"`
}

// UpdateTeamInput changes the fields that are set; nil leaves a field
// unchanged and a pointer to "" clears SharkfinHandle.
type UpdateTeamInput struct {
	Name           *string `json:"name,omitempty"`
	DisplayName    *string `json:"display_name,omitempty"`
	SharkfinHandle *string `json:"sharkfin_handle,omitempty"`
	RolesLocked    *bool   `json:"roles_locked,omitempty"`
	// Memory sets the team's memory switch: "enabled" or "disabled".
	Memory *string `json:"memory,omitempty"`
	// OrgMemory is OrgMemoryFull or OrgMemoryNone. Going back to OrgMemoryFull
	// needs team:manage for all teams.
	OrgMemory *string `json:"org_memory,omitempty"`
}

// DirectoryMember is an effective team member. Kind is "agent" (Principal is
// the agent ID, not its name) or "user" (Principal is the OIDC sub).
type DirectoryMember struct {
	Kind          string `json:"kind"`
	Principal     string `json:"principal"`
	Username      string `json:"username"`
	CanHoldHandle bool   `json:"can_hold_handle"`
}

// TeamMember is a DirectoryMember as listed for one team. Explicit is false
// when the member only comes from the agent's primary team.
type TeamMember struct {
	DirectoryMember
	Explicit bool `json:"explicit"`
}

// DirectoryTeamMember is a DirectoryMember as listed in the TeamDirectory.
type DirectoryTeamMember struct {
	DirectoryMember
	// RoleIDs are the sorted IDs of the exact roles (no parent roles) that a
	// "user" member holds, directly or through any live team, so they are the
	// same on every team entry of that person. Empty for agents and for people
	// without roles.
	RoleIDs []string `json:"role_ids,omitempty"`
}

// DirectoryTeam is one team of the TeamDirectory.
type DirectoryTeam struct {
	ID             string                `json:"id"`
	Slug           string                `json:"slug"`
	DisplayName    string                `json:"display_name"`
	SharkfinHandle *string               `json:"sharkfin_handle"`
	Members        []DirectoryTeamMember `json:"members"`
	// Projects the team owns, ordered by name; empty when it owns none.
	Projects []DirectoryProject `json:"projects"`
}

// DirectoryProject is one project owned by a DirectoryTeam. Match projects by
// ID only: the name can change.
type DirectoryProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TeamDirectory lists all live teams ordered by slug. ETag is opaque: compare
// it for equality only. TeamCount is the number of entries in Teams; the
// server always sends it, also when 0.
type TeamDirectory struct {
	ETag      string          `json:"etag"`
	TeamCount int             `json:"team_count"`
	Teams     []DirectoryTeam `json:"teams"`
}

// Role is a capability definition with optional single-parent inheritance.
type Role struct {
	ID       string `json:"ID"`
	Name     string `json:"Name"`
	ParentID string `json:"ParentID"` // empty string when no parent
	// Builtin is true for a role that ships inside Hive (read-only; create a
	// child role to customise it). BuiltinVersion is its bundle version.
	Builtin        bool `json:"builtin"`
	BuiltinVersion int  `json:"builtin_version"`
	// OwnerTeamID is the team that owns the role ("" without an owner).
	OwnerTeamID string `json:"owner_team_id"`
	// Lock is "inherit", "locked" or "unlocked". Locked says whether writes
	// need role:lock now, and LockedReason why.
	Lock         string    `json:"lock"`
	Locked       bool      `json:"locked"`
	LockedReason string    `json:"locked_reason"`
	CreatedAt    time.Time `json:"CreatedAt"`
	UpdatedAt    time.Time `json:"UpdatedAt"`
}

// Agent is a provisioned identity belonging to one team.
type Agent struct {
	ID        string `json:"ID"`
	Name      string `json:"Name"`
	TeamID    string `json:"TeamID"`
	Model     string `json:"Model,omitempty"`
	Runtime   string `json:"Runtime,omitempty"`
	LeadID    string `json:"LeadID,omitempty"`
	NexusVMID string `json:"NexusVMID,omitempty"`
	ToolSet   string `json:"ToolSet,omitempty"`
	// Project names the project the agent works on; empty for none.
	Project           string    `json:"Project,omitempty"`
	AssignedRole      string    `json:"AssignedRole,omitempty"`
	CurrentProject    string    `json:"CurrentProject,omitempty"`
	CurrentWorkflowID string    `json:"CurrentWorkflowID,omitempty"`
	LeaseExpiresAt    time.Time `json:"LeaseExpiresAt,omitempty"`
	CreatedAt         time.Time `json:"CreatedAt"`
	UpdatedAt         time.Time `json:"UpdatedAt"`
	// Switch is nil when the server is too old to switch agents.
	Switch *AgentSwitch `json:"Switch,omitempty"`
	// AccessState says whether the agent may act, whatever Switch says. Only
	// AgentAccessActive allows it; "" (an older server) doesn't.
	AccessState string `json:"access_state,omitempty"`
}

// The access states of an agent (workfort.hive.v1.AgentAccessState).
const (
	AgentAccessActive   = "AGENT_ACCESS_STATE_ACTIVE"
	AgentAccessDisabled = "AGENT_ACCESS_STATE_DISABLED"
)

// AgentAccess is the answer of SetAgentAccess: the state after the change, and
// who made it.
type AgentAccess struct {
	AgentID     string     `json:"agent_id"`
	AccessState string     `json:"access_state"`
	Reason      string     `json:"reason,omitempty"`
	ChangedBy   string     `json:"changed_by,omitempty"`
	ChangedAt   *time.Time `json:"changed_at,omitempty"`
}

// AgentSwitch tells whether an agent is switched on. Enabled is the wanted
// state; leave the agent's VM alone while it is false. Step is queued,
// draining, stopping, resuming, updating, starting or verifying, or finally on,
// off or failed (wanted on, but not ready).
type AgentSwitch struct {
	Enabled bool   `json:"enabled"`
	Step    string `json:"step"`
	// Now means that it is being stopped without waiting for its turn.
	Now bool `json:"now,omitempty"`
	// Error says why the last switch failed, or why this one takes longer.
	Error     string     `json:"error,omitempty"`
	ChangedBy string     `json:"changed_by,omitempty"`
	ChangedAt *time.Time `json:"changed_at,omitempty"`
}

// AgentRole links an agent to a role with a priority ordering.
type AgentRole struct {
	AgentID  string `json:"AgentID"`
	RoleID   string `json:"RoleID"`
	Priority int    `json:"Priority"`
}

// AgentWithRoles is the response from GET /v1/agents/:id — the agent record
// plus its current role assignments.
type AgentWithRoles struct {
	Agent
	Roles []AgentRole `json:"roles"`
}

// Document holds markdown content attached to a role, an agent, a team, a
// project or the organization.
type Document struct {
	ID      string `json:"ID"`
	Kind    string `json:"Kind"` // "role", "memory", "team_memory", "org_memory" or "project_memory"
	Title   string `json:"Title"`
	Content string `json:"Content"`
	RoleID  string `json:"RoleID"`           // set when Kind == "role"
	AgentID string `json:"AgentID"`          // set when Kind == "memory"
	TeamID  string `json:"TeamID,omitempty"` // set when Kind == "team_memory"
	// ProjectID is set when Kind == "project_memory".
	ProjectID string `json:"ProjectID,omitempty"`
	// AuthorID and UpdatedBy are the callers who created and last changed a
	// shared (organization, team or project) memory document.
	AuthorID  string `json:"AuthorID,omitempty"`
	UpdatedBy string `json:"UpdatedBy,omitempty"`
	// Load is "always" (provisioned) or "reference" (left out of
	// provisioning, only counted; found with SearchMemory). Older servers
	// leave it empty, which means always.
	Load string `json:"Load,omitempty"`
	// GivenBy names the person who gave the rule the document holds; memory
	// reviews never delete such a rule on their own judgment.
	GivenBy string `json:"GivenBy,omitempty"`
	// PromotedFrom lists the lower-level documents a promoted rule was made
	// from.
	PromotedFrom []MemorySource `json:"PromotedFrom,omitempty"`
	// Revision is the number of the document's latest version, for
	// WithBaseRevision and IfDocumentRevision. Older servers leave it 0.
	Revision  int       `json:"Revision,omitempty"`
	CreatedAt time.Time `json:"CreatedAt"`
	UpdatedAt time.Time `json:"UpdatedAt"`
}

// MemorySource is a lower-level memory document a promoted rule was made
// from.
type MemorySource struct {
	DocumentID string `json:"document_id"`
	Level      string `json:"level"` // agent, team or project
	OwnerID    string `json:"owner_id"`
}

// MemoryReview is the memory a reviewer at one level sees: the level's own
// memory, then the levels below it.
type MemoryReview struct {
	Level     string                 `json:"level"`
	OwnerID   string                 `json:"owner_id"`
	OwnerName string                 `json:"owner_name"`
	Documents []MemoryReviewDocument `json:"documents"`
	// Unreadable counts documents in scope the caller may not read.
	Unreadable int `json:"unreadable"`
}

// MemoryReviewDocument is one document of a MemoryReview.
type MemoryReviewDocument struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Level        string         `json:"level"`
	OwnerID      string         `json:"owner_id"`
	OwnerName    string         `json:"owner_name"`
	Load         string         `json:"load"`
	GivenBy      string         `json:"given_by,omitempty"`
	PromotedFrom []MemorySource `json:"promoted_from,omitempty"`
	AuthorID     string         `json:"author_id,omitempty"`
	UpdatedBy    string         `json:"updated_by,omitempty"`
	UpdatedAt    time.Time      `json:"updated_at"`
	Content      string         `json:"content,omitempty"`
}

// DocumentRevision is one version of a document.
type DocumentRevision struct {
	DocumentID string `json:"DocumentID"`
	Number     int    `json:"Number"` // 1, 2, 3... per document
	Kind       string `json:"Kind"`
	// OwnerID is the owning role, agent, team or project, depending on Kind;
	// empty for "org_memory".
	OwnerID string `json:"OwnerID,omitempty"`
	Title   string `json:"Title"`
	// Content is set by GetDocumentRevision only.
	Content string `json:"Content,omitempty"`
	Load    string `json:"Load"`
	// Action is "create", "update", "delete", "restore", "import" or
	// "baseline" (the content when Hive started to keep versions).
	Action    string    `json:"Action"`
	Actor     string    `json:"Actor"`
	CreatedAt time.Time `json:"CreatedAt"`
	// Purged is true when the title and content were removed for good; such
	// a version cannot be restored.
	Purged   bool       `json:"Purged,omitempty"`
	PurgedAt *time.Time `json:"PurgedAt,omitempty"`
	PurgedBy string     `json:"PurgedBy,omitempty"`
}

// PurgeTarget says whose versions a purge covers: set exactly one field.
type PurgeTarget struct {
	Document string `json:"document,omitempty"`
	Agent    string `json:"agent,omitempty"`
	Team     string `json:"team,omitempty"`
	Project  string `json:"project,omitempty"`
	Role     string `json:"role,omitempty"`
	Org      bool   `json:"org,omitempty"`
}

// PurgeRevisionsRequest purges old versions. Set Target and exactly one of
// Before, KeepLast (at least 1) or Revisions (of one document). The current
// version of an existing document is never purged.
type PurgeRevisionsRequest struct {
	Target    PurgeTarget `json:"target"`
	Before    *time.Time  `json:"before,omitempty"`
	KeepLast  int         `json:"keep_last,omitempty"`
	Revisions []int       `json:"revisions,omitempty"`
	Reason    string      `json:"reason,omitempty"`
	// DryRun counts what would be purged without changing anything.
	DryRun bool `json:"dry_run,omitempty"`
}

// PurgeResult counts purged versions.
type PurgeResult struct {
	Documents int  `json:"Documents"`
	Revisions int  `json:"Revisions"`
	DryRun    bool `json:"DryRun"`
}

// DocumentRevisionPage is a page of document versions, newest first.
type DocumentRevisionPage struct {
	Revisions []DocumentRevision `json:"Revisions"`
	// NextBefore is the Before of the next page, 0 on the last one.
	NextBefore int `json:"NextBefore,omitempty"`
}

// DeletedDocument is a deleted document, as its deleting version says.
type DeletedDocument struct {
	DocumentID string `json:"DocumentID"`
	Kind       string `json:"Kind"`
	OwnerID    string `json:"OwnerID,omitempty"`
	// OwnerExists is false when the owner is gone too: the document cannot be
	// restored.
	OwnerExists bool      `json:"OwnerExists"`
	Title       string    `json:"Title"`
	Load        string    `json:"Load"`
	Number      int       `json:"Number"`
	DeletedAt   time.Time `json:"DeletedAt"`
	DeletedBy   string    `json:"DeletedBy"`
	Purged      bool      `json:"Purged,omitempty"`
}

// DeletedDocumentPage is a page of deleted documents, newest deletion first.
type DeletedDocumentPage struct {
	Documents []DeletedDocument `json:"Documents"`
	// NextCursor is the Cursor of the next page, 0 on the last one.
	NextCursor int `json:"NextCursor,omitempty"`
}

// MemorySearchResult is a memory document matching a search, without its
// content.
type MemorySearchResult struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Level     string    `json:"level"`    // org, team, project or agent
	OwnerID   string    `json:"owner_id"` // empty for org
	Load      string    `json:"load"`
	Snippet   string    `json:"snippet"` // matched words in **bold**
	UpdatedAt time.Time `json:"updated_at"`
}

// ProvisioningReferenceCounts counts the reference memory documents a
// provisioning response leaves out, per level (Memory is the agent's own).
type ProvisioningReferenceCounts struct {
	Org     int `json:"org"`
	Team    int `json:"team"`
	Project int `json:"project"`
	Memory  int `json:"memory"`
}

// Task is a work item belonging to a team, optionally assigned to an agent.
type Task struct {
	ID          string    `json:"ID"`
	TeamID      string    `json:"TeamID"`
	AgentID     string    `json:"AgentID"` // empty if unassigned
	Title       string    `json:"Title"`
	Description string    `json:"Description"`
	Status      string    `json:"Status"`                // "pending", "in_progress", "completed"
	FlowTaskRef string    `json:"FlowTaskRef,omitempty"` // free-form Flow workflow task reference
	CreatedAt   time.Time `json:"CreatedAt"`
	UpdatedAt   time.Time `json:"UpdatedAt"`
}

// AgentPermission grants a named permission to an agent, optionally scoped to
// a team. ScopeTeamID is empty for global grants.
type AgentPermission struct {
	AgentID      string `json:"AgentID"`
	PermissionID string `json:"PermissionID"`
	ScopeTeamID  string `json:"ScopeTeamID"`
}

// HealthCheckResult is a single named health check result.
type HealthCheckResult struct {
	Name     string `json:"name"`
	Severity string `json:"severity"` // "ok", "warning", "error"
	Message  string `json:"message,omitempty"`
}

// HealthReport is returned by GET /v1/health.
type HealthReport struct {
	Status string              `json:"status"` // "healthy", "degraded", "unhealthy"
	Checks []HealthCheckResult `json:"checks"`
}

// APIKey describes a scoped Hive API key without sensitive hash material.
type APIKey struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Principal  string     `json:"principal"`
	KeyPrefix  string     `json:"key_prefix"`
	Scopes     []string   `json:"scopes"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// CreateAPIKeyInput configures POST /v1/api-keys.
type CreateAPIKeyInput struct {
	Name      string     `json:"name"`
	Principal string     `json:"principal"`
	Scopes    []string   `json:"scopes,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// Runtime is saved on the principal's agent. The server refuses it unless
	// it runs in local mode and Principal is a local worker.
	Runtime string `json:"runtime,omitempty"`
}

// CreateAPIKeyResponse is returned once on API key creation and includes Key.
type CreateAPIKeyResponse struct {
	APIKey
	Key string `json:"key"`
}

// AgentIdentity is the caller identity block inside ProvisioningResponse.
type AgentIdentity struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	TeamID   string `json:"team_id"`
	Model    string `json:"model,omitempty"`
	Runtime  string `json:"runtime,omitempty"`
	Provider string `json:"provider,omitempty"`
	LeadID   string `json:"lead_id,omitempty"`
	// Project is the name of the agent's project, if any.
	Project string `json:"project,omitempty"`
}

// ProvisioningBasePrompt is a matched base_prompts profile in a
// provisioning response, in priority order. Team-scoped prompts get a Priority
// above every system-level one, so it can differ from BasePrompt.Priority.
type ProvisioningBasePrompt struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Priority int    `json:"priority"`
	Content  string `json:"content"`
}

// CurrentAssignment is the active workflow lease returned in ProvisioningResponse.
type CurrentAssignment struct {
	Role           string    `json:"role"`
	Project        string    `json:"project"`
	WorkflowID     string    `json:"workflow_id"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
}

// ProvisioningChainEntry is one role in an inheritance chain (leaf to root).
type ProvisioningChainEntry struct {
	Role      string     `json:"role"`
	Documents []Document `json:"documents"`
}

// ProvisioningRoleGroup holds a single role assignment's inheritance chain.
type ProvisioningRoleGroup struct {
	Priority int                      `json:"priority"`
	Chain    []ProvisioningChainEntry `json:"chain"`
}

// Handoff is the single-slot note an agent leaves for its next session.
type Handoff struct {
	AgentID   string    `json:"agent_id"`
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updated_at"`
	// NoteVersion names the write that saved the note; DeleteHandoffVersion
	// needs it. Empty: saved without a valid proof, so no session will get it.
	NoteVersion string `json:"note_version,omitempty"`
}

// ProvisioningHandoff is the pending handoff in a provisioning response.
type ProvisioningHandoff struct {
	AgentID   string    `json:"agent_id,omitempty"`
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updated_at"`
	// NoteVersion is Handoff.NoteVersion. Empty from older servers.
	NoteVersion string `json:"note_version,omitempty"`
}

// ProvisioningResponse is returned by GET /v1/agents/me/provisioning and
// GET /v1/agents/{id}/provisioning.
type ProvisioningResponse struct {
	Agent             AgentIdentity            `json:"agent"`
	CurrentAssignment *CurrentAssignment       `json:"current_assignment,omitempty"`
	BasePrompts       []ProvisioningBasePrompt `json:"base_prompts"`
	Roles             []ProvisioningRoleGroup  `json:"roles"`
	// OrgMemory is the memory shared by every agent, most recently updated
	// first. Render the levels in the order org, team, project, agent.
	OrgMemory []Document `json:"org_memory,omitempty"`
	// TeamMemory is the shared memory of the agent's primary team, most
	// recently updated first.
	TeamMemory []Document `json:"team_memory,omitempty"`
	// ProjectMemory is the shared memory of the agent's project (and of the
	// project of its current assignment), most recently updated first.
	ProjectMemory []Document `json:"project_memory,omitempty"`
	Memory        []Document `json:"memory"`
	// ReferenceCounts counts the reference memory documents left out of the
	// levels above; search or fetch them on demand.
	ReferenceCounts ProvisioningReferenceCounts `json:"reference_counts"`
	// MemoryDisabled is true when the agent's team or project has its memory
	// switch off: no memory at any level and no reference counts. Leave
	// memory guidance out of the prompt.
	MemoryDisabled bool `json:"memory_disabled,omitempty"`
	// Model, Tier, ContextWindow, MemoryBudgetTokens, MemoryTokens and
	// ScaffoldDropped say how memory was selected: for this model (the
	// reported one, else the profile's), of this tier (frontier, standard or
	// basic), within this budget of estimated tokens. ScaffoldDropped lists
	// scaffold documents left out to stay within the budget (counted as
	// reference). Older servers leave them empty.
	Model              string   `json:"model,omitempty"`
	Tier               string   `json:"tier,omitempty"`
	ContextWindow      int64    `json:"context_window,omitempty"`
	MemoryBudgetTokens int64    `json:"memory_budget_tokens,omitempty"`
	MemoryTokens       int64    `json:"memory_tokens,omitempty"`
	ScaffoldDropped    []string `json:"scaffold_dropped,omitempty"`
	// Profile is the resolved worker profile; nil when none resolves (the
	// runtime keeps its env-based configuration).
	Profile *ResolvedProfile `json:"profile,omitempty"`
	// Handoff is the note the agent saved before its last restart. Absent
	// when there is none.
	Handoff *ProvisioningHandoff `json:"handoff,omitempty"`
	// HandoffContextRef is SECRET: send it back only in PutHandoffWithProof. Keep
	// the value the session booted with; never log it or pass it as an argument.
	// Absent from older servers.
	HandoffContextRef string `json:"handoff_context_ref,omitempty"`
	// ShutdownHandoffPrompt is the prompt to give the agent before a planned
	// restart. Absent when the bp_shutdown_handoff base prompt is missing or
	// disabled.
	ShutdownHandoffPrompt string `json:"shutdown_handoff_prompt,omitempty"`
	// Wakeable is true only when POST /v1/agents/{id}/wake could bring the
	// agent back after its VM stops (switched on, a usable wake spec, a
	// configured wake backend). Holds are left out: they are temporary. A
	// runner sleeps only when it is true; older servers leave it false.
	Wakeable bool `json:"wakeable"`
	// WakeBlocker says why the agent is not wakeable: switched_off,
	// no_wake_spec, no_node_url, backend_unconfigured or spec_not_wakeable.
	// Empty when Wakeable.
	WakeBlocker string `json:"wake_blocker"`
	// AgentPause is the agent's pause at boot. Absent from older servers.
	AgentPause *AgentPause `json:"agent_pause,omitempty"`
}

// PolicyGroup is a DB-backed authorization group (referenced as group:<name>).
type PolicyGroup struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Protected   bool       `json:"protected"`
	Members     []string   `json:"members"`
	CreatedAt   *time.Time `json:"created_at,omitempty"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty"`
}

// PolicyRule grants capabilities on matching teams to matching principals.
type PolicyRule struct {
	ID           string     `json:"id,omitempty"`
	Team         string     `json:"team"`
	Principals   []string   `json:"principals"`
	Capabilities []string   `json:"capabilities"`
	Description  string     `json:"description,omitempty"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
}

// Policy is the active authorization policy returned by GET /v1/policy.
type Policy struct {
	Source          string        `json:"source"`
	Revision        int64         `json:"revision"`
	BootstrapAdmins []string      `json:"bootstrap_admins"`
	Groups          []PolicyGroup `json:"groups"`
	Rules           []PolicyRule  `json:"rules"`
}

// PolicyEvaluateInput is the body for POST /v1/policy/evaluate.
type PolicyEvaluateInput struct {
	Subject  string   `json:"subject,omitempty"`
	Username string   `json:"username"`
	Groups   []string `json:"groups,omitempty"`
	// AuthMethod ("oidc", "oidc_agent", "mtls", "api_key") lets typed principals
	// ("user:x", "agent:x") match; empty matches bare principals only.
	AuthMethod string `json:"auth_method,omitempty"`
	Capability string `json:"capability"`
	Team       string `json:"team,omitempty"`
	CallerTeam string `json:"caller_team,omitempty"`
}

// PolicyDecision is returned by POST /v1/policy/evaluate.
type PolicyDecision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// CreatePolicyGroupInput is the body for POST /v1/policy/groups.
type CreatePolicyGroupInput struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Protected   bool     `json:"protected,omitempty"`
	Members     []string `json:"members,omitempty"`
}

// UpdatePolicyGroupInput is the body for PUT /v1/policy/groups/{name}.
type UpdatePolicyGroupInput struct {
	Description *string `json:"description,omitempty"`
	Protected   *bool   `json:"protected,omitempty"`
}

// PolicyRuleInput is the body for creating or replacing a policy rule.
type PolicyRuleInput struct {
	Team         string   `json:"team"`
	Principals   []string `json:"principals"`
	Capabilities []string `json:"capabilities"`
	Description  string   `json:"description,omitempty"`
}

// PolicyImportInput is the body for POST /v1/policy/import.
type PolicyImportInput struct {
	Document string `json:"document"`
	Tests    string `json:"tests,omitempty"`
	Replace  bool   `json:"replace,omitempty"`
	DryRun   bool   `json:"dry_run,omitempty"`
}

// PolicyParityCase is a single authorization question in a parity check.
type PolicyParityCase struct {
	Name       string   `json:"name,omitempty"`
	Subject    string   `json:"subject,omitempty"`
	Username   string   `json:"username,omitempty"`
	Groups     []string `json:"groups,omitempty"`
	AuthMethod string   `json:"auth_method,omitempty"`
	Capability string   `json:"capability"`
	Team       string   `json:"team"`
	CallerTeam string   `json:"caller_team,omitempty"`
}

// PolicyParityMismatch is a case decided differently by the file and DB policy.
type PolicyParityMismatch struct {
	Case PolicyParityCase `json:"case"`
	Want bool             `json:"want"`
	Got  bool             `json:"got"`
}

// PolicyImportResult is returned by POST /v1/policy/import.
type PolicyImportResult struct {
	Applied        bool                   `json:"applied"`
	DryRun         bool                   `json:"dry_run"`
	Revision       int64                  `json:"revision"`
	Groups         int                    `json:"groups"`
	Rules          int                    `json:"rules"`
	CasesChecked   int                    `json:"cases_checked"`
	Mismatches     []PolicyParityMismatch `json:"mismatches"`
	TestFailures   []string               `json:"test_failures"`
	StructuralDiff []string               `json:"structural_diff"`
}

// LoadedDocument is a document version provisioning served to an agent.
type LoadedDocument struct {
	DocumentID string `json:"DocumentID"`
	Number     int    `json:"Number"`
	Kind       string `json:"Kind,omitempty"`
	// Title is empty when the version was purged.
	Title string `json:"Title,omitempty"`
	// HasContent is false for a purged version.
	HasContent bool `json:"HasContent"`
}

// LoadedDocuments is what an agent had loaded at a time.
type LoadedDocuments struct {
	AgentID    string           `json:"AgentID"`
	At         time.Time        `json:"At"`
	RecordedAt time.Time        `json:"RecordedAt"`
	Documents  []LoadedDocument `json:"Documents"`
	// Hidden counts versions left out because the caller may not read them.
	Hidden int `json:"Hidden"`
}
