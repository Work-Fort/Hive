// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// BasePrompt is a DB-driven guardrail profile matched against an agent's
// provider, runtime and model. Patterns are case-insensitive globs with
// `|`-separated alternatives; an empty pattern matches everything.
type BasePrompt struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	ProviderPattern string    `json:"provider_pattern"`
	RuntimePattern  string    `json:"runtime_pattern"`
	ModelPattern    string    `json:"model_pattern"`
	Priority        int       `json:"priority"`
	Enabled         bool      `json:"enabled"`
	Content         string    `json:"content"`
	TeamID          string    `json:"team_id,omitempty"` // empty for system-level prompts
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// CreateBasePromptRequest is the body for CreateBasePrompt. Nil Priority
// defaults to 100; nil Enabled defaults to true.
type CreateBasePromptRequest struct {
	Name            string `json:"name"`
	ProviderPattern string `json:"provider_pattern,omitempty"`
	RuntimePattern  string `json:"runtime_pattern,omitempty"`
	ModelPattern    string `json:"model_pattern,omitempty"`
	Priority        *int   `json:"priority,omitempty"`
	Enabled         *bool  `json:"enabled,omitempty"`
	Content         string `json:"content"`
	TeamID          string `json:"team_id,omitempty"` // limit to members of this team
}

// UpdateBasePromptRequest is the PATCH body for UpdateBasePrompt; nil
// fields are left unchanged.
type UpdateBasePromptRequest struct {
	Name            *string `json:"name,omitempty"`
	ProviderPattern *string `json:"provider_pattern,omitempty"`
	RuntimePattern  *string `json:"runtime_pattern,omitempty"`
	ModelPattern    *string `json:"model_pattern,omitempty"`
	Priority        *int    `json:"priority,omitempty"`
	Enabled         *bool   `json:"enabled,omitempty"`
	Content         *string `json:"content,omitempty"`
	TeamID          *string `json:"team_id,omitempty"` // "" makes the prompt system-level
}

// ListBasePrompts returns every base prompt profile (enabled or not),
// ordered by priority then name.
func (c *Client) ListBasePrompts(ctx context.Context) ([]BasePrompt, error) {
	var out []BasePrompt
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/base-prompts", url.Values{}, &out)
}

// ListTeamBasePrompts returns the base prompt profiles scoped to one team.
func (c *Client) ListTeamBasePrompts(ctx context.Context, teamID string) ([]BasePrompt, error) {
	var out []BasePrompt
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/base-prompts", url.Values{"team_id": {teamID}}, &out)
}

// CreateBasePrompt creates a base prompt profile.
func (c *Client) CreateBasePrompt(ctx context.Context, req CreateBasePromptRequest) (*BasePrompt, error) {
	var out BasePrompt
	return &out, c.do(ctx, http.MethodPost, "/v1/base-prompts", req, &out)
}

// GetBasePrompt returns the profile with the given ID.
func (c *Client) GetBasePrompt(ctx context.Context, id string) (*BasePrompt, error) {
	var out BasePrompt
	return &out, c.do(ctx, http.MethodGet, "/v1/base-prompts/"+url.PathEscape(id), nil, &out)
}

// UpdateBasePrompt partially updates the profile with the given ID.
func (c *Client) UpdateBasePrompt(ctx context.Context, id string, req UpdateBasePromptRequest) (*BasePrompt, error) {
	var out BasePrompt
	return &out, c.do(ctx, http.MethodPatch, "/v1/base-prompts/"+url.PathEscape(id), req, &out)
}

// DeleteBasePrompt deletes the profile with the given ID.
func (c *Client) DeleteBasePrompt(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/base-prompts/"+url.PathEscape(id), nil, nil)
}
