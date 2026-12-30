// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
)

// DirectoryPrincipal is a human ("user") or agent known to Hive.
type DirectoryPrincipal struct {
	Kind        string   `json:"kind"`      // "user" or "agent"
	Principal   string   `json:"principal"` // OIDC sub or agent ID
	Username    string   `json:"username"`  // Sharkfin username; the agent ID for agents
	DisplayName string   `json:"display_name"`
	Teams       []string `json:"teams"`             // sorted team slugs
	TeamID      string   `json:"team_id,omitempty"` // primary team (agents only)
	IsLead      bool     `json:"is_lead"`
	// AgentAccessState says whether an agent may act; empty for users. Only
	// AgentAccessActive allows it.
	AgentAccessState string `json:"agent_access_state,omitempty"`
}

// PrincipalDirectory lists users first, then agents, each ordered by
// username. ETag is opaque: compare it for equality only.
type PrincipalDirectory struct {
	ETag       string               `json:"etag"`
	Principals []DirectoryPrincipal `json:"principals"`
}

// PrincipalDirectoryOptions filters GetPrincipalDirectory.
type PrincipalDirectoryOptions struct {
	// Kind is "user", "agent" or "" for both.
	Kind string
	// Query is a case-insensitive substring of the principal, username or
	// display name.
	Query string
	// ETag of the previous directory with the same filters: the call returns
	// ErrNotModified when nothing changed.
	ETag string
}

// GetPrincipalDirectory returns every known human and agent to a caller with a
// global directory:read. Any other authenticated caller gets itself and those
// it shares a team with, and of their Teams and TeamID only the shared teams.
func (c *Client) GetPrincipalDirectory(ctx context.Context, opts PrincipalDirectoryOptions) (*PrincipalDirectory, error) {
	params := url.Values{}
	if opts.Kind != "" {
		params.Set("kind", opts.Kind)
	}
	if opts.Query != "" {
		params.Set("q", opts.Query)
	}
	path := "/v1/directory/principals"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	header := http.Header{}
	if opts.ETag != "" {
		header.Set("If-None-Match", `"`+opts.ETag+`"`)
	}
	var out PrincipalDirectory
	if err := c.doWithHeader(ctx, http.MethodGet, path, header, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
