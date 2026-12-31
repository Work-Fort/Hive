// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
)

// GetPolicy returns the active authorization policy.
func (c *Client) GetPolicy(ctx context.Context) (*Policy, error) {
	var out Policy
	return &out, c.do(ctx, http.MethodGet, "/v1/policy", nil, &out)
}

// EvaluatePolicy dry-runs an authorization decision.
func (c *Client) EvaluatePolicy(ctx context.Context, input PolicyEvaluateInput) (*PolicyDecision, error) {
	var out PolicyDecision
	return &out, c.do(ctx, http.MethodPost, "/v1/policy/evaluate", input, &out)
}

// ImportPolicy imports a HuJSON permissions document. It needs
// policy:manage, and policy:admin to change super-admin rules or protected groups.
func (c *Client) ImportPolicy(ctx context.Context, input PolicyImportInput) (*PolicyImportResult, error) {
	var out PolicyImportResult
	return &out, c.do(ctx, http.MethodPost, "/v1/policy/import", input, &out)
}

// ListPolicyGroups lists policy groups.
func (c *Client) ListPolicyGroups(ctx context.Context) ([]PolicyGroup, error) {
	var out []PolicyGroup
	return out, c.do(ctx, http.MethodGet, "/v1/policy/groups", nil, &out)
}

// GetPolicyGroup returns a policy group by name.
func (c *Client) GetPolicyGroup(ctx context.Context, name string) (*PolicyGroup, error) {
	var out PolicyGroup
	return &out, c.do(ctx, http.MethodGet, "/v1/policy/groups/"+url.PathEscape(name), nil, &out)
}

// CreatePolicyGroup creates a policy group.
func (c *Client) CreatePolicyGroup(ctx context.Context, input CreatePolicyGroupInput) (*PolicyGroup, error) {
	var out PolicyGroup
	return &out, c.do(ctx, http.MethodPost, "/v1/policy/groups", input, &out)
}

// UpdatePolicyGroup updates a policy group's description or protected flag.
func (c *Client) UpdatePolicyGroup(ctx context.Context, name string, input UpdatePolicyGroupInput) (*PolicyGroup, error) {
	var out PolicyGroup
	return &out, c.do(ctx, http.MethodPut, "/v1/policy/groups/"+url.PathEscape(name), input, &out)
}

// DeletePolicyGroup deletes a policy group.
func (c *Client) DeletePolicyGroup(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/policy/groups/"+url.PathEscape(name), nil, nil)
}

// AddPolicyGroupMember adds principal to a policy group.
func (c *Client) AddPolicyGroupMember(ctx context.Context, group, principal string) (*PolicyGroup, error) {
	var out PolicyGroup
	body := map[string]string{"principal": principal}
	return &out, c.do(ctx, http.MethodPost, "/v1/policy/groups/"+url.PathEscape(group)+"/members", body, &out)
}

// RemovePolicyGroupMember removes principal from a policy group.
func (c *Client) RemovePolicyGroupMember(ctx context.Context, group, principal string) error {
	return c.do(ctx, http.MethodDelete,
		"/v1/policy/groups/"+url.PathEscape(group)+"/members/"+url.PathEscape(principal), nil, nil)
}

// ListPolicyRules lists policy rules.
func (c *Client) ListPolicyRules(ctx context.Context) ([]PolicyRule, error) {
	var out []PolicyRule
	return out, c.do(ctx, http.MethodGet, "/v1/policy/rules", nil, &out)
}

// GetPolicyRule returns a policy rule by ID.
func (c *Client) GetPolicyRule(ctx context.Context, id string) (*PolicyRule, error) {
	var out PolicyRule
	return &out, c.do(ctx, http.MethodGet, "/v1/policy/rules/"+url.PathEscape(id), nil, &out)
}

// CreatePolicyRule creates a policy rule.
func (c *Client) CreatePolicyRule(ctx context.Context, input PolicyRuleInput) (*PolicyRule, error) {
	var out PolicyRule
	return &out, c.do(ctx, http.MethodPost, "/v1/policy/rules", input, &out)
}

// UpdatePolicyRule replaces a policy rule.
func (c *Client) UpdatePolicyRule(ctx context.Context, id string, input PolicyRuleInput) (*PolicyRule, error) {
	var out PolicyRule
	return &out, c.do(ctx, http.MethodPut, "/v1/policy/rules/"+url.PathEscape(id), input, &out)
}

// DeletePolicyRule deletes a policy rule.
func (c *Client) DeletePolicyRule(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/policy/rules/"+url.PathEscape(id), nil, nil)
}
