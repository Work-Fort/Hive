// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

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
		Grants []deviceGrantInput `json:"grants" doc:"The complete allow-list; [] removes every grant"`
	}
}

type DeviceGrantsOutput struct {
	Body deviceGrantsResponse
}

// myDeviceGrantsBody is a workfort.hive.v1 ListDeviceGrantsResponse.
type myDeviceGrantsBody struct {
	protoBody[hivev1.ListDeviceGrantsResponse, *hivev1.ListDeviceGrantsResponse]
}

func (b myDeviceGrantsBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.Message()) }

type MyDeviceGrantsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         myDeviceGrantsBody
}

// AuthzCheckInput reads a workfort.hive.v1 CheckAuthzRequest.
type AuthzCheckInput struct {
	Body authzCheckBody
}

type authzCheckBody struct {
	protoBody[hivev1.CheckAuthzRequest, *hivev1.CheckAuthzRequest]
}

func (authzCheckBody) Schema(huma.Registry) *huma.Schema {
	s := requireProps(protoSchema(&hivev1.CheckAuthzRequest{}), "capability")
	s.Properties["capability"].Description = "Capability to check, e.g. device:use"
	s.Properties["principal"].Description = "Who to check: an agent ID or OIDC subject (optionally prefixed agent: or user:). Omit to check the caller; set it only with authz:check"
	s.Properties["owner_lend"].Description = "Whether the owner may lend the device to principal for one lease, without a standing grant. " +
		"Only for services with a global authz:check. It says nothing about the owner's consent"
	g := s.Properties["session_grants"]
	g.Description = "Who may use a session-only device. When present, also as {}, only this list is checked and never the stored grants: {} denies everyone. " +
		"Only for services with a global authz:check, and not together with owner_lend. Hive does not store it"
	g.Properties["agent_ids"].Description = "Agent IDs"
	g.Properties["team_ids"].Description = "Team IDs, not names. Each allows every member of the team"
	r := s.Properties["resource"]
	r.Description = "What the capability is used on; omit for a global check"
	r.Properties["type"].Enum = []any{"device", "team"}
	for p, d := range map[string]string{
		"type": "Resource type", "kind": "Device kind (device)", "serial": "Device serial (device)",
		"owner": "OIDC subject of the device owner (device)", "team": "Team ID or name (team)",
	} {
		r.Properties[p].Description = d
	}
	return s
}

type AuthzCheckOutput struct {
	Body struct {
		Allowed bool   `json:"allowed"`
		Reason  string `json:"reason" enum:"owner,granted_agent,granted_team,owner_lend,session_agent,session_team,not_granted,policy_allows,missing_capability,unknown_principal" doc:"Why"`
	}
}

// deviceGrantsOwner returns the OIDC subject of the caller: device grants
// belong to human (OIDC) owners and only they manage them.
func deviceGrantsOwner(ctx context.Context) (string, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || id.AuthMethod != "oidc" || id.Subject == "" {
		return "", fmt.Errorf("%w: device grants are managed by the device's human owner (OIDC sign-in)", domain.ErrPermissionDenied)
	}
	return id.Subject, nil
}

// deviceOwner returns the device the caller owns.
func deviceOwner(ctx context.Context, in DevicePathInput) (domain.DeviceRef, error) {
	owner, err := deviceGrantsOwner(ctx)
	if err != nil {
		return domain.DeviceRef{}, err
	}
	d := domain.DeviceRef{Owner: owner, Kind: in.Kind, Serial: in.Serial}
	return d, d.Validate()
}

func ownerDeviceGrantsProto(devices []domain.OwnerDeviceGrants) *hivev1.ListDeviceGrantsResponse {
	out := &hivev1.ListDeviceGrantsResponse{}
	for _, d := range devices {
		p := &hivev1.DeviceGrants{Owner: d.Device.Owner, Kind: d.Device.Kind, Serial: d.Device.Serial}
		for _, g := range d.Grants {
			e := &hivev1.DeviceGrant{Kind: "agent", Id: g.AgentID, CreatedBy: g.CreatedBy, CreatedAt: timestamppb.New(g.CreatedAt)}
			if g.TeamID != "" {
				e.Kind, e.Id = "team", g.TeamID
			}
			p.Grants = append(p.Grants, e)
		}
		out.Devices = append(out.Devices, p)
	}
	return out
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
		OperationID: "list-my-device-grants",
		Method:      http.MethodGet,
		Path:        "/v1/me/devices/grants",
		Summary:     "List the allow-lists of all your devices",
		Description: "Self only: the devices with grants of the calling OIDC user, by kind and then serial. " +
			"This is not a device inventory, which only Nexus has: a device without grants is not listed, and a listed one may be offline or gone.",
		Tags: tags,
	}, func(ctx context.Context, _ *struct{}) (*MyDeviceGrantsOutput, error) {
		owner, err := deviceGrantsOwner(ctx)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		devices, err := store.ListOwnerDeviceGrants(ctx, owner)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		out := &MyDeviceGrantsOutput{CacheControl: "private, no-store"}
		out.Body.Msg = ownerDeviceGrantsProto(devices)
		return out, nil
	})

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
		Description: "Self only. Grants let an agent, or every member of a team, use the device; no device:use policy rule is needed. " +
			"You can always use your own devices.",
		Tags: tags,
	}, func(ctx context.Context, input *PutDeviceGrantsInput) (*DeviceGrantsOutput, error) {
		d, err := deviceOwner(ctx, input.DevicePathInput)
		if err != nil {
			return nil, mapDeviceErr(err)
		}
		by := callerName(ctx)
		grants := make([]domain.DeviceGrant, 0, len(input.Body.Grants))
		seen := make(map[[2]string]struct{}, len(input.Body.Grants))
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
			key := [2]string{grant.AgentID, grant.TeamID}
			if _, dup := seen[key]; !dup {
				seen[key] = struct{}{}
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
			"Device resources (capability device:use) allow the owner, and principals on the owner's allow-list by agent ID or team, " +
			"which is sufficient without a device:use policy rule. Other capabilities use the policy, globally or on a team resource. " +
			"owner_lend asks whether the owner may lend the device to principal for one lease: it goes by the principal's device:use policy instead of the allow-list, and only a service " +
			"with a global authz:check may set it (403 for people and agents). " +
			"session_grants checks a session-only device against the list in the request instead of the stored one, for the same services. A denial is 200 with allowed false.",
		Tags: []string{"Authorization"},
	}, func(ctx context.Context, input *AuthzCheckInput) (*AuthzCheckOutput, error) {
		b := input.Body.Message()
		req := AuthzCheckRequest{Capability: b.GetCapability(), Principal: b.GetPrincipal(), OwnerLend: b.GetOwnerLend()}
		// Present but empty denies everyone; absent is a standing check.
		if g := b.GetSessionGrants(); g != nil {
			req.SessionGrants = &SessionDeviceGrants{AgentIDs: g.GetAgentIds(), TeamIDs: g.GetTeamIds()}
		}
		if r := b.GetResource(); r != nil {
			req.Resource = &AuthzCheckResource{Type: r.GetType(), Kind: r.GetKind(), Serial: r.GetSerial(), Owner: r.GetOwner(), Team: r.GetTeam()}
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
