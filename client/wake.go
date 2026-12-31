// SPDX-License-Identifier: Apache-2.0
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// WakeRequest says why an agent is woken; every field is optional and only
// logged.
type WakeRequest struct {
	Reason      string `json:"reason,omitempty"`
	Channel     string `json:"channel,omitempty"`
	MessageID   string `json:"message_id,omitempty"`
	RequestedBy string `json:"requested_by,omitempty"`
}

// Wake is any answer of POST /v1/agents/{id}/wake. Status is waking,
// already_running, disabled, locked, not_wakeable, capacity_exceeded,
// drive_attached, nexus_unavailable, runtime_unavailable, held or
// hold_unavailable.
type Wake struct {
	Status            string `json:"status"`
	AgentID           string `json:"agent_id,omitempty"`
	NexusVMID         string `json:"nexus_vm_id,omitempty"`
	Recreated         bool   `json:"recreated,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
	// HoldCheck is held, nexus_held, paused or unavailable with the statuses held
	// and hold_unavailable; HoldID names the hold when known.
	HoldCheck string `json:"hold_check,omitempty"`
	HoldID    string `json:"hold_id,omitempty"`
	Error     string `json:"error,omitempty"`
}

// WakeAgent asks Hive to start the agent's VM, or to recreate it from its
// wake spec. When Hive refuses, it returns the decoded answer together with
// an *APIError, so the caller can read Status and RetryAfterSeconds.
func (c *Client) WakeAgent(ctx context.Context, agentID string, req WakeRequest) (*Wake, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/agents/"+url.PathEscape(agentID)+"/wake", bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	if c.token != "" {
		r.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(r)
	if err != nil {
		return nil, fmt.Errorf("execute request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	var out Wake
	decodeErr := json.Unmarshal(raw, &out)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		ae := decodeAPIError(resp)
		if decodeErr != nil || out.Status == "" {
			return nil, ae
		}
		return &out, ae
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decode response: %w", decodeErr)
	}
	return &out, nil
}

// AgentWakeSpec is how Hive recreates a persistent agent's VM that Nexus
// reaped. Env holds only non-secret values.
type AgentWakeSpec struct {
	AgentID              string `json:"agent_id,omitempty"`
	NodeURL              string `json:"node_url,omitempty"`
	NodeID               string `json:"node_id,omitempty"`
	VMName               string `json:"vm_name,omitempty"`
	StateDrive           string `json:"state_drive,omitempty"`
	SecretsDrive         string `json:"secrets_drive,omitempty"`
	SecretsDriveReadOnly *bool  `json:"secrets_drive_read_only,omitempty"`
	// Drives are further drives attached after the state and secrets drives,
	// in this order.
	Drives             []WakeDrive       `json:"drives,omitempty"`
	Shares             []string          `json:"shares,omitempty"`
	NetworkID          string            `json:"network_id,omitempty"`
	Cores              int               `json:"cores"`
	MemoryGiB          int               `json:"memory_gib"`
	RootSize           string            `json:"root_size,omitempty"`
	Tags               []string          `json:"tags,omitempty"`
	RunsAs             string            `json:"runs_as,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	RestartPolicy      string            `json:"restart_policy,omitempty"`
	MaxIdleMinutes     int               `json:"max_idle_minutes,omitempty"`
	MaxDurationMinutes int               `json:"max_duration_minutes,omitempty"`
	StoppedTTLSec      int               `json:"stopped_ttl_sec,omitempty"`
	// AllowRoot lets Nexus run the VM from a root (USER 0) image; it needs
	// AllowRootReason.
	AllowRoot       bool       `json:"allow_root,omitempty"`
	AllowRootReason string     `json:"allow_root_reason,omitempty"`
	UpdatedBy       string     `json:"updated_by,omitempty"`
	CreatedAt       *time.Time `json:"created_at,omitempty"`
	UpdatedAt       *time.Time `json:"updated_at,omitempty"`
}

// WakeDrive is a further drive of a wake spec, attached writable unless
// ReadOnly.
type WakeDrive struct {
	ID       string `json:"id"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

func wakeSpecPath(agentID string) string {
	return "/v1/agents/" + url.PathEscape(agentID) + "/wake-spec"
}

// GetAgentWakeSpec returns the agent's wake spec.
func (c *Client) GetAgentWakeSpec(ctx context.Context, agentID string) (*AgentWakeSpec, error) {
	var out AgentWakeSpec
	return &out, c.do(ctx, http.MethodGet, wakeSpecPath(agentID), nil, &out)
}

// PutAgentWakeSpec creates or replaces the agent's wake spec. AgentID,
// UpdatedBy and the timestamps of spec are ignored.
func (c *Client) PutAgentWakeSpec(ctx context.Context, agentID string, spec AgentWakeSpec) (*AgentWakeSpec, error) {
	spec.AgentID, spec.UpdatedBy, spec.CreatedAt, spec.UpdatedAt = "", "", nil, nil
	var out AgentWakeSpec
	return &out, c.do(ctx, http.MethodPut, wakeSpecPath(agentID), spec, &out)
}

// DeleteAgentWakeSpec deletes the agent's wake spec.
func (c *Client) DeleteAgentWakeSpec(ctx context.Context, agentID string) error {
	return c.do(ctx, http.MethodDelete, wakeSpecPath(agentID), nil, nil)
}
