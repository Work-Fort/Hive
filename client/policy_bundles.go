// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"
)

// PolicyBundleList is the response of ListPolicyBundles.
type PolicyBundleList struct {
	Revision int64              `json:"revision"`
	Bundles  []*policyv1.Bundle `json:"bundles"`
}

// BundleAssignmentList is the response of ListBundleAssignments.
type BundleAssignmentList struct {
	Revision    int64                        `json:"revision"`
	Assignments []*policyv1.BundleAssignment `json:"assignments"`
}

// BundleWriteOption changes a bundle or assignment write.
type BundleWriteOption func(http.Header)

// IfBundlesRevision makes a bundle or assignment write fail with
// ErrConflict (409), saving nothing, unless rev is still the current bundles
// revision (PolicyBundleList.Revision, or the ETag of a list or get). A
// non-positive rev sends no condition.
func IfBundlesRevision(rev int64) BundleWriteOption {
	return func(h http.Header) {
		if rev > 0 {
			h.Set("If-Match", `"`+strconv.FormatInt(rev, 10)+`"`)
		}
	}
}

func bundleWriteHeader(opts []BundleWriteOption) http.Header {
	h := http.Header{}
	for _, o := range opts {
		o(h)
	}
	return h
}

// ListPolicyBundles lists shared permission bundles.
func (c *Client) ListPolicyBundles(ctx context.Context) (*PolicyBundleList, error) {
	var out PolicyBundleList
	return &out, c.do(ctx, http.MethodGet, "/v1/policy/bundles", nil, &out)
}

// GetPolicyBundle returns a shared permission bundle by name.
func (c *Client) GetPolicyBundle(ctx context.Context, name string) (*policyv1.Bundle, error) {
	out := &policyv1.Bundle{}
	return out, c.do(ctx, http.MethodGet, "/v1/policy/bundles/"+url.PathEscape(name), nil, out)
}

// CreatePolicyBundle creates a shared permission bundle.
func (c *Client) CreatePolicyBundle(ctx context.Context, bundle *policyv1.Bundle, opts ...BundleWriteOption) (*policyv1.Bundle, error) {
	out := &policyv1.Bundle{}
	return out, c.doWithHeader(ctx, http.MethodPost, "/v1/policy/bundles", bundleWriteHeader(opts), bundle, out)
}

// UpdatePolicyBundle replaces a shared permission bundle.
func (c *Client) UpdatePolicyBundle(ctx context.Context, name string, bundle *policyv1.Bundle, opts ...BundleWriteOption) (*policyv1.Bundle, error) {
	out := &policyv1.Bundle{}
	return out, c.doWithHeader(ctx, http.MethodPut, "/v1/policy/bundles/"+url.PathEscape(name), bundleWriteHeader(opts), bundle, out)
}

// DeletePolicyBundle deletes a shared permission bundle without assignments.
func (c *Client) DeletePolicyBundle(ctx context.Context, name string, opts ...BundleWriteOption) error {
	return c.doWithHeader(ctx, http.MethodDelete, "/v1/policy/bundles/"+url.PathEscape(name), bundleWriteHeader(opts), nil, nil)
}

// ListBundleAssignments lists Hive's central bundle assignments.
func (c *Client) ListBundleAssignments(ctx context.Context) (*BundleAssignmentList, error) {
	var out BundleAssignmentList
	return &out, c.do(ctx, http.MethodGet, "/v1/policy/assignments", nil, &out)
}

// GetBundleAssignment returns a central bundle assignment by ID.
func (c *Client) GetBundleAssignment(ctx context.Context, id string) (*policyv1.BundleAssignment, error) {
	out := &policyv1.BundleAssignment{}
	return out, c.do(ctx, http.MethodGet, "/v1/policy/assignments/"+url.PathEscape(id), nil, out)
}

// CreateBundleAssignment creates a central bundle assignment.
func (c *Client) CreateBundleAssignment(ctx context.Context, a *policyv1.BundleAssignment, opts ...BundleWriteOption) (*policyv1.BundleAssignment, error) {
	out := &policyv1.BundleAssignment{}
	return out, c.doWithHeader(ctx, http.MethodPost, "/v1/policy/assignments", bundleWriteHeader(opts), a, out)
}

// UpdateBundleAssignment replaces a central bundle assignment.
func (c *Client) UpdateBundleAssignment(ctx context.Context, id string, a *policyv1.BundleAssignment, opts ...BundleWriteOption) (*policyv1.BundleAssignment, error) {
	out := &policyv1.BundleAssignment{}
	return out, c.doWithHeader(ctx, http.MethodPut, "/v1/policy/assignments/"+url.PathEscape(id), bundleWriteHeader(opts), a, out)
}

// DeleteBundleAssignment deletes a central bundle assignment.
func (c *Client) DeleteBundleAssignment(ctx context.Context, id string, opts ...BundleWriteOption) error {
	return c.doWithHeader(ctx, http.MethodDelete, "/v1/policy/assignments/"+url.PathEscape(id), bundleWriteHeader(opts), nil, nil)
}

// PolicyBundlesRevision is the metadata of a saved revision of the shared
// bundles (workfort.policy.v1 PolicyRevision field names).
type PolicyBundlesRevision struct {
	Revision       int64     `json:"revision"`
	Sha256         string    `json:"sha256"`
	CreatedBy      string    `json:"created_by,omitempty"`
	Note           string    `json:"note,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	RolledBackFrom *int64    `json:"rolled_back_from,omitempty"`
}

// PolicyBundlesRevisionList is one page of ListPolicyBundlesRevisions.
type PolicyBundlesRevisionList struct {
	Revisions  []PolicyBundlesRevision `json:"revisions"`
	NextBefore *int64                  `json:"next_before,omitempty"`
}

// PolicyBundlesRevisionSnapshot is a saved revision with its content.
type PolicyBundlesRevisionSnapshot struct {
	Revision    PolicyBundlesRevision        `json:"revision"`
	Bundles     []*policyv1.Bundle           `json:"bundles"`
	Assignments []*policyv1.BundleAssignment `json:"assignments"`
}

// PolicyBundlesRollback is the response of RollbackPolicyBundles.
type PolicyBundlesRollback struct {
	Saved    bool                  `json:"saved"`
	Revision PolicyBundlesRevision `json:"revision"`
}

// ListPolicyBundlesRevisions lists saved revisions older than before (0 =
// newest), newest first; limit 0 uses the server default.
func (c *Client) ListPolicyBundlesRevisions(ctx context.Context, before int64, limit int) (*PolicyBundlesRevisionList, error) {
	q := url.Values{}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/policy/bundles/revisions"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out PolicyBundlesRevisionList
	return &out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetPolicyBundlesRevision returns a saved revision with its bundles and
// assignments.
func (c *Client) GetPolicyBundlesRevision(ctx context.Context, revision int64) (*PolicyBundlesRevisionSnapshot, error) {
	var out PolicyBundlesRevisionSnapshot
	return &out, c.do(ctx, http.MethodGet, "/v1/policy/bundles/revisions/"+strconv.FormatInt(revision, 10), nil, &out)
}

// RollbackPolicyBundles restores the bundles and assignments of revision
// as a new revision. A non-nil baseRevision makes the call fail unless it
// is still the current revision.
func (c *Client) RollbackPolicyBundles(ctx context.Context, revision int64, baseRevision *int64, note string) (*PolicyBundlesRollback, error) {
	body := map[string]any{"revision": revision}
	if baseRevision != nil {
		body["base_revision"] = *baseRevision
	}
	if note != "" {
		body["note"] = note
	}
	var out PolicyBundlesRollback
	return &out, c.do(ctx, http.MethodPost, "/v1/policy/bundles/rollback", body, &out)
}
