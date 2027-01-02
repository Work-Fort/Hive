// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// MemoryOption sets an optional field of a memory document create or update.
type MemoryOption func(body map[string]string)

// WithLoad sets a memory document's load: LoadAlways (provisioned, the
// default on create) or LoadReference (left out of provisioning, only counted;
// found with SearchMemory). Updates without it keep the current load.
func WithLoad(load string) MemoryOption {
	return func(body map[string]string) {
		if load != "" {
			body["load"] = load
		}
	}
}

// baseRevisionKey holds the base revision in a MemoryOption's body until
// memoryBody makes it a number.
const baseRevisionKey = "base_revision"

// WithBaseRevision makes an update fail with a DocumentConflictError, saving
// nothing, unless rev is still the document's current revision
// (Document.Revision). Creates refuse it.
func WithBaseRevision(rev int) MemoryOption {
	return func(body map[string]string) { body[baseRevisionKey] = strconv.Itoa(rev) }
}

// DocumentWriteOption changes a delete, restore or marks write of a document.
type DocumentWriteOption func(http.Header)

// IfDocumentRevision makes the write fail with a DocumentConflictError,
// changing nothing, unless rev is still the document's current revision
// (Document.Revision). For a deleted document, that is its deletion.
func IfDocumentRevision(rev int) DocumentWriteOption {
	return func(h http.Header) { h.Set("If-Match", `"`+strconv.Itoa(rev)+`"`) }
}

func documentWriteHeader(opts []DocumentWriteOption) http.Header {
	h := http.Header{}
	for _, o := range opts {
		o(h)
	}
	return h
}

// Memory document loads.
const (
	LoadAlways    = "always"
	LoadReference = "reference"
	// LoadScaffold documents hold examples and procedures: reference for
	// frontier models, loaded at start for standard and basic ones.
	LoadScaffold = "scaffold"
)

func memoryBody(title, content string, opts []MemoryOption) map[string]any {
	fields := map[string]string{"title": title, "content": content}
	for _, o := range opts {
		o(fields)
	}
	body := make(map[string]any, len(fields))
	for k, v := range fields {
		body[k] = v
	}
	if rev, ok := fields[baseRevisionKey]; ok {
		body[baseRevisionKey] = json.Number(rev)
	}
	return body
}

// MemorySearchOptions narrows SearchMemory. Zero values mean every level, every
// owner and the server's default limit.
type MemorySearchOptions struct {
	Level string // org, team, project or agent
	Owner string // team, project or agent ID or name
	Limit int
}

// SearchMemory full-text searches the memory documents the caller may read,
// best match first, including reference documents.
func (c *Client) SearchMemory(ctx context.Context, query string, opts MemorySearchOptions) ([]MemorySearchResult, error) {
	v := url.Values{"q": {query}}
	if opts.Level != "" {
		v.Set("level", opts.Level)
	}
	if opts.Owner != "" {
		v.Set("owner", opts.Owner)
	}
	if opts.Limit > 0 {
		v.Set("limit", strconv.Itoa(opts.Limit))
	}
	var out []MemorySearchResult
	return out, c.do(ctx, http.MethodGet, "/v1/memory/search?"+v.Encode(), nil, &out)
}

// ReviewMemory lists the memory a reviewer at level (org, project, team or
// agent) sees: the memory of owner (a team, project or agent ID or name; empty
// for org) and of the levels below it, with content when withContent is set.
func (c *Client) ReviewMemory(ctx context.Context, level, owner string, withContent bool) (*MemoryReview, error) {
	v := url.Values{"level": {level}}
	if owner != "" {
		v.Set("owner", owner)
	}
	if withContent {
		v.Set("content", "true")
	}
	var out MemoryReview
	return &out, c.do(ctx, http.MethodGet, "/v1/memory/review?"+v.Encode(), nil, &out)
}

// MemoryMarks changes the review marks of a memory document; nil keeps a
// mark.
type MemoryMarks struct {
	// GivenBy names the person who gave the rule; "" clears it.
	GivenBy *string `json:"given_by,omitempty"`
	// PromotedFrom replaces the sources of a promoted rule; empty clears it.
	PromotedFrom *[]MemorySource `json:"promoted_from,omitempty"`
}

// SetMemoryMarks changes the review marks of memory document id.
func (c *Client) SetMemoryMarks(ctx context.Context, id string, m MemoryMarks, opts ...DocumentWriteOption) (*Document, error) {
	var out Document
	return &out, c.doWithHeader(ctx, http.MethodPatch, "/v1/memory/"+url.PathEscape(id)+"/marks", documentWriteHeader(opts), m, &out)
}

// ListRoleDocuments returns all documents attached to the given role.
func (c *Client) ListRoleDocuments(ctx context.Context, roleID string) ([]Document, error) {
	var out []Document
	return out, c.do(ctx, http.MethodGet, "/v1/roles/"+roleID+"/documents", nil, &out)
}

// CreateRoleDocument adds a new document to the given role.
func (c *Client) CreateRoleDocument(ctx context.Context, roleID, title, content string) (*Document, error) {
	body := map[string]string{"title": title, "content": content}
	var out Document
	return &out, c.do(ctx, http.MethodPost, "/v1/roles/"+roleID+"/documents", body, &out)
}

// GetDocument returns the document with the given ID.
func (c *Client) GetDocument(ctx context.Context, id string) (*Document, error) {
	var out Document
	return &out, c.do(ctx, http.MethodGet, "/v1/documents/"+id, nil, &out)
}

// UpdateDocument updates the title and content of the document with the given ID.
func (c *Client) UpdateDocument(ctx context.Context, id, title, content string, opts ...MemoryOption) (*Document, error) {
	body := memoryBody(title, content, opts)
	var out Document
	return &out, c.do(ctx, http.MethodPut, "/v1/documents/"+id, body, &out)
}

// DeleteDocument deletes the document with the given ID.
func (c *Client) DeleteDocument(ctx context.Context, id string, opts ...DocumentWriteOption) error {
	return c.doWithHeader(ctx, http.MethodDelete, "/v1/documents/"+id, documentWriteHeader(opts), nil, nil)
}

// RevisionListOptions selects a page of ListDocumentRevisions. Zero values mean
// the newest versions and the server's default limit.
type RevisionListOptions struct {
	Before int // only versions with a lower number
	Limit  int
}

// ListDocumentRevisions returns the versions of a document, newest first and
// without content. It also works after the document was deleted. ErrNotFound
// for an unknown document and for one the caller may not read.
func (c *Client) ListDocumentRevisions(ctx context.Context, id string, opts RevisionListOptions) (*DocumentRevisionPage, error) {
	v := url.Values{}
	if opts.Before > 0 {
		v.Set("before", strconv.Itoa(opts.Before))
	}
	if opts.Limit > 0 {
		v.Set("limit", strconv.Itoa(opts.Limit))
	}
	path := "/v1/documents/" + url.PathEscape(id) + "/revisions"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out DocumentRevisionPage
	return &out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// DeletedListOptions selects a page of ListDeletedDocuments. Zero values mean
// every level and owner, and the first page.
type DeletedListOptions struct {
	Level  string // org, team, project, agent or role
	Owner  string // team, project, agent or role ID
	Cursor int    // NextCursor of the previous page
}

// ListDeletedDocuments returns the deleted documents that the caller could read
// while they existed, newest deletion first and without content.
func (c *Client) ListDeletedDocuments(ctx context.Context, opts DeletedListOptions) (*DeletedDocumentPage, error) {
	v := url.Values{}
	if opts.Level != "" {
		v.Set("level", opts.Level)
	}
	if opts.Owner != "" {
		v.Set("owner", opts.Owner)
	}
	if opts.Cursor > 0 {
		v.Set("cursor", strconv.Itoa(opts.Cursor))
	}
	path := "/v1/documents/deleted"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var out DeletedDocumentPage
	return &out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetDocumentRevision returns one version of a document with its content.
func (c *Client) GetDocumentRevision(ctx context.Context, id string, number int) (*DocumentRevision, error) {
	var out DocumentRevision
	return &out, c.do(ctx, http.MethodGet, "/v1/documents/"+url.PathEscape(id)+"/revisions/"+strconv.Itoa(number), nil, &out)
}

// RestoreDocumentRevision writes a version of a document as a new version and
// returns the document. A deleted document comes back under its ID. Purged
// versions cannot be restored (a conflict error).
func (c *Client) RestoreDocumentRevision(ctx context.Context, id string, number int, opts ...DocumentWriteOption) (*Document, error) {
	var out Document
	return &out, c.doWithHeader(ctx, http.MethodPost, "/v1/documents/"+url.PathEscape(id)+"/revisions/"+strconv.Itoa(number)+"/restore", documentWriteHeader(opts), nil, &out)
}

// PurgeDocumentRevisions removes the title and content of old versions for
// good. It needs the history:purge permission.
func (c *Client) PurgeDocumentRevisions(ctx context.Context, req PurgeRevisionsRequest) (*PurgeResult, error) {
	var out PurgeResult
	return &out, c.do(ctx, http.MethodPost, "/v1/document-revisions/purge", req, &out)
}

// ListAgentMemory returns all memory documents attached to the given agent.
func (c *Client) ListAgentMemory(ctx context.Context, agentID string) ([]Document, error) {
	var out []Document
	return out, c.do(ctx, http.MethodGet, "/v1/agents/"+agentID+"/memory", nil, &out)
}

// CreateAgentMemory adds a new memory document to the given agent.
func (c *Client) CreateAgentMemory(ctx context.Context, agentID, title, content string, opts ...MemoryOption) (*Document, error) {
	body := memoryBody(title, content, opts)
	var out Document
	return &out, c.do(ctx, http.MethodPost, "/v1/agents/"+agentID+"/memory", body, &out)
}

// GetMemory returns an agent or team memory document.
func (c *Client) GetMemory(ctx context.Context, id string) (*Document, error) {
	var out Document
	return &out, c.do(ctx, http.MethodGet, "/v1/memory/"+url.PathEscape(id), nil, &out)
}

func teamMemoryPath(teamID string) string {
	return "/v1/teams/" + url.PathEscape(teamID) + "/memory"
}

// ListTeamMemory returns the shared memory documents of a team, most recently
// updated first.
func (c *Client) ListTeamMemory(ctx context.Context, teamID string) ([]Document, error) {
	var out []Document
	return out, c.do(ctx, http.MethodGet, teamMemoryPath(teamID), nil, &out)
}

// CreateTeamMemory adds a shared memory document to a team.
func (c *Client) CreateTeamMemory(ctx context.Context, teamID, title, content string, opts ...MemoryOption) (*Document, error) {
	body := memoryBody(title, content, opts)
	var out Document
	return &out, c.do(ctx, http.MethodPost, teamMemoryPath(teamID), body, &out)
}

// UpdateTeamMemory replaces the title and content of a team memory document.
func (c *Client) UpdateTeamMemory(ctx context.Context, teamID, id, title, content string, opts ...MemoryOption) (*Document, error) {
	body := memoryBody(title, content, opts)
	var out Document
	return &out, c.do(ctx, http.MethodPut, teamMemoryPath(teamID)+"/"+url.PathEscape(id), body, &out)
}

// DeleteTeamMemory deletes a team memory document.
func (c *Client) DeleteTeamMemory(ctx context.Context, teamID, id string, opts ...DocumentWriteOption) error {
	return c.doWithHeader(ctx, http.MethodDelete, teamMemoryPath(teamID)+"/"+url.PathEscape(id), documentWriteHeader(opts), nil, nil)
}

const orgMemoryPath = "/v1/org/memory"

// ListOrgMemory returns the organization memory documents, shared by every
// agent, most recently updated first.
func (c *Client) ListOrgMemory(ctx context.Context) ([]Document, error) {
	var out []Document
	return out, c.do(ctx, http.MethodGet, orgMemoryPath, nil, &out)
}

// CreateOrgMemory adds an organization memory document.
func (c *Client) CreateOrgMemory(ctx context.Context, title, content string, opts ...MemoryOption) (*Document, error) {
	body := memoryBody(title, content, opts)
	var out Document
	return &out, c.do(ctx, http.MethodPost, orgMemoryPath, body, &out)
}

// UpdateOrgMemory replaces the title and content of an organization memory
// document.
func (c *Client) UpdateOrgMemory(ctx context.Context, id, title, content string, opts ...MemoryOption) (*Document, error) {
	body := memoryBody(title, content, opts)
	var out Document
	return &out, c.do(ctx, http.MethodPut, orgMemoryPath+"/"+url.PathEscape(id), body, &out)
}

// DeleteOrgMemory deletes an organization memory document.
func (c *Client) DeleteOrgMemory(ctx context.Context, id string, opts ...DocumentWriteOption) error {
	return c.doWithHeader(ctx, http.MethodDelete, orgMemoryPath+"/"+url.PathEscape(id), documentWriteHeader(opts), nil, nil)
}

func projectMemoryPath(project string) string {
	return "/v1/projects/" + url.PathEscape(project) + "/memory"
}

// ListProjectMemory returns the shared memory documents of a project (ID or
// name), most recently updated first.
func (c *Client) ListProjectMemory(ctx context.Context, project string) ([]Document, error) {
	var out []Document
	return out, c.do(ctx, http.MethodGet, projectMemoryPath(project), nil, &out)
}

// CreateProjectMemory adds a shared memory document to a project (ID or name).
func (c *Client) CreateProjectMemory(ctx context.Context, project, title, content string, opts ...MemoryOption) (*Document, error) {
	body := memoryBody(title, content, opts)
	var out Document
	return &out, c.do(ctx, http.MethodPost, projectMemoryPath(project), body, &out)
}

// UpdateProjectMemory replaces the title and content of a project memory
// document.
func (c *Client) UpdateProjectMemory(ctx context.Context, project, id, title, content string, opts ...MemoryOption) (*Document, error) {
	body := memoryBody(title, content, opts)
	var out Document
	return &out, c.do(ctx, http.MethodPut, projectMemoryPath(project)+"/"+url.PathEscape(id), body, &out)
}

// DeleteProjectMemory deletes a project memory document.
func (c *Client) DeleteProjectMemory(ctx context.Context, project, id string, opts ...DocumentWriteOption) error {
	return c.doWithHeader(ctx, http.MethodDelete, projectMemoryPath(project)+"/"+url.PathEscape(id), documentWriteHeader(opts), nil, nil)
}

// GetLoadedDocuments returns the document versions provisioning served to an
// agent at a time (the newest set recorded at or before it; zero means now).
// Documents the caller may not read are left out and counted in Hidden.
// ErrNotFound when nothing was recorded by then.
func (c *Client) GetLoadedDocuments(ctx context.Context, agentID string, at time.Time) (*LoadedDocuments, error) {
	path := "/v1/agents/" + url.PathEscape(agentID) + "/loaded-documents"
	if !at.IsZero() {
		path += "?" + url.Values{"at": {at.UTC().Format(time.RFC3339Nano)}}.Encode()
	}
	var out LoadedDocuments
	return &out, c.do(ctx, http.MethodGet, path, nil, &out)
}
