// SPDX-License-Identifier: Apache-2.0

// Package domain defines the core types and port interfaces for Hive.
// This package has zero dependencies on infrastructure — it defines
// what the system does, not how.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// TaskStatus represents the lifecycle state of a task.
type TaskStatus string

const (
	TaskStatusPending    TaskStatus = "pending"
	TaskStatusInProgress TaskStatus = "in_progress"
	TaskStatusCompleted  TaskStatus = "completed"
)

// DocumentKind identifies whether a document belongs to a role, an agent, a
// team, a project or the whole organization.
type DocumentKind string

const (
	DocumentKindRole   DocumentKind = "role"
	DocumentKindMemory DocumentKind = "memory"
	// DocumentKindTeamMemory is memory shared by the members of a team.
	DocumentKindTeamMemory DocumentKind = "team_memory"
	// DocumentKindOrgMemory is memory shared by every agent of the Hive
	// instance. It has no owner column.
	DocumentKindOrgMemory DocumentKind = "org_memory"
	// DocumentKindProjectMemory is memory shared by the agents of a project.
	DocumentKindProjectMemory DocumentKind = "project_memory"
)

// IsSharedMemory reports whether k is memory shared by more than one agent,
// which records its author and last editor.
func (k DocumentKind) IsSharedMemory() bool {
	return k == DocumentKindTeamMemory || k == DocumentKindOrgMemory || k == DocumentKindProjectMemory
}

// IsMemory reports whether k is memory at any level (organization, team,
// project or agent), as opposed to a role document.
func (k DocumentKind) IsMemory() bool {
	return k == DocumentKindMemory || k.IsSharedMemory()
}

// ErrInvalidDocumentLoad reports a bad document load value.
var ErrInvalidDocumentLoad = errors.New("invalid document load")

// DocumentLoad says when a memory document reaches an agent.
type DocumentLoad string

const (
	// DocumentLoadAlways documents are part of every provisioning response
	// (the default, and the only load of role documents).
	DocumentLoadAlways DocumentLoad = "always"
	// DocumentLoadReference documents are left out of provisioning; the
	// response only counts them per level (ProvisioningReferenceCounts) and
	// agents fetch them on demand, such as through memory search.
	DocumentLoadReference DocumentLoad = "reference"
	// DocumentLoadScaffold documents hold worked examples, step-by-step
	// procedures and expanded checklists. Models of tier frontier get them as
	// reference; standard and basic models get them loaded with the always
	// documents, within the memory budget (see SelectScaffold).
	DocumentLoadScaffold DocumentLoad = "scaffold"
)

// ParseDocumentLoad validates a load value; empty means DocumentLoadAlways.
func ParseDocumentLoad(s string) (DocumentLoad, error) {
	switch DocumentLoad(s) {
	case "", DocumentLoadAlways:
		return DocumentLoadAlways, nil
	case DocumentLoadReference:
		return DocumentLoadReference, nil
	case DocumentLoadScaffold:
		return DocumentLoadScaffold, nil
	}
	return "", fmt.Errorf("%w %q: must be always, reference or scaffold", ErrInvalidDocumentLoad, s)
}

// ValidateDocumentLoad checks that a document of kind may have load: role
// documents are always loaded.
func ValidateDocumentLoad(kind DocumentKind, load DocumentLoad) error {
	if (load == DocumentLoadReference || load == DocumentLoadScaffold) && !kind.IsMemory() {
		return fmt.Errorf("%w: only memory documents can have load %s", ErrInvalidDocumentLoad, load)
	}
	return nil
}

// Project is an application or service that some agents of a team work on,
// such as "sharkfin". Its name is unique and never changes.
type Project struct {
	ID     string
	Name   string
	TeamID string
	// Memory is the project's memory switch; empty reads as MemoryEnabled.
	Memory MemoryMode
	// SharkfinHandle is the project's mention handle; empty for none. It is
	// unique across teams and projects.
	SharkfinHandle string
	// HandleHolders are the IDs of the agents that may hold the handle. Only
	// GetTeamDirectory and ProvisionProject fill it in.
	HandleHolders []string
	// Leads are the sorted IDs of the agents assigned as Leads. Only
	// GetTeamDirectory fills it in.
	Leads     []string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Role is a reusable capability definition with optional single-parent
// inheritance. Roles are composable — an agent can have multiple roles.
type Role struct {
	ID       string
	Name     string
	ParentID string // empty if no parent
	// Builtin marks a role that ships inside the Hive binary (see package
	// builtinroles). Hive keeps it up to date on every start; the API
	// refuses to change or delete it. BuiltinVersion is the version of the
	// embedded bundle the stored role matches; 0 for ordinary roles.
	Builtin        bool
	BuiltinVersion int
	// OwnerTeamID is the team that owns the role; empty when it has no owner.
	// role:write for the role and its documents is checked against it.
	OwnerTeamID string
	// LockMode is RoleLockInherit (follow the owning team), RoleLockLocked or
	// RoleLockUnlocked. Empty means RoleLockInherit.
	LockMode  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Role lock modes.
const (
	RoleLockInherit  = "inherit"
	RoleLockLocked   = "locked"
	RoleLockUnlocked = "unlocked"
)

// ValidRoleLockMode reports whether m is a lock mode ("" counts as inherit).
func ValidRoleLockMode(m string) bool {
	switch m {
	case "", RoleLockInherit, RoleLockLocked, RoleLockUnlocked:
		return true
	}
	return false
}

// EffectiveLock reports whether writes to the role need role:lock, and why.
// team is the owning team (nil without an owner).
func (r *Role) EffectiveLock(team *Team) (bool, string) {
	switch r.LockMode {
	case RoleLockLocked:
		return true, "the role is locked"
	case RoleLockUnlocked:
		return false, ""
	}
	if team != nil && team.RolesLocked {
		return true, "the roles of team " + team.Name + " are locked"
	}
	return false, ""
}

// Agent is a provisioned identity that belongs to one team and can be
// assigned multiple roles with priority ordering.
//
// Model and Runtime describe how the agent is executed. Both are free-form
// strings — Hive does not validate them against a catalog, since LLM model
// IDs and adjutant runtime variants change independently. Runtime is
// descriptive (tells an operator which adjutant image is deployed) rather
// than prescriptive (Hive does not spawn VMs).
type Agent struct {
	ID      string
	Name    string
	TeamID  string
	Model   string // e.g. "claude-sonnet-5-5", "claude-opus-4-7"
	Runtime string // e.g. "claude-cli", "go-adk"

	// LeadID is the optional "reports to" agent ID (org hierarchy). Empty
	// when the agent has no lead. Cross-team leads are allowed; cycles are
	// rejected by the store with ErrCycleDetected.
	LeadID string

	// NexusVMID is the Nexus VM the agent runs in, registered by an operator.
	// Empty when unknown; Hive then cannot replace the agent.
	NexusVMID string

	// ToolSet names the ToolSet whose images the agent runs on; empty for none.
	ToolSet string

	// Project names the Project the agent works on; empty for none (agents
	// that work across projects).
	Project string

	// Switch takes the agent out of service. CreateAgent sets it to on and
	// UpdateAgent ignores it; only UpdateAgentSwitch changes it.
	Switch AgentSwitch

	// Access says whether the agent may act. CreateAgent sets it to active and
	// UpdateAgent ignores it; only SetAgentAccess changes it.
	Access AgentAccess

	// Current assignment — all-or-nothing. When the agent is free, all four
	// are zero values. When claimed by a workflow, all four are set.
	// See docs/2026-04-18-agent-assignment-schema.md for the invariant.
	AssignedRole      string
	CurrentProject    string
	CurrentWorkflowID string
	LeaseExpiresAt    time.Time

	CreatedAt time.Time
	UpdatedAt time.Time
}

// AgentRole links an agent to a role with a priority. Lower priority
// number = higher precedence in document resolution.
type AgentRole struct {
	AgentID  string
	RoleID   string
	Priority int
}

// Document holds markdown content attached to a role, an agent, a team, a
// project or the organization. Exactly one of RoleID, AgentID, TeamID or
// ProjectID is set, except for organization memory, which has none.
type Document struct {
	ID      string
	Kind    DocumentKind
	Title   string
	Content string
	RoleID  string // set when Kind == DocumentKindRole
	AgentID string // set when Kind == DocumentKindMemory
	TeamID  string `json:"TeamID,omitempty"` // set when Kind == DocumentKindTeamMemory
	// ProjectID is set when Kind == DocumentKindProjectMemory.
	ProjectID string `json:"ProjectID,omitempty"`
	// AuthorID and UpdatedBy are the canonical names of the callers who created
	// and last changed a shared (organization, team or project) memory document.
	AuthorID  string `json:"AuthorID,omitempty"`
	UpdatedBy string `json:"UpdatedBy,omitempty"`
	// Load says whether the document is provisioned (always) or only counted
	// and fetched on demand (reference). Empty is read as always.
	Load DocumentLoad `json:"Load,omitempty"`
	// GivenBy names the person who gave the rule this memory document holds;
	// memory reviews never delete such a rule on their own judgment.
	GivenBy string `json:"GivenBy,omitempty"`
	// PromotedFrom lists the lower-level memory documents a promoted rule was
	// made from, so later reviews do not move it back down.
	PromotedFrom []MemorySource `json:"PromotedFrom,omitempty"`
	// Revision is the number of the document's latest version. Zero when the
	// document was read without it, such as a search hit.
	Revision  int `json:"Revision,omitempty"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// MemorySearch is a full-text search over memory documents.
type MemorySearch struct {
	// Query is free text; documents must contain every word (or a word it
	// starts) in their title or content.
	Query string
	// Kinds limits the search to these memory kinds (all memory when empty).
	Kinds []DocumentKind
	// OwnerID limits the search to documents of this team, project or agent.
	OwnerID string
	Limit   int
}

// MemorySearchHit is a matching document, without its content, best first.
type MemorySearchHit struct {
	Document Document
	// Snippet is an excerpt of the content around the matches, with matched
	// words in **bold**.
	Snippet string
}

// MemoryCount is how many memory documents of one kind an owner has.
type MemoryCount struct {
	Kind DocumentKind
	// OwnerID is the team, project or agent; "" for organization memory.
	OwnerID   string
	Always    int
	Reference int
}

// Task is a work item belonging to a team, optionally assigned to an agent.
type Task struct {
	ID          string
	TeamID      string
	AgentID     string // empty if unassigned
	Title       string
	Description string
	Status      TaskStatus
	// FlowTaskRef is a free-form string referencing the originating Flow
	// workflow task. Opaque to Hive — Hive does not parse or validate it.
	FlowTaskRef string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Permission is a named capability that can be granted to agents.
type Permission struct {
	ID   string
	Name string
}

// AgentPermission grants a permission to an agent, optionally scoped to a
// specific team. If ScopeTeamID is empty, the permission is global.
type AgentPermission struct {
	AgentID      string
	PermissionID string
	ScopeTeamID  string // empty = global scope
}

// CurrentAssignment is the runtime assignment context surfaced to an
// agent by get_provisioning. Zero value means the agent is free.
type CurrentAssignment struct {
	Role           string    `json:"role"`
	Project        string    `json:"project"`
	WorkflowID     string    `json:"workflow_id"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
}

// ProvisioningResponse is the hierarchical response returned when an agent
// requests its provisioning data.
// ProvisioningReferenceCounts counts the reference memory documents left out
// of a provisioning response, per level (memory is the agent's own).
type ProvisioningReferenceCounts struct {
	Org     int `json:"org"`
	Team    int `json:"team"`
	Project int `json:"project"`
	Memory  int `json:"memory"`
}

type ProvisioningResponse struct {
	Agent             AgentIdentity      `json:"agent"`
	CurrentAssignment *CurrentAssignment `json:"current_assignment,omitempty"`
	// BasePrompts are the enabled base_prompts profiles matching the
	// agent's provider/runtime/model, system-level ones first, then those of
	// the agent's teams (see ComposeBasePrompts). They apply regardless of
	// whether the agent is free or claimed.
	BasePrompts []ProvisioningBasePrompt `json:"base_prompts"`
	Roles       []ProvisioningRoleGroup  `json:"roles"`
	// OrgMemory is the memory shared by every agent, most recently updated
	// first. Runtimes render the memory levels in the order org, team,
	// project, agent.
	OrgMemory []Document `json:"org_memory,omitempty"`
	// TeamMemory is the shared memory of the agent's primary team, most
	// recently updated first.
	TeamMemory []Document `json:"team_memory,omitempty"`
	// ProjectMemory is the shared memory of the agent's project, followed by
	// that of the project of its current assignment when that names another
	// known project; each most recently updated first.
	ProjectMemory []Document `json:"project_memory,omitempty"`
	Memory        []Document `json:"memory"`
	// ReferenceCounts counts, per level, the memory documents with load
	// reference that the levels above leave out, so the agent knows they
	// exist and can search or fetch them on demand.
	ReferenceCounts ProvisioningReferenceCounts `json:"reference_counts"`
	// MemoryDisabled is true when the agent's team or project has its memory
	// switch off: every memory level and reference count is empty, and the
	// runtime leaves memory guidance out of the prompt.
	MemoryDisabled bool `json:"memory_disabled,omitempty"`
	// Model is the model the memory was selected for: the one the caller
	// reported, else the profile's, else the agent's configured model.
	Model string `json:"model,omitempty"`
	// Tier is the model's tier (frontier, standard or basic).
	Tier ModelTier `json:"tier,omitempty"`
	// ContextWindow is the window the budget was computed from, in tokens:
	// the reported or resolved window, capped at the model maximum. 0 when unknown.
	ContextWindow int64 `json:"context_window,omitempty"`
	// MemoryBudgetTokens is the most memory (estimated tokens, chars/4) that
	// loads at start for this model. 0 means no budget.
	MemoryBudgetTokens int64 `json:"memory_budget_tokens,omitempty"`
	// MemoryTokens is the estimated size of the memory loaded at start.
	MemoryTokens int64 `json:"memory_tokens,omitempty"`
	// ScaffoldDropped lists the scaffold documents left out to stay within
	// the budget; they are counted as reference.
	ScaffoldDropped []string `json:"scaffold_dropped,omitempty"`
	// Profile is the resolved effective worker profile (account, model,
	// settings, revisions). Absent when no agent/team profile resolves;
	// the runtime then keeps its env-based configuration.
	Profile *ResolvedProfile `json:"profile,omitempty"`
	// Handoff is the note the agent saved before its last restart. Absent
	// when there is none.
	Handoff *ProvisioningHandoff `json:"handoff,omitempty"`
	// HandoffContextRef is SECRET: the session's writer proof for its own handoff. Set only in
	// the agent's own GET /v1/agents/me/provisioning; never log it.
	HandoffContextRef string `json:"handoff_context_ref,omitempty"`
	// ShutdownHandoffPrompt is the prompt to give the agent before a planned
	// restart. Absent when the bp_shutdown_handoff base prompt is missing or
	// disabled.
	ShutdownHandoffPrompt string `json:"shutdown_handoff_prompt,omitempty"`
	// ToolBindings are the tool accounts explicitly granted to the agent,
	// each with the opaque reference to its credential (never the secret).
	// Absent when the agent has no grant. Separate from Profile: model
	// selection and auto-switch never use them.
	// Each has the JSON of a workfort.hive.v1 ToolBinding.
	ToolBindings []ToolBinding `json:"tool_bindings,omitempty"`
	// Wakeable is true only when POST /v1/agents/{id}/wake could bring the
	// agent back after its VM stops (switched on, a usable wake spec, a
	// configured wake backend). Holds are left out: they are temporary. A
	// runner sleeps only when it is true (#workfort#3173).
	Wakeable bool `json:"wakeable"`
	// WakeBlocker says why the agent is not wakeable: switched_off,
	// no_wake_spec, no_node_url, backend_unconfigured or spec_not_wakeable.
	// Empty when Wakeable.
	WakeBlocker string `json:"wake_blocker"`
	// AgentPause is the agent's resolved pause (see ResolveAgentPause).
	AgentPause *ProvisioningAgentPause `json:"agent_pause,omitempty"`
}

// AgentIdentity is the subset of agent fields returned in a provisioning
// response so an agent can learn its own identity from a single call.
type AgentIdentity struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	TeamID  string `json:"team_id"`
	Model   string `json:"model,omitempty"`
	Runtime string `json:"runtime,omitempty"`
	// Provider is inferred from Model (see InferProvider); empty when unknown.
	Provider string `json:"provider,omitempty"`
	// LeadID is the agent this agent reports to (org hierarchy), if any.
	LeadID string `json:"lead_id,omitempty"`
	// Project is the name of the agent's project, if any.
	Project string `json:"project,omitempty"`
}

// ProvisioningRoleGroup is a single role assignment with its full
// inheritance chain of documents.
type ProvisioningRoleGroup struct {
	Priority int                      `json:"priority"`
	Chain    []ProvisioningChainEntry `json:"chain"`
}

// ProvisioningChainEntry is one link in the role inheritance chain,
// ordered from leaf (index 0) to root (last element).
type ProvisioningChainEntry struct {
	Role      string     `json:"role"`
	Documents []Document `json:"documents"`
}

// AgentAssignmentFilter narrows ListAgentsByAssignment. Zero values mean
// "no filter" except Assigned which uses *bool to distinguish
// "unspecified" from "false".
type AgentAssignmentFilter struct {
	Assigned   *bool  // nil = all; true = claimed only; false = free only
	WorkflowID string // empty = no filter
	Role       string // empty = no filter
	Project    string // empty = no filter
	TeamID     string // empty = no filter (matches existing ListAgents)
	LeadID     string // empty = no filter; direct reports of this agent
}

// APIKey is a SHA-256-hashed scoped credential (`hvk_...`) bound to a
// Hive principal (human username or agent name). Raw secrets are never stored.
type APIKey struct {
	ID         string
	Name       string
	Principal  string
	KeyPrefix  string
	KeyHash    string
	Scopes     []string
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	LastUsedAt *time.Time
	CreatedAt  time.Time
}

// SearchTerms splits a free-text memory search query into lowercased words of
// letters and digits, dropping duplicates and all other characters, so they
// can be used safely in full-text query syntax.
func SearchTerms(q string) []string {
	var terms []string
	seen := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if !seen[w] {
			seen[w] = true
			terms = append(terms, w)
		}
	}
	return terms
}
