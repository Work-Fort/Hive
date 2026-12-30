// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

type CreateTeamInput struct {
	Body struct {
		Name           string  `json:"name" doc:"Team name" minLength:"1"`
		Slug           string  `json:"slug,omitempty" doc:"Cross-service identifier (^[a-z0-9][a-z0-9-]*$); derived from name when omitted. Immutable, and never reusable even after the team is deleted"`
		DisplayName    string  `json:"display_name,omitempty" doc:"Display name; defaults to name"`
		SharkfinHandle string  `json:"sharkfin_handle,omitempty" doc:"Sharkfin mention handle, without the @"`
		OrgMemory      *string `json:"org_memory,omitempty" enum:"full,none" doc:"Whether the team's agents get organization memory: full (default) or none. Read the team back and check that org_memory is exactly none before adding agents that must not get it: an older Hive ignores the field or refuses it"`
	}
}

type UpdateTeamInput struct {
	ID   string `path:"id" doc:"Team ID"`
	Body struct {
		Name           string  `json:"name" doc:"Team name" minLength:"1"`
		DisplayName    *string `json:"display_name,omitempty" doc:"Display name; omit to leave unchanged"`
		SharkfinHandle *string `json:"sharkfin_handle,omitempty" doc:"Sharkfin mention handle; omit to leave unchanged, empty string to clear"`
	}
}

type PatchTeamInput struct {
	ID   string `path:"id" doc:"Team ID"`
	Body struct {
		Name           *string `json:"name,omitempty" doc:"Team name; omit to leave unchanged"`
		DisplayName    *string `json:"display_name,omitempty" doc:"Display name; omit to leave unchanged"`
		SharkfinHandle *string `json:"sharkfin_handle,omitempty" doc:"Sharkfin mention handle; omit to leave unchanged, empty string to clear"`
		RolesLocked    *bool   `json:"roles_locked,omitempty" doc:"Lock the team's roles (those that follow the team); changing it needs role:lock for the team as well; omit to leave unchanged"`
		Memory         *string `json:"memory,omitempty" enum:"enabled,disabled" doc:"The team's memory switch: disabled gives its agents no memory at any level and refuses memory writes from them or into the team's memory; needs team:manage; omit to leave unchanged"`
		OrgMemory      *string `json:"org_memory,omitempty" enum:"full,none" doc:"Whether the team's agents get organization memory: full or none; full needs team:manage for all teams unless the team has it; omit to leave unchanged"`
	}
}

type TeamOutput struct {
	Body teamResponse
}

type TeamListOutput struct {
	Body []teamResponse
}

type teamResponse struct {
	ID             string    `json:"ID" doc:"Team ID"`
	Name           string    `json:"Name" doc:"Team name"`
	Slug           string    `json:"Slug" doc:"Immutable cross-service identifier"`
	DisplayName    string    `json:"DisplayName" doc:"Display name"`
	SharkfinHandle string    `json:"SharkfinHandle" doc:"Sharkfin mention handle (empty if none)"`
	RolesLocked    bool      `json:"roles_locked" doc:"True when the team's roles are locked: writes to them need role:lock as well as role:write"`
	Memory         string    `json:"memory" enum:"enabled,disabled" doc:"The team's memory switch: enabled (default) or disabled"`
	OrgMemory      string    `json:"org_memory" doc:"Whether agents whose primary team it is get organization memory: full (default) or none. Treat any other value as none, but rely only on none"`
	CreatedAt      time.Time `json:"CreatedAt" doc:"Creation timestamp"`
	UpdatedAt      time.Time `json:"UpdatedAt" doc:"Last update timestamp"`
}

type UpsertTeamMemberInput struct {
	ID   string `path:"id" doc:"Team ID"`
	Body struct {
		Kind          string `json:"kind" enum:"agent,user" doc:"Member kind"`
		Principal     string `json:"principal" minLength:"1" doc:"Agent ID (its mTLS certificate name), not its display name, or the user's OIDC sub"`
		Username      string `json:"username,omitempty" doc:"Exact Sharkfin username; for agents it equals principal and may be omitted"`
		CanHoldHandle bool   `json:"can_hold_handle,omitempty" doc:"Whether the member may hold the team's Sharkfin handle"`
	}
}

type RemoveTeamMemberInput struct {
	ID        string `path:"id" doc:"Team ID"`
	Kind      string `path:"kind" enum:"agent,user" doc:"Member kind"`
	Principal string `path:"principal" doc:"Member principal, percent-encoded"`
}

type directoryMember struct {
	Kind          string `json:"kind" enum:"agent,user" doc:"Member kind"`
	Principal     string `json:"principal" doc:"Agent ID or OIDC sub"`
	Username      string `json:"username" doc:"Exact Sharkfin username; the agent ID for agents"`
	CanHoldHandle bool   `json:"can_hold_handle" doc:"Whether the member may hold the team's Sharkfin handle"`
	// RoleIDs is DirectoryTeamMember.role_ids of workfort.hive.v1.
	RoleIDs []string `json:"role_ids,omitempty" doc:"Users only: sorted IDs of the exact roles the person holds, granted directly or to any live team they are in, so the same on every team entry; parent roles are not included. Left out when there are none"`
}

// teamMemberResponse repeats the directoryMember fields because huma drops the
// fields of unexported embedded structs.
type teamMemberResponse struct {
	Kind          string `json:"kind" enum:"agent,user" doc:"Member kind"`
	Principal     string `json:"principal" doc:"Agent ID or OIDC sub"`
	Username      string `json:"username" doc:"Exact Sharkfin username; the agent ID for agents"`
	CanHoldHandle bool   `json:"can_hold_handle" doc:"Whether the member may hold the team's Sharkfin handle"`
	Explicit      bool   `json:"explicit" doc:"False when the member only comes from the agent's primary team"`
}

type TeamMemberOutput struct {
	Body teamMemberResponse
}

type TeamMemberListOutput struct {
	Body []teamMemberResponse
}

type directoryTeam struct {
	ID             string            `json:"id" doc:"Team ID"`
	Slug           string            `json:"slug" doc:"Immutable cross-service identifier"`
	DisplayName    string            `json:"display_name" doc:"Display name"`
	SharkfinHandle *string           `json:"sharkfin_handle" doc:"Sharkfin mention handle (null if none)"`
	Members        []directoryMember `json:"members" doc:"Effective members"`
	// Projects uses the generated Proto type (workfort.hive.v1.DirectoryTeam.projects).
	Projects []*hivev1.DirectoryProject `json:"projects" doc:"Projects the team owns, ordered by name; [] when it owns none"`
	// Strings, as every uint64 in ProtoJSON.
	CreatedSeq            string `json:"created_seq" doc:"Number of this team in the creation history, from 1 to team_creation_watermark; never changes"`
	CreationHistoryDigest string `json:"creation_history_digest" doc:"History digest at created_seq; never changes"`
}

type teamDirectoryResponse struct {
	ETag      string          `json:"etag" doc:"Opaque version; compare for equality only"`
	TeamCount int             `json:"team_count" doc:"Number of entries in teams; always sent, also when 0, so an empty list can be told from a missing one. Not part of the ETag"`
	Teams     []directoryTeam `json:"teams" doc:"Live teams ordered by slug; [] when there are none"`

	DirectoryEpoch        string `json:"directory_epoch" doc:"Opaque ID of the database that the creation history belongs to; compare for equality only"`
	TeamCreationWatermark string `json:"team_creation_watermark" doc:"Number of the last team ever created, deleted ones included; always sent, 0 when there was none"`
	TeamCreationDigest    string `json:"team_creation_digest" doc:"History digest at team_creation_watermark"`
}

// TeamHistoryCheckpointInput takes seq as text, so that Hive answers a bad one
// with 400 (Proto team_directory.proto) and not with huma's 422.
type TeamHistoryCheckpointInput struct {
	Seq string `query:"seq" doc:"Number in the creation history, required: 0 (before the first team) to team_creation_watermark"`
}

type TeamHistoryCheckpointOutput struct {
	Body protoReply[hivev1.TeamCreationCheckpoint, *hivev1.TeamCreationCheckpoint]
}

type TeamDirectoryInput struct {
	IfNoneMatch string `header:"If-None-Match" doc:"ETag of the caller's copy"`
}

type TeamDirectoryOutput struct {
	Status int
	ETag   string `header:"ETag"`
	Body   *teamDirectoryResponse
}

func teamToResponse(t *domain.Team) teamResponse {
	return teamResponse{
		ID: t.ID, Name: t.Name, Slug: t.Slug, DisplayName: t.DisplayName, SharkfinHandle: t.SharkfinHandle, RolesLocked: t.RolesLocked,
		Memory: string(t.Memory.Effective()), OrgMemory: string(t.OrgMemory),
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func toDirectoryMember(m domain.TeamMember) directoryMember {
	return directoryMember{
		Kind: string(m.Kind), Principal: m.Principal, Username: m.Username, CanHoldHandle: m.CanHoldHandle,
	}
}

func toMemberResponse(m domain.TeamMember) teamMemberResponse {
	return teamMemberResponse{
		Kind: string(m.Kind), Principal: m.Principal, Username: m.Username, CanHoldHandle: m.CanHoldHandle,
		Explicit: m.Explicit,
	}
}

// directoryToResponse renders dir. The ETag is "<epoch>-<revision>-<content
// hash>": a database restored from a backup keeps its epoch and can reach an
// already used revision again with other content, which the hash tells apart. The
// creation digest covers deleted teams too.
func directoryToResponse(dir *domain.TeamDirectory) (*teamDirectoryResponse, error) {
	resp := &teamDirectoryResponse{
		TeamCount: len(dir.Teams), Teams: make([]directoryTeam, len(dir.Teams)),
		DirectoryEpoch: dir.Epoch, TeamCreationWatermark: strconv.FormatInt(dir.CreationWatermark, 10), TeamCreationDigest: dir.CreationDigest,
	}
	for i, t := range dir.Teams {
		dt := directoryTeam{
			ID: t.ID, Slug: t.Slug, DisplayName: t.DisplayName, Members: make([]directoryMember, len(t.Members)),
			Projects:   make([]*hivev1.DirectoryProject, len(t.Projects)),
			CreatedSeq: strconv.FormatInt(t.CreatedSeq, 10), CreationHistoryDigest: t.CreationHistoryDigest,
		}
		for j, p := range t.Projects {
			dt.Projects[j] = &hivev1.DirectoryProject{
				Id: p.ID, Name: p.Name, SharkfinHandle: optionalString(p.SharkfinHandle), EligibleHolderAgentIds: p.HandleHolders,
				LeadAgentIds: p.Leads,
			}
		}
		if t.SharkfinHandle != "" {
			handle := t.SharkfinHandle
			dt.SharkfinHandle = &handle
		}
		for j, m := range t.Members {
			dt.Members[j] = toDirectoryMember(m)
			if m.Kind == domain.MemberKindUser {
				dt.Members[j].RoleIDs = dir.UserRoleIDs[m.Principal]
			}
		}
		resp.Teams[i] = dt
	}
	// Only the teams and the creation digest feed the hash, so team_count leaves
	// the ETag unchanged.
	content, err := json.Marshal(resp.Teams)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(append(content, dir.CreationDigest...))
	resp.ETag = fmt.Sprintf("%s-%d-%x", dir.Epoch, dir.Revision, sum[:8])
	return resp, nil
}

// etagMatches reports whether an If-None-Match header lists etag.
func etagMatches(header, etag string) bool {
	for _, v := range strings.Split(header, ",") {
		v = strings.TrimPrefix(strings.TrimSpace(v), "W/")
		if v == "*" || v == `"`+etag+`"` {
			return true
		}
	}
	return false
}

// auditTeam logs a completed team or membership change.
func auditTeam(ctx context.Context, action, teamID, principal string, extra ...any) {
	var actor, subject string
	if id, ok := hiveauth.IdentityFromContext(ctx); ok {
		actor, subject = id.CanonicalName(), id.Subject
	}
	log.Info("audit", append([]any{
		"actor", actor, "actor_sub", subject, "action", action, "team_id", teamID, "principal", principal,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano),
	}, extra...)...)
}

func registerTeamRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Teams"}

	huma.Register(api, huma.Operation{
		OperationID: "get-team-directory",
		Method:      http.MethodGet,
		Path:        "/v1/directory/teams",
		Summary:     "Get the team directory",
		Description: "All live teams with their effective members (explicit members plus agents whose primary team it is) and the projects they own. " +
			"role_ids of a user member are the roles the person holds (see grant-user-role and grant-team-role). " +
			"Send the last ETag in If-None-Match to get 304 when nothing changed.",
		Tags: tags,
	}, func(ctx context.Context, input *TeamDirectoryInput) (*TeamDirectoryOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", "team:read", "team:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		dir, err := store.GetTeamDirectory(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp, err := directoryToResponse(dir)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &TeamDirectoryOutput{Status: http.StatusOK, ETag: `"` + resp.ETag + `"`, Body: resp}
		if etagMatches(input.IfNoneMatch, resp.ETag) {
			out.Status, out.Body = http.StatusNotModified, nil
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-team-history-checkpoint",
		Method:      http.MethodGet,
		Path:        "/v1/directory/teams/history-checkpoint",
		Summary:     "Get the team creation history at one number",
		Description: "The history digest at seq, also when that team was deleted, with the current end of the history from the same database snapshot. " +
			"404 when seq is higher than team_creation_watermark.",
		Tags: tags,
	}, func(ctx context.Context, input *TeamHistoryCheckpointInput) (*TeamHistoryCheckpointOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", "team:read", "team:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		// 63 bits, as the database stores it.
		seq, err := strconv.ParseUint(input.Seq, 10, 63)
		if err != nil {
			return nil, huma.Error400BadRequest("seq must be a whole number, 0 or higher")
		}
		c, err := store.GetTeamCreationCheckpoint(ctx, int64(seq))
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &TeamHistoryCheckpointOutput{}
		out.Body.Msg = &hivev1.TeamCreationCheckpoint{
			DirectoryEpoch: c.Epoch, TeamCreationWatermark: uint64(c.Watermark), TeamCreationDigest: c.WatermarkDigest,
			Seq: uint64(c.Seq), HistoryDigest: c.Digest,
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-teams",
		Method:      http.MethodGet,
		Path:        "/v1/teams",
		Summary:     "List teams",
		Tags:        tags,
	}, func(ctx context.Context, input *struct{}) (*TeamListOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", "team:read", "team:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		teams, err := store.ListTeams(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]teamResponse, len(teams))
		for i, t := range teams {
			resp[i] = teamToResponse(t)
		}
		return &TeamListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-team",
		Method:        http.MethodPost,
		Path:          "/v1/teams",
		Summary:       "Create a team",
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *CreateTeamInput) (*TeamOutput, error) {
		if err := authz.AuthorizeREST(ctx, "team:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		team := &domain.Team{
			ID: NewID("tm"), Name: input.Body.Name, Slug: input.Body.Slug,
			DisplayName: input.Body.DisplayName, SharkfinHandle: input.Body.SharkfinHandle,
		}
		// A new team has no agents, so any mode is fine. A way to create teams
		// with less than Fort-wide team:manage would have to refuse "full".
		if m := input.Body.OrgMemory; m != nil {
			mode, err := domain.ParseOrgMemoryMode(*m)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			team.OrgMemory = mode
		}
		if err := store.CreateTeam(ctx, team); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "team.create", team.ID, "", "slug", team.Slug, "sharkfin_handle", team.SharkfinHandle, "org_memory", string(team.OrgMemory))
		created, err := store.GetTeam(ctx, team.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &TeamOutput{Body: teamToResponse(created)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-team",
		Method:      http.MethodGet,
		Path:        "/v1/teams/{id}",
		Summary:     "Get a team",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*TeamOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, input.ID, "team:read", "team:manage", "task:read"); err != nil {
			return nil, mapDomainErr(err)
		}
		team, err := store.GetTeam(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &TeamOutput{Body: teamToResponse(team)}, nil
	})

	update := func(ctx context.Context, id string, u domain.TeamUpdate) (*TeamOutput, error) {
		if err := authz.AuthorizeREST(ctx, "team:manage", id); err != nil {
			return nil, mapDomainErr(err)
		}
		if u.RolesLocked != nil {
			if err := authz.AuthorizeREST(ctx, "role:lock", id); err != nil {
				return nil, mapDomainErr(fmt.Errorf("%w: changing whether the roles of a team are locked needs role:lock for that team; ask a holder of role:lock (%v)",
					domain.ErrPermissionDenied, err))
			}
		}
		var oldMemory domain.MemoryMode
		if u.Memory != nil {
			old, err := store.GetTeam(ctx, id)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			oldMemory = old.Memory.Effective()
		}
		var oldOrgMemory domain.OrgMemoryMode
		if u.OrgMemory != nil {
			old, err := authz.updateTeamOrgMemory(ctx, id, u)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			oldOrgMemory = old
		} else if err := store.UpdateTeam(ctx, id, u); err != nil {
			return nil, mapDomainErr(err)
		}
		updated, err := store.GetTeam(ctx, id)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if u.Memory != nil && oldMemory != updated.Memory.Effective() {
			auditTeam(ctx, "team.memory", id, "", "memory", string(updated.Memory.Effective()), "old_memory", string(oldMemory))
		}
		if u.OrgMemory != nil && oldOrgMemory != *u.OrgMemory {
			auditTeam(ctx, "team.org_memory", id, "", "org_memory", string(*u.OrgMemory), "old_org_memory", string(oldOrgMemory))
		}
		auditTeam(ctx, "team.update", id, "", "name", updated.Name, "display_name", updated.DisplayName,
			"sharkfin_handle", updated.SharkfinHandle, "roles_locked", updated.RolesLocked)
		return &TeamOutput{Body: teamToResponse(updated)}, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "update-team",
		Method:      http.MethodPut,
		Path:        "/v1/teams/{id}",
		Summary:     "Update a team",
		Tags:        tags,
	}, func(ctx context.Context, input *UpdateTeamInput) (*TeamOutput, error) {
		return update(ctx, input.ID, domain.TeamUpdate{
			Name: &input.Body.Name, DisplayName: input.Body.DisplayName, SharkfinHandle: input.Body.SharkfinHandle,
		})
	})

	huma.Register(api, huma.Operation{
		OperationID: "patch-team",
		Method:      http.MethodPatch,
		Path:        "/v1/teams/{id}",
		Summary:     "Change individual team fields",
		Description: "The slug is immutable and is rejected here. Changing org_memory to full needs team:manage for all teams, also without a policy, where nobody has it.",
		Tags:        tags,
	}, func(ctx context.Context, input *PatchTeamInput) (*TeamOutput, error) {
		return update(ctx, input.ID, domain.TeamUpdate{Name: input.Body.Name, DisplayName: input.Body.DisplayName, SharkfinHandle: input.Body.SharkfinHandle, RolesLocked: input.Body.RolesLocked, Memory: (*domain.MemoryMode)(input.Body.Memory), OrgMemory: (*domain.OrgMemoryMode)(input.Body.OrgMemory)})
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-team",
		Method:        http.MethodDelete,
		Path:          "/v1/teams/{id}",
		Summary:       "Delete a team",
		Description:   "Fails with 409 while the team has agents or tasks. The name and slug stay reserved forever.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		if err := authz.AuthorizeREST(ctx, "team:manage", input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		err := authz.delegatedWrite(ctx, checkTeamDelete(ctx, input.ID), func(w domain.GuardedWriter) error {
			return w.DeleteTeam(ctx, input.ID, callerActor(ctx))
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "team.delete", input.ID, "")
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-team-members",
		Method:      http.MethodGet,
		Path:        "/v1/teams/{id}/members",
		Summary:     "List the effective members of a team",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*TeamMemberListOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, input.ID, "team:read", "team:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		members, err := store.ListTeamMembers(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]teamMemberResponse, len(members))
		for i, m := range members {
			resp[i] = toMemberResponse(m)
		}
		return &TeamMemberListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "upsert-team-member",
		Method:      http.MethodPut,
		Path:        "/v1/teams/{id}/members",
		Summary:     "Add or replace an explicit team member",
		Tags:        tags,
	}, func(ctx context.Context, input *UpsertTeamMemberInput) (*TeamMemberOutput, error) {
		if err := authz.AuthorizeREST(ctx, "team:manage", input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		m := &domain.TeamMember{
			TeamID: input.ID, Kind: domain.MemberKind(input.Body.Kind), Principal: input.Body.Principal,
			Username: input.Body.Username, CanHoldHandle: input.Body.CanHoldHandle,
		}
		write := func(w domain.GuardedWriter) error { return w.UpsertTeamMember(ctx, m) }
		if err := authz.delegatedWrite(ctx, checkMemberUpsert(ctx, m), write); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "team.member.upsert", m.TeamID, m.Principal, "kind", m.Kind, "username", m.Username,
			"can_hold_handle", m.CanHoldHandle)
		return &TeamMemberOutput{Body: toMemberResponse(*m)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "remove-team-member",
		Method:        http.MethodDelete,
		Path:          "/v1/teams/{id}/members/{kind}/{principal}",
		Summary:       "Remove an explicit team member",
		Description:   "Agents that belong through their primary team stay members; reassign the agent instead.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *RemoveTeamMemberInput) (*struct{}, error) {
		if err := authz.AuthorizeREST(ctx, "team:manage", input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		kind := domain.MemberKind(input.Kind)
		err := authz.delegatedWrite(ctx, checkMemberRemove(ctx, input.ID, kind, input.Principal), func(w domain.GuardedWriter) error {
			return w.RemoveTeamMember(ctx, input.ID, kind, input.Principal)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "team.member.remove", input.ID, input.Principal, "kind", input.Kind)
		return nil, nil
	})
}
