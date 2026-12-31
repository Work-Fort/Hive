// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
)

// Setup grants let a service set up teams that are created from now on. Every
// call needs policy:admin; policy:manage is not enough. The bodies are
// workfort.common.v1 delegation_opt_in.proto in ProtoJSON.

const setupGrantsPath = "/v1/policy/setup-grants/"

// ListSetupGrantRules returns every rule that was ever enabled, the operations
// that can be enabled, and the current revision of the rules.
func (c *Client) ListSetupGrantRules(ctx context.Context) (*commonv1.ListSetupGrantRulesResponse, error) {
	out := &commonv1.ListSetupGrantRulesResponse{}
	return out, c.doProto(ctx, http.MethodGet, setupGrantsPath+"rules", nil, out)
}

// EnableSetupGrants opts in to grants for teams created from now on. It fails
// with ErrConflict when in.BaseRevision, which is required, isn't the current
// revision of the rules.
func (c *Client) EnableSetupGrants(ctx context.Context, in *commonv1.EnableSetupGrantsRequest) (*commonv1.EnableSetupGrantsResponse, error) {
	out := &commonv1.EnableSetupGrantsResponse{}
	return out, c.doProto(ctx, http.MethodPost, setupGrantsPath+"rules/enable", in, out)
}

// DisableSetupGrants stops issuing grants; issued ones keep working.
// in.BaseRevision is optional.
func (c *Client) DisableSetupGrants(ctx context.Context, in *commonv1.DisableSetupGrantsRequest) (*commonv1.DisableSetupGrantsResponse, error) {
	out := &commonv1.DisableSetupGrantsResponse{}
	return out, c.doProto(ctx, http.MethodPost, setupGrantsPath+"rules/disable", in, out)
}

// ListSetupGrants returns one page of the issued grants. Empty filters match
// everything; a zero limit uses the server default.
func (c *Client) ListSetupGrants(ctx context.Context, in *commonv1.ListSetupGrantsRequest) (*commonv1.ListSetupGrantsResponse, error) {
	q := url.Values{}
	for k, v := range map[string]string{
		"service_principal": in.GetServicePrincipal(), "operation": in.GetOperation(),
		"team_id": in.GetTeamId(), "page_token": in.GetPageToken(),
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if in.GetIncludeRevoked() {
		q.Set("include_revoked", "true")
	}
	if in.GetLimit() > 0 {
		q.Set("limit", strconv.FormatUint(uint64(in.GetLimit()), 10))
	}
	path := setupGrantsPath + "grants"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	out := &commonv1.ListSetupGrantsResponse{}
	return out, c.doProto(ctx, http.MethodGet, path, nil, out)
}

// RevokeSetupGrant revokes one grant for good. It fails with ErrNotFound when
// the grant was never issued.
func (c *Client) RevokeSetupGrant(ctx context.Context, in *commonv1.RevokeSetupGrantRequest) (*commonv1.RevokeSetupGrantResponse, error) {
	out := &commonv1.RevokeSetupGrantResponse{}
	return out, c.doProto(ctx, http.MethodPost, setupGrantsPath+"grants/revoke", in, out)
}

// BulkRevokeSetupGrants revokes the grants of in.Operations for good, on
// in.TeamIds or on all teams. Rules stay as they are.
func (c *Client) BulkRevokeSetupGrants(ctx context.Context, in *commonv1.BulkRevokeSetupGrantsRequest) (*commonv1.BulkRevokeSetupGrantsResponse, error) {
	out := &commonv1.BulkRevokeSetupGrantsResponse{}
	return out, c.doProto(ctx, http.MethodPost, setupGrantsPath+"grants/bulk-revoke", in, out)
}
