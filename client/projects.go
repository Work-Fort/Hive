// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Project is an application or service that some agents of a team work on.
type Project struct {
	ID     string `json:"ID"`
	Name   string `json:"Name"`
	TeamID string `json:"TeamID"`
	// Memory is the project's memory switch: "enabled" or "disabled".
	Memory    string    `json:"memory,omitempty"`
	CreatedAt time.Time `json:"CreatedAt"`
	UpdatedAt time.Time `json:"UpdatedAt"`
}

// CreateProject creates the project name in team teamID.
func (c *Client) CreateProject(ctx context.Context, name, teamID string) (*Project, error) {
	body := map[string]string{"name": name, "team_id": teamID}
	var out Project
	return &out, c.do(ctx, http.MethodPost, "/v1/projects", body, &out)
}

// ListProjects lists the projects the caller may read, only those of teamID
// when it is set.
func (c *Client) ListProjects(ctx context.Context, teamID string) ([]Project, error) {
	path := "/v1/projects"
	if teamID != "" {
		path += "?team_id=" + url.QueryEscape(teamID)
	}
	var out []Project
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetProject returns a project by ID or name.
func (c *Client) GetProject(ctx context.Context, ref string) (*Project, error) {
	var out Project
	return &out, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(ref), nil, &out)
}

// UpdateProject renames the project ref (ID or name) and/or moves it to team
// teamID. An empty name or teamID keeps the current value. Moving needs
// agent:manage on both teams; a rename is refused while agents belong to the
// project.
func (c *Client) UpdateProject(ctx context.Context, ref, name, teamID string) (*Project, error) {
	body := map[string]string{}
	if name != "" {
		body["name"] = name
	}
	if teamID != "" {
		body["team_id"] = teamID
	}
	var out Project
	return &out, c.do(ctx, http.MethodPatch, "/v1/projects/"+url.PathEscape(ref), body, &out)
}

// SetProjectMemory sets the memory switch of project ref (ID or name) to
// "enabled" or "disabled". It needs team:manage on the project's team.
func (c *Client) SetProjectMemory(ctx context.Context, ref, mode string) (*Project, error) {
	var out Project
	return &out, c.do(ctx, http.MethodPatch, "/v1/projects/"+url.PathEscape(ref), map[string]string{"memory": mode}, &out)
}

// DeleteProject deletes a project (ID or name) and its memory. It fails while
// agents belong to the project.
func (c *Client) DeleteProject(ctx context.Context, ref string) error {
	return c.do(ctx, http.MethodDelete, "/v1/projects/"+url.PathEscape(ref), nil, nil)
}
