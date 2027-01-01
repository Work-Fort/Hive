// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
)

// DeviceGrant lets an agent, or every member of a team, use a device of its
// owner. No policy rule for device:use is needed.
type DeviceGrant struct {
	Kind      string    `json:"kind"` // "agent" or "team"
	ID        string    `json:"id"`   // agent ID, or team ID (a team name is accepted on input)
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at,omitzero"`
}

// DeviceGrants is the allow-list of one device of the caller.
type DeviceGrants struct {
	Owner  string        `json:"owner"` // OIDC subject of the owner
	Kind   string        `json:"kind"`
	Serial string        `json:"serial"`
	Grants []DeviceGrant `json:"grants"`
}

func deviceGrantsPath(kind, serial string) string {
	return "/v1/me/devices/" + url.PathEscape(kind) + "/" + url.PathEscape(serial) + "/grants"
}

// ListMyDeviceGrants returns the caller's devices that have grants, by kind
// and then serial. It is not a list of the caller's devices, which only Nexus
// has. Only a person signed in with OIDC may call it.
func (c *Client) ListMyDeviceGrants(ctx context.Context) (*hivev1.ListDeviceGrantsResponse, error) {
	out := &hivev1.ListDeviceGrantsResponse{}
	if err := c.doProto(ctx, http.MethodGet, "/v1/me/devices/grants", nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetDeviceGrants returns the allow-list of the caller's device. Devices are
// keyed on kind and serial (not Nexus's per-connect device ID). Only the
// owner, signed in with OIDC, may call it.
func (c *Client) GetDeviceGrants(ctx context.Context, kind, serial string) (*DeviceGrants, error) {
	var out DeviceGrants
	if err := c.do(ctx, http.MethodGet, deviceGrantsPath(kind, serial), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutDeviceGrants replaces the allow-list of the caller's device with grants
// (only Kind and ID are sent) and returns the stored list.
func (c *Client) PutDeviceGrants(ctx context.Context, kind, serial string, grants []DeviceGrant) (*DeviceGrants, error) {
	type entry struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	body := struct {
		Grants []entry `json:"grants"`
	}{Grants: make([]entry, 0, len(grants))}
	for _, g := range grants {
		body.Grants = append(body.Grants, entry{Kind: g.Kind, ID: g.ID})
	}
	var out DeviceGrants
	if err := c.do(ctx, http.MethodPut, deviceGrantsPath(kind, serial), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteDeviceGrants removes the allow-list of the caller's device. It
// returns a 404 error when the device has no grants.
func (c *Client) DeleteDeviceGrants(ctx context.Context, kind, serial string) error {
	return c.do(ctx, http.MethodDelete, deviceGrantsPath(kind, serial), nil, nil)
}

// AuthzResource is what an authz check is about.
type AuthzResource struct {
	Type   string `json:"type"` // "device" or "team"
	Kind   string `json:"kind,omitempty"`
	Serial string `json:"serial,omitempty"`
	Owner  string `json:"owner,omitempty"` // OIDC subject of the device owner
	Team   string `json:"team,omitempty"`  // team ID or name
}

// SessionDeviceGrants is the whole list of who may use a session-only device, as
// the checking service has it. Hive doesn't store it.
type SessionDeviceGrants struct {
	AgentIDs []string `json:"agent_ids,omitempty"`
	TeamIDs  []string `json:"team_ids,omitempty"` // never names
}

// AuthzCheckRequest asks whether a principal may use a capability.
type AuthzCheckRequest struct {
	Capability string `json:"capability"`
	// Principal is empty to check the caller. Checking someone else (an agent
	// ID or OIDC subject, optionally prefixed agent: or user:) needs
	// authz:check.
	Principal string         `json:"principal,omitempty"`
	Resource  *AuthzResource `json:"resource,omitempty"`
	// OwnerLend asks whether the owner of the device may lend it to Principal
	// for one lease, without a standing grant. Only a service with a global
	// authz:check may set it (403 otherwise), with a device resource and a
	// Principal other than itself (422 otherwise). The answer says nothing about
	// the owner's consent. Lend only when Allowed is true and Reason is
	// "owner_lend": an older Hive ignores the field. Never set it to try again
	// after a denial.
	OwnerLend bool `json:"owner_lend,omitempty"`
	// SessionGrants, when not nil, is checked instead of the stored grants. Always
	// set it for a session-only device: an empty one denies everyone, nil asks for
	// the stored grants. It has the same callers and the same needs as OwnerLend,
	// and can't be combined with it (422). Accept the answer only when Allowed is
	// true and Reason is "session_agent" or "session_team": an older Hive ignores
	// the field and answers from the stored grants.
	SessionGrants *SessionDeviceGrants `json:"session_grants,omitempty"`
}

// AuthzDecision is the answer of CheckAuthz. Reason is one of owner,
// granted_agent, granted_team, owner_lend, session_agent, session_team,
// not_granted, policy_allows, missing_capability and unknown_principal.
type AuthzDecision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// CheckAuthz calls POST /v1/authz/check. A denial is not an error.
func (c *Client) CheckAuthz(ctx context.Context, req AuthzCheckRequest) (*AuthzDecision, error) {
	var out AuthzDecision
	if err := c.do(ctx, http.MethodPost, "/v1/authz/check", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
