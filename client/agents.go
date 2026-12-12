// SPDX-License-Identifier: GPL-3.0-or-later
package client

import (
	"context"
	"net/http"
	"net/url"
)

// RoleAssignment is the input type for SetAgentRoles.
type RoleAssignment struct {
	RoleID   string `json:"role_id"`
	Priority int    `json:"priority"`
}

// ListAgents returns all agents, optionally filtered by teamID. Pass an empty
// string to list all agents.
func (c *Client) ListAgents(ctx context.Context, teamID string) ([]Agent, error) {
	params := url.Values{}
	if teamID != "" {
		params.Set("team_id", teamID)
	}
	var out []Agent
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/agents", params, &out)
}

// CreateAgent creates a new agent with the given canonical ID, name, team,
// model, and runtime. Pass empty strings for model/runtime to leave them
// unset on the new record.
func (c *Client) CreateAgent(ctx context.Context, id, name, teamID, model, runtime string) (*Agent, error) {
	body := map[string]string{
		"id":      id,
		"name":    name,
		"team_id": teamID,
		"model":   model,
		"runtime": runtime,
	}
	var out Agent
	return &out, c.do(ctx, http.MethodPost, "/v1/agents", body, &out)
}

// GetAgent returns the agent with the given ID, including its role assignments.
func (c *Client) GetAgent(ctx context.Context, id string) (*AgentWithRoles, error) {
	var out AgentWithRoles
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/"+id, nil, &out)
}

// GetMe returns the agent record for the caller, resolved from the
// authenticated identity in the request. Used by adjutant runtimes to fetch
// their own model/runtime at startup without knowing their agent ID in advance.
func (c *Client) GetMe(ctx context.Context) (*Agent, error) {
	var out Agent
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/me", nil, &out)
}

// GetMyProvisioning returns the composed role documents, current workflow
// assignment, and personal memory for the authenticated caller.
func (c *Client) GetMyProvisioning(ctx context.Context) (*ProvisioningResponse, error) {
	var out ProvisioningResponse
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/me/provisioning", nil, &out)
}

// GetAgentProvisioning returns the composed provisioning payload for agent id.
func (c *Client) GetAgentProvisioning(ctx context.Context, id string) (*ProvisioningResponse, error) {
	var out ProvisioningResponse
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(id)+"/provisioning", nil, &out)
}

// UpdateAgent updates the name, team, model, and runtime of the agent with
// the given ID.
func (c *Client) UpdateAgent(ctx context.Context, id, name, teamID, model, runtime string) (*Agent, error) {
	body := map[string]string{
		"name":    name,
		"team_id": teamID,
		"model":   model,
		"runtime": runtime,
	}
	var out Agent
	return &out, c.do(ctx, http.MethodPut, "/v1/agents/"+id, body, &out)
}

// DeleteAgent deletes the agent with the given ID. Returns ErrConflict if the
// agent has tasks assigned.
func (c *Client) DeleteAgent(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/agents/"+id, nil, nil)
}

// SetAgentRoles replaces the role assignments for the given agent. The full
// set of assignments is replaced atomically. Pass an empty slice to clear all
// roles. Returns the updated list of role assignments.
func (c *Client) SetAgentRoles(ctx context.Context, agentID string, roles []RoleAssignment) ([]AgentRole, error) {
	body := map[string]any{"roles": roles}
	var out []AgentRole
	return out, c.do(ctx, http.MethodPut, "/v1/agents/"+agentID+"/roles", body, &out)
}

// ClaimAgent calls POST /v1/agents/claim.
func (c *Client) ClaimAgent(ctx context.Context, role, project, workflowID string, ttlSeconds int) (*Agent, error) {
	body := map[string]any{
		"role": role, "project": project,
		"workflow_id": workflowID, "lease_ttl_seconds": ttlSeconds,
	}
	var out Agent
	return &out, c.do(ctx, http.MethodPost, "/v1/agents/claim", body, &out)
}

// ReleaseAgent calls POST /v1/agents/{id}/release.
func (c *Client) ReleaseAgent(ctx context.Context, id, workflowID string) error {
	body := map[string]string{"workflow_id": workflowID}
	return c.do(ctx, http.MethodPost, "/v1/agents/"+id+"/release", body, nil)
}

// RenewAgentLease calls POST /v1/agents/{id}/renew.
func (c *Client) RenewAgentLease(ctx context.Context, id, workflowID string, ttlSeconds int) error {
	body := map[string]any{"workflow_id": workflowID, "lease_ttl_seconds": ttlSeconds}
	return c.do(ctx, http.MethodPost, "/v1/agents/"+id+"/renew", body, nil)
}

// ListAgentsByAssignment lists agents with optional pool filters. Pass "" for
// assigned to omit that filter; pass "true" or "false" to filter by state.
func (c *Client) ListAgentsByAssignment(ctx context.Context, teamID, assigned, workflowID, role, project string) ([]Agent, error) {
	params := url.Values{}
	if teamID != "" {
		params.Set("team_id", teamID)
	}
	if assigned != "" {
		params.Set("assigned", assigned)
	}
	if workflowID != "" {
		params.Set("workflow_id", workflowID)
	}
	if role != "" {
		params.Set("role", role)
	}
	if project != "" {
		params.Set("project", project)
	}
	var out []Agent
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/agents", params, &out)
}
