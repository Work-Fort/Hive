// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"google.golang.org/protobuf/proto"
)

// Tool accounts are credentials for tools, separate from model accounts.
// Their bodies are workfort.hive.v1 ToolAccount, ToolGrant and
// ListToolBindingsResponse in ProtoJSON. A ToolCredentialSource names where
// the runtime finds the credential (kind "file": a file mounted read-only,
// named by the bare credential name ref); it never holds the secret, and a
// runtime whose file is missing must fail the tool closed.

// ToolAccountUpdate changes a tool account; nil fields stay as they are.
// The ID and tool never change.
type ToolAccountUpdate struct {
	Name             *string                      `json:"name,omitempty"`
	Description      *string                      `json:"description,omitempty"`
	CredentialSource *hivev1.ToolCredentialSource `json:"credential_source,omitempty"`
}

func toolAccountPath(id string) string { return "/v1/tool-accounts/" + url.PathEscape(id) }

// doProto is do with ProtoJSON: body, when set, is encoded with wire.Marshal
// and the response is decoded into out with wire.Unmarshal.
func (c *Client) doProto(ctx context.Context, method, path string, body any, out proto.Message) error {
	if m, ok := body.(proto.Message); ok {
		raw, err := wire.Marshal(m)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		body = json.RawMessage(raw)
	}
	var raw json.RawMessage
	if err := c.do(ctx, method, path, body, &raw); err != nil {
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := wire.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// doProtoList fetches a JSON array of ProtoJSON objects.
func doProtoList[T any, P interface {
	*T
	proto.Message
}](ctx context.Context, c *Client, path string) ([]P, error) {
	var items []json.RawMessage
	if err := c.do(ctx, http.MethodGet, path, nil, &items); err != nil {
		return nil, err
	}
	out := make([]P, len(items))
	for i, raw := range items {
		out[i] = P(new(T))
		if err := wire.Unmarshal(raw, out[i]); err != nil {
			return nil, fmt.Errorf("decode response: %w", err)
		}
	}
	return out, nil
}

// ListToolAccounts returns all tool accounts ordered by name.
func (c *Client) ListToolAccounts(ctx context.Context) ([]*hivev1.ToolAccount, error) {
	return doProtoList[hivev1.ToolAccount](ctx, c, "/v1/tool-accounts")
}

// GetToolAccount returns one tool account.
func (c *Client) GetToolAccount(ctx context.Context, id string) (*hivev1.ToolAccount, error) {
	out := &hivev1.ToolAccount{}
	return out, c.doProto(ctx, http.MethodGet, toolAccountPath(id), nil, out)
}

// CreateToolAccount creates a tool account from in's tool, name, description
// and credential source; Hive assigns the ID and timestamps.
func (c *Client) CreateToolAccount(ctx context.Context, in *hivev1.ToolAccount) (*hivev1.ToolAccount, error) {
	out := &hivev1.ToolAccount{}
	return out, c.doProto(ctx, http.MethodPost, "/v1/tool-accounts", in, out)
}

// UpdateToolAccount changes a tool account's name, description or credential source.
func (c *Client) UpdateToolAccount(ctx context.Context, id string, in ToolAccountUpdate) (*hivev1.ToolAccount, error) {
	out := &hivev1.ToolAccount{}
	return out, c.doProto(ctx, http.MethodPatch, toolAccountPath(id), in, out)
}

// DeleteToolAccount deletes a tool account and its grants.
func (c *Client) DeleteToolAccount(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, toolAccountPath(id), nil, nil)
}

// ListToolGrants returns the agents granted a tool account.
func (c *Client) ListToolGrants(ctx context.Context, id string) ([]*hivev1.ToolGrant, error) {
	return doProtoList[hivev1.ToolGrant](ctx, c, toolAccountPath(id)+"/grants")
}

// GrantToolAccount grants a tool account to an agent.
func (c *Client) GrantToolAccount(ctx context.Context, id, agentID string) (*hivev1.ToolGrant, error) {
	out := &hivev1.ToolGrant{}
	return out, c.doProto(ctx, http.MethodPut, toolAccountPath(id)+"/grants/"+url.PathEscape(agentID), nil, out)
}

// RevokeToolAccount revokes a tool account from an agent.
func (c *Client) RevokeToolAccount(ctx context.Context, id, agentID string) error {
	return c.do(ctx, http.MethodDelete, toolAccountPath(id)+"/grants/"+url.PathEscape(agentID), nil, nil)
}

// MyToolBindings returns the calling agent's tool bindings; none without a grant.
func (c *Client) MyToolBindings(ctx context.Context) (*hivev1.ListToolBindingsResponse, error) {
	out := &hivev1.ListToolBindingsResponse{}
	return out, c.doProto(ctx, http.MethodGet, "/v1/agents/me/tool-bindings", nil, out)
}

// AgentToolBindings returns an agent's tool bindings.
func (c *Client) AgentToolBindings(ctx context.Context, agentID string) (*hivev1.ListToolBindingsResponse, error) {
	out := &hivev1.ListToolBindingsResponse{}
	return out, c.doProto(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agentID)+"/tool-bindings", nil, out)
}
