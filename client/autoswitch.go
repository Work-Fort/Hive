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
	Model   string `json:"model"`
	Usable  bool   `json:"usable"`
	// Reason is a note for people: when Usable is false it says why; when
	// true it may say something about the account (such as the agent
	// already being on it).
	Reason string `json:"reason,omitempty"`
}

// AutoSwitchAgent is an agent with auto switch on.
type AutoSwitchAgent struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Account   string `json:"account"`
	Model     string `json:"model"`
	Switching bool   `json:"switching"`
	// OffList is set when Account is not in the agent's own list (moved
	// outside it by hand): an auto switch should leave the agent there.
	OffList  bool               `json:"off_list"`
	Accounts []AutoSwitchTarget `json:"accounts"`
}

// AutoSwitchRequest starts a rollout of the given agents to Account.
type AutoSwitchRequest struct {
	Account string   `json:"account"`
	Model   string   `json:"model,omitempty"`
	Agents  []string `json:"agents"`
}

// AutoSwitchResult is the answer to StartAutoSwitch; follow the rollout with
// GetAccountRollout(ID).
type AutoSwitchResult struct {
	ID string `json:"id"`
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
