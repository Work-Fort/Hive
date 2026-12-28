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

// PutHandoff is PutHandoffWithProof without a proof. Hive never returns such a
// handoff, and refuses it when there is a verified one.
func (c *Client) PutHandoff(ctx context.Context, agentID, content string) (*Handoff, error) {
	return c.PutHandoffWithProof(ctx, agentID, content, "")
}

// PutHandoffWithProof creates or replaces the agent's single handoff.
// contextRef is the HandoffContextRef of the provisioning that the session
// booted with. A 409 or 412 is final: discard the content, and never send it
// again with a newer proof. An empty agentID means the authenticated caller.
func (c *Client) PutHandoffWithProof(ctx context.Context, agentID, content, contextRef string) (*Handoff, error) {
	body := map[string]string{"content": content}
	if contextRef != "" {
		body["context_ref"] = contextRef
	}
	var out Handoff
	return &out, c.do(ctx, http.MethodPut, handoffPath(agentID), body, &out)
}

// GetHandoff returns the agent's handoff without clearing it, or ErrNotFound
// when there is none. An empty agentID means the authenticated caller.
func (c *Client) GetHandoff(ctx context.Context, agentID string) (*Handoff, error) {
	var out Handoff
	return &out, c.do(ctx, http.MethodGet, handoffPath(agentID), nil, &out)
}

// DeleteHandoff is DeleteHandoffVersion without a version, which only succeeds
// when there is no verified handoff.
func (c *Client) DeleteHandoff(ctx context.Context, agentID string) error {
	return c.DeleteHandoffVersion(ctx, agentID, "")
}

// DeleteHandoffVersion clears the agent's handoff if it still is the one with
// noteVersion, else it fails with 412. It succeeds when there is none. An empty
// agentID means the authenticated caller.
func (c *Client) DeleteHandoffVersion(ctx context.Context, agentID, noteVersion string) error {
	var header http.Header
	if noteVersion != "" {
		header = http.Header{"If-Match": {`"` + noteVersion + `"`}}
	}
	return c.doWithHeader(ctx, http.MethodDelete, handoffPath(agentID), header, nil, nil)
}
