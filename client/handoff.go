// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
)

// handoffPath returns the handoff path of agentID, or of the authenticated
// caller when agentID is empty.
func handoffPath(agentID string) string {
	if agentID == "" {
		agentID = "me"
	}
	return "/v1/agents/" + url.PathEscape(agentID) + "/handoff"
}

// PutHandoff creates or replaces the agent's single handoff. An empty agentID
// means the authenticated caller.
func (c *Client) PutHandoff(ctx context.Context, agentID, content string) (*Handoff, error) {
	var out Handoff
	return &out, c.do(ctx, http.MethodPut, handoffPath(agentID), map[string]string{"content": content}, &out)
}

// GetHandoff returns the agent's handoff without clearing it, or ErrNotFound
// when there is none. An empty agentID means the authenticated caller.
func (c *Client) GetHandoff(ctx context.Context, agentID string) (*Handoff, error) {
	var out Handoff
	return &out, c.do(ctx, http.MethodGet, handoffPath(agentID), nil, &out)
}

// DeleteHandoff clears the agent's handoff. It succeeds when there is none. An
// empty agentID means the authenticated caller.
func (c *Client) DeleteHandoff(ctx context.Context, agentID string) error {
	return c.do(ctx, http.MethodDelete, handoffPath(agentID), nil, nil)
}
