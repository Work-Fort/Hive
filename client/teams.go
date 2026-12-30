// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
)

// ListTeams returns all teams.
func (c *Client) ListTeams(ctx context.Context) ([]Team, error) {
	var out []Team
	return out, c.do(ctx, http.MethodGet, "/v1/teams", nil, &out)
}

// CreateTeam creates a new team with the given name.
func (c *Client) CreateTeam(ctx context.Context, name string) (*Team, error) {
	return c.CreateTeamWithInput(ctx, CreateTeamInput{Name: name})
}

// CreateTeamWithInput creates a new team. Returns ErrConflict when the name,
// slug or handle is taken; deleted teams keep their name and slug reserved.
// With OrgMemoryNone, read the team back with GetTeam and check
// WithoutOrgMemory before adding agents: success alone proves nothing.
func (c *Client) CreateTeamWithInput(ctx context.Context, in CreateTeamInput) (*Team, error) {
	var out Team
	return &out, c.do(ctx, http.MethodPost, "/v1/teams", in, &out)
}

// GetTeam returns the team with the given ID.
func (c *Client) GetTeam(ctx context.Context, id string) (*Team, error) {
	var out Team
	return &out, c.do(ctx, http.MethodGet, "/v1/teams/"+id, nil, &out)
}

// UpdateTeam renames the team with the given ID.
func (c *Client) UpdateTeam(ctx context.Context, id, name string) (*Team, error) {
	body := map[string]string{"name": name}
	var out Team
	return &out, c.do(ctx, http.MethodPut, "/v1/teams/"+id, body, &out)
}

// UpdateTeamWithInput changes the fields of the team that are set in in.
func (c *Client) UpdateTeamWithInput(ctx context.Context, id string, in UpdateTeamInput) (*Team, error) {
	var out Team
	return &out, c.do(ctx, http.MethodPatch, "/v1/teams/"+url.PathEscape(id), in, &out)
}

// DeleteTeam deletes the team with the given ID. Returns ErrConflict if the
// team has dependent agents or tasks.
func (c *Client) DeleteTeam(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/teams/"+id, nil, nil)
}

// GetTeamDirectory returns all live teams with their effective members. Pass
// the ETag of the previous directory to get ErrNotModified when nothing
// changed, or "" to always fetch it.
func (c *Client) GetTeamDirectory(ctx context.Context, etag string) (*TeamDirectory, error) {
	header := http.Header{}
	if etag != "" {
		header.Set("If-None-Match", `"`+etag+`"`)
	}
	var out TeamDirectory
	if err := c.doWithHeader(ctx, http.MethodGet, "/v1/directory/teams", header, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListTeamMembers returns the effective members of a team.
func (c *Client) ListTeamMembers(ctx context.Context, teamID string) ([]TeamMember, error) {
	var out []TeamMember
	return out, c.do(ctx, http.MethodGet, "/v1/teams/"+url.PathEscape(teamID)+"/members", nil, &out)
}

// UpsertTeamMember creates or replaces an explicit team member. An empty
// Username of an agent defaults to its principal.
func (c *Client) UpsertTeamMember(ctx context.Context, teamID string, m DirectoryMember) (*TeamMember, error) {
	var out TeamMember
	return &out, c.do(ctx, http.MethodPut, "/v1/teams/"+url.PathEscape(teamID)+"/members", m, &out)
}

// RemoveTeamMember removes an explicit team member.
func (c *Client) RemoveTeamMember(ctx context.Context, teamID, kind, principal string) error {
	return c.do(ctx, http.MethodDelete, "/v1/teams/"+url.PathEscape(teamID)+"/members/"+
		url.PathEscape(kind)+"/"+url.PathEscape(principal), nil, nil)
}
