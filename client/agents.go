// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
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

// CreateAgentInput is the struct form of CreateAgent's arguments. LeadID is
// optional; leave empty for an agent with no lead.
type CreateAgentInput struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	TeamID  string `json:"team_id"`
	Model   string `json:"model,omitempty"`
	Runtime string `json:"runtime,omitempty"`
	LeadID  string `json:"lead_id,omitempty"`
	// NexusVMID registers the Nexus VM the agent runs in.
	NexusVMID string `json:"nexus_vm_id,omitempty"`
	// ToolSet names the tool set whose images the agent runs on.
	ToolSet string `json:"tool_set,omitempty"`
	// Project names the project the agent works on.
	Project string `json:"project,omitempty"`
}

// CreateAgentWithInput creates a new agent from in, including the optional
// org-hierarchy lead.
func (c *Client) CreateAgentWithInput(ctx context.Context, in CreateAgentInput) (*Agent, error) {
	var out Agent
	return &out, c.do(ctx, http.MethodPost, "/v1/agents", in, &out)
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

// GetMyProvisioningFor is GetMyProvisioning with the worker context: when
// project is set it must be the project of the caller's lead
// (lead_id == "<project>-lead"), else the server returns 403. workItem is
// recorded for audit only. Empty values are omitted.
func (c *Client) GetMyProvisioningFor(ctx context.Context, project, workItem string) (*ProvisioningResponse, error) {
	params := url.Values{}
	if project != "" {
		params.Set("project", project)
	}
	if workItem != "" {
		params.Set("work_item", workItem)
	}
	var out ProvisioningResponse
	return &out, c.doWithQuery(ctx, http.MethodGet, "/v1/agents/me/provisioning", params, &out)
}

// ProvisioningOptions is what a caller reports about itself so that memory is
// selected for the model it really runs. Zero values are omitted.
type ProvisioningOptions struct {
	// Model is the model the runtime actually runs (it follows auto-switches).
	Model string
	// ContextWindow is the window in tokens the harness really gets; it
	// overrides the catalog's for the memory budget.
	ContextWindow int64
}

func (o ProvisioningOptions) values(params url.Values) url.Values {
	if o.Model != "" {
		params.Set("model", o.Model)
	}
	if o.ContextWindow > 0 {
		params.Set("context_window", strconv.FormatInt(o.ContextWindow, 10))
	}
	return params
}

// GetMyProvisioningWith is GetMyProvisioningFor with the model the runtime
// reports (see ProvisioningOptions).
func (c *Client) GetMyProvisioningWith(ctx context.Context, project, workItem string, opts ProvisioningOptions) (*ProvisioningResponse, error) {
	params := url.Values{}
	if project != "" {
		params.Set("project", project)
	}
	if workItem != "" {
		params.Set("work_item", workItem)
	}
	var out ProvisioningResponse
	return &out, c.doWithQuery(ctx, http.MethodGet, "/v1/agents/me/provisioning", opts.values(params), &out)
}

// GetAgentProvisioningWith is GetAgentProvisioning with the model the runtime
// reports (see ProvisioningOptions).
func (c *Client) GetAgentProvisioningWith(ctx context.Context, id string, opts ProvisioningOptions) (*ProvisioningResponse, error) {
	var out ProvisioningResponse
	return &out, c.doWithQuery(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(id)+"/provisioning", opts.values(url.Values{}), &out)
}

// GetAgentProvisioning returns the composed provisioning payload for agent id.
func (c *Client) GetAgentProvisioning(ctx context.Context, id string) (*ProvisioningResponse, error) {
	var out ProvisioningResponse
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(id)+"/provisioning", nil, &out)
}

// UpdateAgent updates the name, team, model, and runtime of the agent with
// the given ID. The agent's lead is left unchanged; use UpdateAgentWithInput
// to set or clear it.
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

// UpdateAgentInput is the struct form of UpdateAgent's arguments. LeadID is
// tri-state: nil leaves the agent's lead unchanged, a pointer to "" clears it,
// and a pointer to a non-empty ID sets it.
type UpdateAgentInput struct {
	Name    string  `json:"name"`
	TeamID  string  `json:"team_id"`
	Model   string  `json:"model"`
	Runtime string  `json:"runtime"`
	LeadID  *string `json:"lead_id,omitempty"`
	// NexusVMID is tri-state like LeadID.
	NexusVMID *string `json:"nexus_vm_id,omitempty"`
	// ToolSet is tri-state like LeadID.
	ToolSet *string `json:"tool_set,omitempty"`
	// Project is tri-state like LeadID.
	Project *string `json:"project,omitempty"`
}

// UpdateAgentWithInput updates the agent with the given ID from in.
func (c *Client) UpdateAgentWithInput(ctx context.Context, id string, in UpdateAgentInput) (*Agent, error) {
	var out Agent
	return &out, c.do(ctx, http.MethodPut, "/v1/agents/"+url.PathEscape(id), in, &out)
}

// DeleteAgentOption changes how DeleteAgent works.
type DeleteAgentOption func(url.Values)

// ForceDelete removes the agent's Hive record also when Nexus can't be reached.
// Its VM may still exist then. It needs agent:manage on all teams.
func ForceDelete() DeleteAgentOption {
	return func(q url.Values) { q.Set("force", "true") }
}

// DeleteAgent deletes the agent with the given ID and its Nexus VM, and revokes
// its credentials. Its drives stay. Returns ErrConflict if the agent has tasks
// assigned or is being woken, replaced or switched, and ErrNexusUnreachable if
// Nexus can't be reached. Call it again to go on with a deletion that failed.
func (c *Client) DeleteAgent(ctx context.Context, id string, opts ...DeleteAgentOption) error {
	q := url.Values{}
	for _, o := range opts {
		o(q)
	}
	path := "/v1/agents/" + url.PathEscape(id)
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// SetAgentAccess sets whether the agent may act: AgentAccessActive or
// AgentAccessDisabled, with an optional reason. Hive refuses every request of a
// disabled agent and drops its handoff. The agent's switch stays as it is.
func (c *Client) SetAgentAccess(ctx context.Context, id, state, reason string) (*AgentAccess, error) {
	body := map[string]string{"access_state": state}
	if reason != "" {
		body["reason"] = reason
	}
	var out AgentAccess
	return &out, c.do(ctx, http.MethodPut, "/v1/agents/"+url.PathEscape(id)+"/access", body, &out)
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

// ListAgentsFilter narrows ListAgentsWithFilter. Empty fields mean no filter;
// Assigned takes "", "true", or "false".
type ListAgentsFilter struct {
	TeamID     string
	Assigned   string
	WorkflowID string
	Role       string
	Project    string
	LeadID     string // direct reports of this agent
}

// ListAgentsWithFilter lists agents matching f.
func (c *Client) ListAgentsWithFilter(ctx context.Context, f ListAgentsFilter) ([]Agent, error) {
	params := url.Values{}
	for k, v := range map[string]string{
		"team_id": f.TeamID, "assigned": f.Assigned, "workflow_id": f.WorkflowID,
		"role": f.Role, "project": f.Project, "lead_id": f.LeadID,
	} {
		if v != "" {
			params.Set(k, v)
		}
	}
	var out []Agent
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/agents", params, &out)
}
