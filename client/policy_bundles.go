// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"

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
func (c *Client) CreatePolicyBundle(ctx context.Context, bundle *policyv1.Bundle) (*policyv1.Bundle, error) {
	out := &policyv1.Bundle{}
	return out, c.do(ctx, http.MethodPost, "/v1/policy/bundles", bundle, out)
}

// UpdatePolicyBundle replaces a shared permission bundle.
func (c *Client) UpdatePolicyBundle(ctx context.Context, name string, bundle *policyv1.Bundle) (*policyv1.Bundle, error) {
	out := &policyv1.Bundle{}
	return out, c.do(ctx, http.MethodPut, "/v1/policy/bundles/"+url.PathEscape(name), bundle, out)
}

// DeletePolicyBundle deletes a shared permission bundle without assignments.
func (c *Client) DeletePolicyBundle(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/policy/bundles/"+url.PathEscape(name), nil, nil)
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
func (c *Client) CreateBundleAssignment(ctx context.Context, a *policyv1.BundleAssignment) (*policyv1.BundleAssignment, error) {
	out := &policyv1.BundleAssignment{}
	return out, c.do(ctx, http.MethodPost, "/v1/policy/assignments", a, out)
}

// UpdateBundleAssignment replaces a central bundle assignment.
func (c *Client) UpdateBundleAssignment(ctx context.Context, id string, a *policyv1.BundleAssignment) (*policyv1.BundleAssignment, error) {
	out := &policyv1.BundleAssignment{}
	return out, c.do(ctx, http.MethodPut, "/v1/policy/assignments/"+url.PathEscape(id), a, out)
}

// DeleteBundleAssignment deletes a central bundle assignment.
func (c *Client) DeleteBundleAssignment(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/policy/assignments/"+url.PathEscape(id), nil, nil)
}
