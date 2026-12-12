// SPDX-License-Identifier: GPL-3.0-or-later
package client

import (
	"context"
	"net/http"
	"net/url"
)

// CreateAPIKey creates a new scoped API key and returns the plaintext token once.
func (c *Client) CreateAPIKey(ctx context.Context, input CreateAPIKeyInput) (*CreateAPIKeyResponse, error) {
	var out CreateAPIKeyResponse
	return &out, c.do(ctx, http.MethodPost, "/v1/api-keys", input, &out)
}

// ListAPIKeys lists API key metadata, optionally filtered by principal.
func (c *Client) ListAPIKeys(ctx context.Context, principal string) ([]APIKey, error) {
	params := url.Values{}
	if principal != "" {
		params.Set("principal", principal)
	}
	var out []APIKey
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/api-keys", params, &out)
}

// GetAPIKey returns API key metadata for the given ID.
func (c *Client) GetAPIKey(ctx context.Context, id string) (*APIKey, error) {
	var out APIKey
	return &out, c.do(ctx, http.MethodGet, "/v1/api-keys/"+url.PathEscape(id), nil, &out)
}

// RevokeAPIKey revokes the API key with the given ID.
func (c *Client) RevokeAPIKey(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/api-keys/"+url.PathEscape(id), nil, nil)
}
