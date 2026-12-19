// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

type deviceGrantEntry struct {
	Kind      string    `json:"kind" enum:"agent,team" doc:"Grantee kind"`
	ID        string    `json:"id" doc:"Agent ID, or team ID"`
	CreatedBy string    `json:"created_by,omitempty" doc:"Who added the grant"`
	CreatedAt time.Time `json:"created_at" doc:"When the grant was added"`
}

type deviceGrantsResponse struct {
	Owner  string             `json:"owner" doc:"OIDC subject of the device owner (the caller)"`
	Kind   string             `json:"kind" doc:"Device kind"`
	Serial string             `json:"serial" doc:"Device serial"`
	Grants []deviceGrantEntry `json:"grants" doc:"Agents and teams the owner lets use the device (agents first)"`
}

type DevicePathInput struct {
	Kind   string `path:"kind" doc:"Device kind, e.g. android"`
	Serial string `path:"serial" doc:"Device serial (not Nexus's per-connect device ID)"`
}

type deviceGrantInput struct {
	Kind string `json:"kind" enum:"agent,team" doc:"Grantee kind"`
	ID   string `json:"id" minLength:"1" maxLength:"255" doc:"Agent ID, or team ID or name"`
}

type PutDeviceGrantsInput struct {
	DevicePathInput
	Body struct {
		Grants []deviceGrantInput `json:"grants" maxItems:"256" doc:"The complete allow-list; [] removes every grant"`
	}
}

type DeviceGrantsOutput struct {
	Body deviceGrantsResponse
}

type authzCheckResourceBody struct {
	Type   string `json:"type" enum:"device,team" doc:"Resource type"`
	Kind   string `json:"kind,omitempty" doc:"Device kind (device)"`
	Serial string `json:"serial,omitempty" doc:"Device serial (device)"`
	Owner  string `json:"owner,omitempty" doc:"OIDC subject of the device owner (device)"`
	Team   string `json:"team,omitempty" doc:"Team ID or name (team)"`
}

type AuthzCheckInput struct {
	Body struct {
		Capability string                  `json:"capability" minLength:"1" doc:"Capability to check, e.g. device:use"`
		Principal  string                  `json:"principal,omitempty" doc:"Who to check: an agent ID or OIDC subject (optionally prefixed agent: or user:). Omit to check the caller; set it only with authz:check"`
		Resource   *authzCheckResourceBody `json:"resource,omitempty" doc:"What the capability is used on; omit for a global check"`
	}
}

type AuthzCheckOutput struct {
	Body struct {
		Allowed bool   `json:"allowed"`
		Reason  string `json:"reason" enum:"owner,granted_agent,granted_team,not_granted,policy_allows,missing_capability,unknown_principal" doc:"Why"`
	}
}

// deviceOwner returns the device the caller owns: device grants belong to
// human (OIDC) owners and only they manage them.
func deviceOwner(ctx context.Context, in DevicePathInput) (domain.DeviceRef, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || id.AuthMethod != "oidc" || id.Subject == "" {
		return domain.DeviceRef{}, fmt.Errorf("%w: device grants are managed by the device's human owner (OIDC sign-in)", domain.ErrPermissionDenied)
	}
	d := domain.DeviceRef{Owner: id.Subject, Kind: in.Kind, Serial: in.Serial}
	return d, d.Validate()
}

func deviceGrantsOut(d domain.DeviceRef, grants []domain.DeviceGrant) *DeviceGrantsOutput {
	out := &DeviceGrantsOutput{Body: deviceGrantsResponse{Owner: d.Owner, Kind: d.Kind, Serial: d.Serial, Grants: []deviceGrantEntry{}}}
	for _, g := range grants {
		e := deviceGrantEntry{Kind: string(domain.MemberKindAgent), ID: g.AgentID, CreatedBy: g.CreatedBy, CreatedAt: g.CreatedAt}
		if g.TeamID != "" {
			e.Kind, e.ID = "team", g.TeamID
		}
		out.Body.Grants = append(out.Body.Grants, e)
	}
	return out
}

func mapDeviceErr(err error) error {
	if errors.Is(err, domain.ErrInvalidDeviceGrant) || errors.Is(err, ErrInvalidAuthzCheck) {
		return huma.NewError(http.StatusUnprocessableEntity, err.Error())
	}
	return mapDomainErr(err)
}

func registerDeviceRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	const path = "/v1/me/devices/{kind}/{serial}/grants"
	tags := []string{"Devices"}

	huma.Register(api, huma.Operation{
		OperationID: "list-device-grants",
		Method:      http.MethodGet,
		Path:        path,
		Summary:     "List the allow-list of one of your devices",
		Description: "Self only: the device belongs to the calling OIDC user. Devices are keyed on kind and serial, not on Nexus's device ID.",
		Tags:        tags,
	}, func(ctx context.Context, input *DevicePathInput) (*DeviceGrantsOutput, error) {
		d, err := deviceOwner(ctx, *input)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		grants, err := store.ListDeviceGrants(ctx, d)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		return deviceGrantsOut(d, grants), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-device-grants",
		Method:      http.MethodPut,
		Path:        path,
		Summary:     "Replace the allow-list of one of your devices",
		Description: "Self only. Grants let an agent, or every member of a team, use the device; they also need the device:use capability. " +
			"You can always use your own devices.",
		Tags: tags,
	}, func(ctx context.Context, input *PutDeviceGrantsInput) (*DeviceGrantsOutput, error) {
		d, err := deviceOwner(ctx, input.DevicePathInput)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		by := callerName(ctx)
		grants := make([]domain.DeviceGrant, 0, len(input.Body.Grants))
		for _, g := range input.Body.Grants {
			var grant domain.DeviceGrant
			switch g.Kind {
			case "team":
				team, err := lookupTeamRef(ctx, store, g.ID)
				if err != nil {
					return nil, mapDeviceErr(err)
				}
				grant = domain.DeviceGrant{TeamID: team.ID, CreatedBy: by}
			default:
				grant = domain.DeviceGrant{AgentID: g.ID, CreatedBy: by}
			}
			// A team named by both ID and name is one grant.
			if !slices.ContainsFunc(grants, func(o domain.DeviceGrant) bool { return o.AgentID == grant.AgentID && o.TeamID == grant.TeamID }) {
				grants = append(grants, grant)
			}
		}
		if err := store.ReplaceDeviceGrants(ctx, d, grants); err != nil {
			return nil, mapDeviceErr(err)
		}
		stored, err := store.ListDeviceGrants(ctx, d)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		return deviceGrantsOut(d, stored), nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-device-grants",
		Method:        http.MethodDelete,
		Path:          path,
		Summary:       "Remove the allow-list of one of your devices",
		Description:   "Self only. 404 when the device has no grants.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *DevicePathInput) (*struct{}, error) {
		d, err := deviceOwner(ctx, *input)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		if err := store.DeleteDeviceGrants(ctx, d); err != nil {
			return nil, mapDeviceErr(err)
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "check-authz",
		Method:      http.MethodPost,
		Path:        "/v1/authz/check",
		Summary:     "Check whether a principal may use a capability",
		Description: "Without principal, checks the caller; with principal, the caller needs authz:check (403 otherwise). " +
			"Device resources (capability device:use) allow the owner, and principals that hold device:use and are on the owner's " +
			"allow-list by agent ID or team. Other capabilities use the policy, globally or on a team resource. " +
			"A denial is 200 with allowed false.",
		Tags: []string{"Authorization"},
	}, func(ctx context.Context, input *AuthzCheckInput) (*AuthzCheckOutput, error) {
		req := AuthzCheckRequest{Capability: input.Body.Capability, Principal: input.Body.Principal}
		if r := input.Body.Resource; r != nil {
			req.Resource = &AuthzCheckResource{Type: r.Type, Kind: r.Kind, Serial: r.Serial, Owner: r.Owner, Team: r.Team}
		}
		dec, err := authz.CheckAuthz(ctx, req)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		out := &AuthzCheckOutput{}
		out.Body.Allowed, out.Body.Reason = dec.Allowed, dec.Reason
		return out, nil
	})
}
