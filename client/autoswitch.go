// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
)

// AutoSwitchTarget is one listed account of an agent and whether a switch to
// it can work now.
type AutoSwitchTarget struct {
	Account string `json:"account"`
	Model   string `json:"model,omitempty"`
	Usable  bool   `json:"usable"`
	Reason  string `json:"reason,omitempty"`
}

// AutoSwitchAgent is an agent with auto switch on.
type AutoSwitchAgent struct {
	AgentID       string             `json:"agent_id"`
	AgentName     string             `json:"agent_name"`
	TeamID        string             `json:"team_id,omitempty"`
	Accounts      []AutoSwitchTarget `json:"accounts"`
	Account       string             `json:"account,omitempty"`
	Model         string             `json:"model,omitempty"`
	RolloutActive bool               `json:"rollout_active"`
}

// AutoSwitchRequest starts a rollout of the given agents to Account.
type AutoSwitchRequest struct {
	Account string   `json:"account"`
	Model   string   `json:"model,omitempty"`
	Agents  []string `json:"agents"`
}

// AutoSwitchResult is the answer to StartAutoSwitch; follow the rollout with
// GetAccountRollout(RolloutID).
type AutoSwitchResult struct {
	RolloutID string `json:"rollout_id"`
	State     string `json:"state"`
	Total     int    `json:"total"`
}

// ListAutoSwitchAgents returns the agents with auto switch on (agent:auto-switch).
func (c *Client) ListAutoSwitchAgents(ctx context.Context) ([]AutoSwitchAgent, error) {
	var out struct {
		Agents []AutoSwitchAgent `json:"agents"`
	}
	return out.Agents, c.do(ctx, http.MethodGet, "/v1/auto-switch/agents", nil, &out)
}

// StartAutoSwitch starts one account rollout for agents that list the account
// in their auto switch setting (agent:auto-switch).
func (c *Client) StartAutoSwitch(ctx context.Context, req AutoSwitchRequest) (*AutoSwitchResult, error) {
	var out AutoSwitchResult
	return &out, c.do(ctx, http.MethodPost, "/v1/auto-switch", req, &out)
}
