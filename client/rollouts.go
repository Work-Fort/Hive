// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// AccountRolloutRequest switches agents to Account. Exactly one of Agents,
// TeamID and All chooses them.
type AccountRolloutRequest struct {
	Agents  []string `json:"agents,omitempty"`
	TeamID  string   `json:"team_id,omitempty"`
	All     bool     `json:"all,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
	Account string   `json:"account"`
	// Model, when set, is given to every agent. Otherwise each agent keeps its
	// model when the account offers it, else gets the account's default model.
	Model  string `json:"model,omitempty"`
	Preset string `json:"preset,omitempty"`
	DryRun bool   `json:"dry_run,omitempty"`
	// ConfirmAllAgents starts a rollout that leaves no agent on another
	// account (see RolloutPreview.Danger).
	ConfirmAllAgents bool `json:"confirm_all_agents,omitempty"`
}

// RolloutPreviewAgent is what a rollout plans for one agent. Action is
// switch (save the profile and restart), update (save the profile only) or
// skip.
type RolloutPreviewAgent struct {
	AgentID     string   `json:"agent_id"`
	AgentName   string   `json:"agent_name"`
	TeamID      string   `json:"team_id,omitempty"`
	TeamName    string   `json:"team_name,omitempty"`
	Action      string   `json:"action"`
	Reason      string   `json:"reason,omitempty"`
	FromAccount string   `json:"from_account,omitempty"`
	FromModel   string   `json:"from_model,omitempty"`
	ToModel     string   `json:"to_model,omitempty"`
	FromRuntime string   `json:"from_runtime,omitempty"`
	ToRuntime   string   `json:"to_runtime,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

// RolloutPreview is what a rollout would do.
type RolloutPreview struct {
	Account              string                `json:"account"`
	AccountKind          string                `json:"account_kind"`
	Runtime              string                `json:"runtime"`
	Harness              string                `json:"harness"`
	Model                string                `json:"model,omitempty"`
	Preset               string                `json:"preset,omitempty"`
	DefaultModel         string                `json:"default_model,omitempty"`
	Agents               []RolloutPreviewAgent `json:"agents"`
	Switch               int                   `json:"switch"`
	Update               int                   `json:"update"`
	Skip                 int                   `json:"skip"`
	Warnings             []string              `json:"warnings,omitempty"`
	Danger               string                `json:"danger,omitempty"`
	RequiresConfirmation bool                  `json:"requires_confirmation"`
	FallbackCandidates   []string              `json:"fallback_candidates,omitempty"`
}

// RolloutAgent is one agent of a rollout. Status is waiting, draining
// (finishing its turn), restarting, switched, updated, failed, skipped or
// cancelled.
type RolloutAgent struct {
	AgentID       string `json:"agent_id"`
	AgentName     string `json:"agent_name"`
	TeamID        string `json:"team_id,omitempty"`
	Action        string `json:"action"`
	Status        string `json:"status"`
	Reason        string `json:"reason,omitempty"`
	FromAccount   string `json:"from_account,omitempty"`
	FromModel     string `json:"from_model,omitempty"`
	ToModel       string `json:"to_model,omitempty"`
	ReplacementID string `json:"replacement_id,omitempty"`
	// HoldCheck is set when the agent was skipped because of a hold: held,
	// nexus_held, paused or unavailable (the Flow hold lookup failed).
	HoldCheck string `json:"hold_check,omitempty"`
	HoldID    string `json:"hold_id,omitempty"`
	// ToRevision is the profile revision a pending agent must report
	// applied; PendingSince is when it began waiting for its next turn.
	ToRevision   int64      `json:"to_revision,omitempty"`
	PendingSince *time.Time `json:"pending_since,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// AccountRollout switches agents to another account one at a time. State is
// running, paused, cancelling, done, cancelled or failed; the last three are
// final.
type AccountRollout struct {
	ID               string         `json:"id"`
	State            string         `json:"state"`
	Account          string         `json:"account"`
	Model            string         `json:"model,omitempty"`
	Preset           string         `json:"preset,omitempty"`
	Scope            string         `json:"scope"` // all, team, agents or auto
	TeamID           string         `json:"team_id,omitempty"`
	Actor            string         `json:"actor,omitempty"`
	Message          string         `json:"message,omitempty"`
	ConfirmAllAgents bool           `json:"confirmed_all_agents,omitempty"`
	Switched         int            `json:"switched"`
	Total            int            `json:"total"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	FinishedAt       *time.Time     `json:"finished_at,omitempty"`
	Agents           []RolloutAgent `json:"agents,omitempty"`
}

// Final reports whether the rollout ended.
func (r *AccountRollout) Final() bool {
	return r.State == "done" || r.State == "cancelled" || r.State == "failed"
}

// AccountRolloutResult is the answer to CreateAccountRollout. Rollout is nil
// for a dry run.
type AccountRolloutResult struct {
	Preview RolloutPreview  `json:"preview"`
	Rollout *AccountRollout `json:"rollout,omitempty"`
}

// CreateAccountRollout previews (DryRun) or starts a rollout.
func (c *Client) CreateAccountRollout(ctx context.Context, req AccountRolloutRequest) (*AccountRolloutResult, error) {
	var out AccountRolloutResult
	return &out, c.do(ctx, http.MethodPost, "/v1/account-rollouts", req, &out)
}

// ListAccountRollouts returns rollouts without their agents, newest first.
func (c *Client) ListAccountRollouts(ctx context.Context, limit int) ([]AccountRollout, error) {
	var out []AccountRollout
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/account-rollouts", q, &out)
}

// GetAccountRollout returns a rollout; an empty id or "active" is the active
// one.
func (c *Client) GetAccountRollout(ctx context.Context, id string) (*AccountRollout, error) {
	var out AccountRollout
	return &out, c.do(ctx, http.MethodGet, rolloutPath(id), nil, &out)
}

// PauseAccountRollout starts no further agent.
func (c *Client) PauseAccountRollout(ctx context.Context, id string) (*AccountRollout, error) {
	return c.rolloutOp(ctx, id, "pause")
}

// ResumeAccountRollout continues and retries failed agents.
func (c *Client) ResumeAccountRollout(ctx context.Context, id string) (*AccountRollout, error) {
	return c.rolloutOp(ctx, id, "resume")
}

// CancelAccountRollout leaves the agents that were not switched yet unchanged.
func (c *Client) CancelAccountRollout(ctx context.Context, id string) (*AccountRollout, error) {
	return c.rolloutOp(ctx, id, "cancel")
}

// SkipAccountRolloutAgent leaves one waiting or failed agent unchanged.
func (c *Client) SkipAccountRolloutAgent(ctx context.Context, id, agent string) (*AccountRollout, error) {
	return c.rolloutOp(ctx, id, "skip/"+url.PathEscape(agent))
}

func (c *Client) rolloutOp(ctx context.Context, id, op string) (*AccountRollout, error) {
	var out AccountRollout
	return &out, c.do(ctx, http.MethodPost, rolloutPath(id)+"/"+op, nil, &out)
}

func rolloutPath(id string) string {
	if id == "" {
		id = "active"
	}
	return "/v1/account-rollouts/" + url.PathEscape(id)
}
