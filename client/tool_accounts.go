// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// ToolCredentialSource says where a runtime finds a tool credential: Kind
// "file" is a file mounted read-only, named by the bare credential name Ref.
// It never holds the secret. A runtime whose file is missing must fail the
// tool closed.
type ToolCredentialSource struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// ToolAccountInput creates a tool account.
type ToolAccountInput struct {
	Tool             string               `json:"tool"`
	Name             string               `json:"name"`
	Description      string               `json:"description,omitempty"`
	CredentialSource ToolCredentialSource `json:"credential_source"`
}

// ToolAccountUpdate changes a tool account; nil fields stay as they are.
type ToolAccountUpdate struct {
	Name             *string               `json:"name,omitempty"`
	Description      *string               `json:"description,omitempty"`
	CredentialSource *ToolCredentialSource `json:"credential_source,omitempty"`
}

// ToolAccount is one set of credentials for one tool, separate from model
// accounts. ID is stable; usage is recorded against it.
type ToolAccount struct {
	ID               string               `json:"id"`
	Tool             string               `json:"tool"`
	Name             string               `json:"name"`
	Description      string               `json:"description"`
	CredentialSource ToolCredentialSource `json:"credential_source"`
	CreatedAt        time.Time            `json:"created_at"`
	UpdatedAt        time.Time            `json:"updated_at"`
}

// ToolGrant gives a tool account to one agent.
type ToolGrant struct {
	ToolAccountID string    `json:"tool_account_id"`
	AgentID       string    `json:"agent_id"`
	GrantedBy     string    `json:"granted_by,omitempty"`
	GrantedAt     time.Time `json:"granted_at"`
}

// ToolBinding is what a granted agent is given for one tool account.
type ToolBinding struct {
	Tool             string               `json:"tool"`
	ToolAccountID    string               `json:"tool_account_id"`
	CredentialSource ToolCredentialSource `json:"credential_source"`
}

func toolAccountPath(id string) string { return "/v1/tool-accounts/" + url.PathEscape(id) }

// ListToolAccounts returns all tool accounts ordered by name.
func (c *Client) ListToolAccounts(ctx context.Context) ([]ToolAccount, error) {
	var out []ToolAccount
	return out, c.do(ctx, http.MethodGet, "/v1/tool-accounts", nil, &out)
}

// GetToolAccount returns one tool account.
func (c *Client) GetToolAccount(ctx context.Context, id string) (*ToolAccount, error) {
	var out ToolAccount
	return &out, c.do(ctx, http.MethodGet, toolAccountPath(id), nil, &out)
}

// CreateToolAccount creates a tool account; Hive assigns its ID.
func (c *Client) CreateToolAccount(ctx context.Context, in ToolAccountInput) (*ToolAccount, error) {
	var out ToolAccount
	return &out, c.do(ctx, http.MethodPost, "/v1/tool-accounts", in, &out)
}

// UpdateToolAccount changes a tool account's name, description or credential source.
func (c *Client) UpdateToolAccount(ctx context.Context, id string, in ToolAccountUpdate) (*ToolAccount, error) {
	var out ToolAccount
	return &out, c.do(ctx, http.MethodPatch, toolAccountPath(id), in, &out)
}

// DeleteToolAccount deletes a tool account and its grants.
func (c *Client) DeleteToolAccount(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, toolAccountPath(id), nil, nil)
}

// ListToolGrants returns the agents granted a tool account.
func (c *Client) ListToolGrants(ctx context.Context, id string) ([]ToolGrant, error) {
	var out []ToolGrant
	return out, c.do(ctx, http.MethodGet, toolAccountPath(id)+"/grants", nil, &out)
}

// GrantToolAccount grants a tool account to an agent.
func (c *Client) GrantToolAccount(ctx context.Context, id, agentID string) (*ToolGrant, error) {
	var out ToolGrant
	return &out, c.do(ctx, http.MethodPut, toolAccountPath(id)+"/grants/"+url.PathEscape(agentID), nil, &out)
}

// RevokeToolAccount revokes a tool account from an agent.
func (c *Client) RevokeToolAccount(ctx context.Context, id, agentID string) error {
	return c.do(ctx, http.MethodDelete, toolAccountPath(id)+"/grants/"+url.PathEscape(agentID), nil, nil)
}

// MyToolBindings returns the calling agent's tool bindings; none without a grant.
func (c *Client) MyToolBindings(ctx context.Context) ([]ToolBinding, error) {
	var out struct {
		Bindings []ToolBinding `json:"bindings"`
	}
	return out.Bindings, c.do(ctx, http.MethodGet, "/v1/agents/me/tool-bindings", nil, &out)
}

// AgentToolBindings returns an agent's tool bindings.
func (c *Client) AgentToolBindings(ctx context.Context, agentID string) ([]ToolBinding, error) {
	var out struct {
		Bindings []ToolBinding `json:"bindings"`
	}
	return out.Bindings, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agentID)+"/tool-bindings", nil, &out)
}
