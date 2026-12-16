// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// ToolSetInput is the replaceable part of a ToolSet.
type ToolSetInput struct {
	Description string            `json:"description,omitempty"`
	Packages    []ToolPackage     `json:"packages,omitempty"`
	Binaries    []ToolBinary      `json:"binaries,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Checks      []ToolCheck       `json:"checks,omitempty"`
}

// ToolPackage is an RPM package. An empty Source means the build's default.
type ToolPackage struct {
	Name   string `json:"name"`
	Source string `json:"source,omitempty"`
}

// ToolBinary is a program that is downloaded for each architecture (amd64 or
// arm64).
type ToolBinary struct {
	Name    string                  `json:"name"`
	Version string                  `json:"version"`
	Arch    map[string]ToolDownload `json:"arch"`
}

// ToolDownload is where one architecture's program comes from. Path is empty
// when the download is the program itself.
type ToolDownload struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Path   string `json:"path,omitempty"`
}

// ToolCheck is a script that tests a built image.
type ToolCheck struct {
	Name   string `json:"name"`
	Script string `json:"script"`
}

// ToolSet names the tools that images for agents are built with. Revision rises
// when the content changes.
type ToolSet struct {
	Name string `json:"name"`
	ToolSetInput
	Revision int64 `json:"revision"`
	// Images are the current images, at most one per runtime and node.
	Images    []ToolSetImage `json:"images"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// ToolSetImage is an image that was built from a tool set.
type ToolSetImage struct {
	Runtime     string    `json:"runtime"`
	NodeID      string    `json:"node_id"`
	Image       string    `json:"image"`
	SetRevision int64     `json:"set_revision"`
	ReportedBy  string    `json:"reported_by,omitempty"`
	ReportedAt  time.Time `json:"reported_at"`
}

// ToolSetImageReport reports a built image. SetRevision is the revision of the
// set that the build read.
type ToolSetImageReport struct {
	Runtime     string `json:"runtime"`
	NodeID      string `json:"node_id"`
	Image       string `json:"image"`
	SetRevision int64  `json:"set_revision"`
}

// ToolSetRollout says which agents get a reported image.
type ToolSetRollout struct {
	Image  ToolSetImage `json:"image"`
	Queued []struct {
		AgentID       string `json:"agent_id"`
		ReplacementID string `json:"replacement_id"`
	} `json:"queued"`
	Skipped []struct {
		AgentID string `json:"agent_id"`
		Reason  string `json:"reason"`
	} `json:"skipped"`
}

func toolSetPath(name string) string { return "/v1/tool-sets/" + url.PathEscape(name) }

// ListToolSets returns all tool sets ordered by name.
func (c *Client) ListToolSets(ctx context.Context) ([]ToolSet, error) {
	var out []ToolSet
	return out, c.do(ctx, http.MethodGet, "/v1/tool-sets", nil, &out)
}

// GetToolSet returns a tool set with its current images.
func (c *Client) GetToolSet(ctx context.Context, name string) (*ToolSet, error) {
	var out ToolSet
	return &out, c.do(ctx, http.MethodGet, toolSetPath(name), nil, &out)
}

// PutToolSet creates or replaces a tool set.
func (c *Client) PutToolSet(ctx context.Context, name string, in ToolSetInput) (*ToolSet, error) {
	var out ToolSet
	return &out, c.do(ctx, http.MethodPut, toolSetPath(name), in, &out)
}

// DeleteToolSet deletes a tool set and its reported images. It returns
// ErrConflict while an agent refers to the set.
func (c *Client) DeleteToolSet(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, toolSetPath(name), nil, nil)
}

// ReportToolSetImage makes an image current for its runtime and node, and
// queues the replacement of the agents that should run it.
func (c *Client) ReportToolSetImage(ctx context.Context, name string, in ToolSetImageReport) (*ToolSetRollout, error) {
	var out ToolSetRollout
	return &out, c.do(ctx, http.MethodPost, toolSetPath(name)+"/images", in, &out)
}
