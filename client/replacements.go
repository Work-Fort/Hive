// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// AgentReplacement is one graceful replacement of an agent's VM contents.
// State is pending, draining, stopping, updating, starting, verifying,
// rolling_back, applied or failed; the last two are final.
type AgentReplacement struct {
	ID             string `json:"id"`
	AgentID        string `json:"agent_id"`
	NexusVMID      string `json:"nexus_vm_id"`
	TargetRevision int64  `json:"target_revision"`
	State          string `json:"state"`
	PrevImage      string `json:"prev_image,omitempty"`
	TargetImage    string `json:"target_image,omitempty"`
	Error          string `json:"error,omitempty"`
	// HoldCheck is set when a hold ended the replacement without changing
	// the agent further: held, nexus_held, paused or unavailable (the Flow hold
	// lookup failed). HoldID names the hold when known.
	HoldCheck string `json:"hold_check,omitempty"`
	HoldID    string `json:"hold_id,omitempty"`
	Actor     string `json:"actor,omitempty"`
	// Source is profile, manual, tool_set (a new image was reported) or
	// recovery (automatic recovery to the verified state).
	Source         string     `json:"source"`
	DrainStartedAt *time.Time `json:"drain_started_at,omitempty"`
	DrainedAt      *time.Time `json:"drained_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// AgentReplacements lists an agent's replacements, newest first.
type AgentReplacements struct {
	// Available reports whether Hive can replace the agent.
	Available    bool               `json:"available"`
	Lock         *ReplacementLock   `json:"lock,omitempty"`
	Replacements []AgentReplacement `json:"replacements"`
	// VerifiedState is the state automatic recovery returns the agent to.
	VerifiedState *AgentVerifiedState `json:"verified_state,omitempty"`
}

// ReplacementLock is an expiring per-agent lease for whoever replaces it.
type ReplacementLock struct {
	AgentID   string    `json:"agent_id"`
	Holder    string    `json:"holder"`
	Reason    string    `json:"reason,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ReplacementLockRequest acquires or renews a lock. Holder is optional and
// tells apart several runs of one caller; TTLSeconds defaults to 600.
type ReplacementLockRequest struct {
	Holder     string `json:"holder,omitempty"`
	Reason     string `json:"reason,omitempty"`
	TTLSeconds int    `json:"ttl_seconds,omitempty"`
}

// ReplaceAgent queues a graceful replacement of the agent.
func (c *Client) ReplaceAgent(ctx context.Context, agentID string) (*AgentReplacement, error) {
	var out AgentReplacement
	return &out, c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agentID)+"/replace", nil, &out)
}

// SwitchOffAgent takes the agent offline after its current turn, or at once with
// now. It returns immediately; follow Switch.Step with GetAgent.
func (c *Client) SwitchOffAgent(ctx context.Context, agentID string, now bool) (*Agent, error) {
	return c.switchAgent(ctx, agentID, map[string]bool{"enabled": false, "now": now})
}

// SwitchOnAgent brings the agent back, or tries again when it failed to start.
// It returns immediately; follow Switch.Step with GetAgent.
func (c *Client) SwitchOnAgent(ctx context.Context, agentID string) (*Agent, error) {
	return c.switchAgent(ctx, agentID, map[string]bool{"enabled": true})
}

func (c *Client) switchAgent(ctx context.Context, agentID string, body map[string]bool) (*Agent, error) {
	var out Agent
	return &out, c.do(ctx, http.MethodPut, "/v1/agents/"+url.PathEscape(agentID)+"/switch", body, &out)
}

// ListAgentReplacements returns the agent's latest replacements.
func (c *Client) ListAgentReplacements(ctx context.Context, agentID string) (*AgentReplacements, error) {
	var out AgentReplacements
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agentID)+"/replacements", nil, &out)
}

// AcquireReplacementLock acquires the agent's lock, or renews it for the same
// caller and Holder. It returns ErrConflict while someone else holds it.
func (c *Client) AcquireReplacementLock(ctx context.Context, agentID string, req ReplacementLockRequest) (*ReplacementLock, error) {
	var out ReplacementLock
	return &out, c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agentID)+"/replacement-lock", req, &out)
}

// ReleaseReplacementLock releases the lock acquired with holder. It succeeds
// when there is none. With force, agent:manage holders release anyone's lock.
func (c *Client) ReleaseReplacementLock(ctx context.Context, agentID, holder string, force bool) error {
	q := url.Values{}
	if holder != "" {
		q.Set("holder", holder)
	}
	if force {
		q.Set("force", "true")
	}
	path := "/v1/agents/" + url.PathEscape(agentID) + "/replacement-lock"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}
