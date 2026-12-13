// SPDX-License-Identifier: Apache-2.0
package client

import "time"

// Team is an organisational unit returned by the Teams endpoints.
type Team struct {
	ID        string    `json:"ID"`
	Name      string    `json:"Name"`
	CreatedAt time.Time `json:"CreatedAt"`
	UpdatedAt time.Time `json:"UpdatedAt"`
}

// Role is a capability definition with optional single-parent inheritance.
type Role struct {
	ID        string    `json:"ID"`
	Name      string    `json:"Name"`
	ParentID  string    `json:"ParentID"` // empty string when no parent
	CreatedAt time.Time `json:"CreatedAt"`
	UpdatedAt time.Time `json:"UpdatedAt"`
}

// Agent is a provisioned identity belonging to one team.
type Agent struct {
	ID                string    `json:"ID"`
	Name              string    `json:"Name"`
	TeamID            string    `json:"TeamID"`
	Model             string    `json:"Model,omitempty"`
	Runtime           string    `json:"Runtime,omitempty"`
	AssignedRole      string    `json:"AssignedRole,omitempty"`
	CurrentProject    string    `json:"CurrentProject,omitempty"`
	CurrentWorkflowID string    `json:"CurrentWorkflowID,omitempty"`
	LeaseExpiresAt    time.Time `json:"LeaseExpiresAt,omitempty"`
	CreatedAt         time.Time `json:"CreatedAt"`
	UpdatedAt         time.Time `json:"UpdatedAt"`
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

// Document holds markdown content attached to a role or an agent.
type Document struct {
	ID        string    `json:"ID"`
	Kind      string    `json:"Kind"` // "role" or "memory"
	Title     string    `json:"Title"`
	Content   string    `json:"Content"`
	RoleID    string    `json:"RoleID"`  // set when Kind == "role"
	AgentID   string    `json:"AgentID"` // set when Kind == "memory"
	CreatedAt time.Time `json:"CreatedAt"`
	UpdatedAt time.Time `json:"UpdatedAt"`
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
}

// ProvisioningBasePrompt is a matched base_prompts profile in a
// provisioning response, in priority order.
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

// ProvisioningResponse is returned by GET /v1/agents/me/provisioning and
// GET /v1/agents/{id}/provisioning.
type ProvisioningResponse struct {
	Agent             AgentIdentity            `json:"agent"`
	CurrentAssignment *CurrentAssignment       `json:"current_assignment,omitempty"`
	BasePrompts       []ProvisioningBasePrompt `json:"base_prompts"`
	Roles             []ProvisioningRoleGroup  `json:"roles"`
	Memory            []Document               `json:"memory"`
}
