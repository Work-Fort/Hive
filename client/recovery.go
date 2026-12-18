// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// VerifiedProfile is the keyless own profile of a verified state.
type VerifiedProfile struct {
	Account string `json:"account,omitempty"`
	Preset  string `json:"preset,omitempty"`
	Model   string `json:"model,omitempty"`
}

// AgentVerifiedState is the last state an agent was verified to run in:
// automatic recovery returns it there. It never holds secrets.
type AgentVerifiedState struct {
	AgentID          string `json:"agent_id"`
	VerifiedImage    string `json:"verified_image"`
	LastManagedImage string `json:"last_managed_image"`
	// VerifiedProfile is nil when the agent had no own profile.
	VerifiedProfile           *VerifiedProfile `json:"verified_profile,omitempty"`
	VerifiedProfileSaved      bool             `json:"verified_profile_saved"`
	VerifiedProfileRevision   int64            `json:"verified_profile_revision"`
	VerifiedProfileHash       string           `json:"verified_profile_hash,omitempty"`
	VerifiedAt                time.Time        `json:"verified_at"`
	VerifiedActor             string           `json:"verified_actor,omitempty"`
	VerifiedSource            string           `json:"verified_source"`
	LastRecoveryKey           string           `json:"last_recovery_key,omitempty"`
	LastRecoveryAt            *time.Time       `json:"last_recovery_at,omitempty"`
	LastRecoveryReplacementID string           `json:"last_recovery_replacement_id,omitempty"`
	UpdatedAt                 time.Time        `json:"updated_at"`
}

// VerifiedStateRequest reports a verified image. An empty Image asks Hive to
// read the VM's image from Nexus; Source defaults to "external".
type VerifiedStateRequest struct {
	Image  string `json:"image,omitempty"`
	Source string `json:"source,omitempty"`
}

// Recovery is what POST /v1/agents/{id}/recover decided. Action is queued,
// skipped or noop; Reason says why nothing was queued.
type Recovery struct {
	Action                    string            `json:"action"`
	Reason                    string            `json:"reason,omitempty"`
	LockHolder                string            `json:"lock_holder,omitempty"`
	UnhealthyReason           string            `json:"unhealthy_reason,omitempty"`
	LastRecoveryReplacementID string            `json:"last_recovery_replacement_id,omitempty"`
	RevertImage               bool              `json:"revert_image,omitempty"`
	RevertProfile             bool              `json:"revert_profile,omitempty"`
	TargetImage               string            `json:"target_image,omitempty"`
	Replacement               *AgentReplacement `json:"replacement,omitempty"`
}

// RecoverAgent asks Hive to recover the agent to its last verified image and
// own profile. Hive checks itself that the agent cannot start.
func (c *Client) RecoverAgent(ctx context.Context, agentID string) (*Recovery, error) {
	var out Recovery
	return &out, c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agentID)+"/recover", nil, &out)
}

// GetAgentVerifiedState returns the agent's verified state.
func (c *Client) GetAgentVerifiedState(ctx context.Context, agentID string) (*AgentVerifiedState, error) {
	var out AgentVerifiedState
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agentID)+"/verified-state", nil, &out)
}

// PutAgentVerifiedState records that the agent runs fine on an image, with its
// current own profile.
func (c *Client) PutAgentVerifiedState(ctx context.Context, agentID string, req VerifiedStateRequest) (*AgentVerifiedState, error) {
	var out AgentVerifiedState
	return &out, c.do(ctx, http.MethodPut, "/v1/agents/"+url.PathEscape(agentID)+"/verified-state", req, &out)
}
