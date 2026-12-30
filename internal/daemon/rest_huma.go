// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// mapDomainErr converts a domain error to a Huma error with the appropriate
// HTTP status code. Returns nil if err is nil.
func mapDomainErr(err error) error {
	if err == nil {
		return nil
	}
	// The checks in a guarded write already return the answer.
	if status, ok := errors.AsType[huma.StatusError](err); ok {
		return status
	}
	switch {
	case errors.Is(err, domain.ErrPermissionDenied):
		return huma.NewError(http.StatusForbidden, err.Error())
	case errors.Is(err, domain.ErrNotFound):
		return huma.NewError(http.StatusNotFound, err.Error())
	case errors.Is(err, domain.ErrAlreadyExists), errors.Is(err, domain.ErrRestoreConflict), errors.Is(err, domain.ErrRevisionConflict):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrBuiltinReadOnly), errors.Is(err, domain.ErrMemoryDisabled):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrHandoffProofStale):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrHandoffProofRequired), errors.Is(err, domain.ErrHandoffVersionMismatch):
		return huma.NewError(http.StatusPreconditionFailed, err.Error())
	case errors.Is(err, domain.ErrInvalidAttachment):
		return huma.NewError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, domain.ErrAttachmentTooLarge):
		return huma.NewError(http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, domain.ErrAttachmentLimit):
		return huma.NewError(http.StatusConflict, err.Error())
	case strings.Contains(err.Error(), domain.AgentFencedMessage):
		return huma.NewError(http.StatusConflict, domain.AgentFencedMessage)
	case errors.Is(err, domain.ErrHasDependencies):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrDepthExceeded):
		return huma.NewError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, domain.ErrCredentialNotMounted), errors.Is(err, domain.ErrRuntimeNotSwitchable):
		return huma.NewError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, domain.ErrInvalidRole), errors.Is(err, domain.ErrInvalidProfile), errors.Is(err, domain.ErrInvalidTeam), errors.Is(err, domain.ErrInvalidAgent), errors.Is(err, domain.ErrInvalidToolSet), errors.Is(err, domain.ErrInvalidToolAccount), errors.Is(err, domain.ErrInvalidProject), errors.Is(err, domain.ErrInvalidWakeSpec), errors.Is(err, domain.ErrInvalidDocumentLoad), errors.Is(err, domain.ErrInvalidPurge), errors.Is(err, domain.ErrInvalidMemoryMarks):
		return huma.NewError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, domain.ErrLeadsChanged):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrIneligibleLead):
		return huma.NewError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, domain.ErrAgentRestartFailed):
		return huma.NewError(http.StatusBadGateway, err.Error())
	case errors.Is(err, domain.ErrCycleDetected):
		return huma.NewError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, domain.ErrPoolExhausted):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrReplacementLocked), errors.Is(err, domain.ErrReplacementConflict):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrWorkflowMismatch):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrInvalidSignIn):
		return huma.NewError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, domain.ErrSignInConflict):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrRolloutActive), errors.Is(err, domain.ErrRolloutConflict):
		return huma.NewError(http.StatusConflict, err.Error())
	default:
		return huma.NewError(http.StatusInternalServerError, "internal error")
	}
}

// --- response converters ---

func roleToResponse(r *domain.Role, team *domain.Team) roleResponse {
	locked, why := r.EffectiveLock(team)
	mode := r.LockMode
	if mode == "" {
		mode = domain.RoleLockInherit
	}
	return roleResponse{
		ID: r.ID, Name: r.Name, ParentID: r.ParentID,
		Builtin: r.Builtin, BuiltinVersion: r.BuiltinVersion,
		OwnerTeamID: r.OwnerTeamID, Lock: mode, Locked: locked, LockedReason: why,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func docToResponse(d *domain.Document) documentResponse {
	return documentResponse{
		ID: d.ID, Kind: string(d.Kind), Title: d.Title, Content: d.Content,
		RoleID: d.RoleID, AgentID: d.AgentID, TeamID: d.TeamID, ProjectID: d.ProjectID, AuthorID: d.AuthorID, UpdatedBy: d.UpdatedBy,
		Load: string(documentLoad(d)), GivenBy: d.GivenBy, PromotedFrom: memorySourcesToBody(d.PromotedFrom),
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}

// documentLoad is d's load, always when unset.
func documentLoad(d *domain.Document) domain.DocumentLoad {
	if d.Load == "" {
		return domain.DocumentLoadAlways
	}
	return d.Load
}

func agentToResponse(a *domain.Agent) agentResponse {
	return agentResponse{
		ID: a.ID, Name: a.Name, TeamID: a.TeamID,
		Model: a.Model, Runtime: a.Runtime, LeadID: a.LeadID, NexusVMID: a.NexusVMID, ToolSet: a.ToolSet, Project: a.Project,
		AssignedRole: a.AssignedRole, CurrentProject: a.CurrentProject,
		CurrentWorkflowID: a.CurrentWorkflowID, LeaseExpiresAt: a.LeaseExpiresAt,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
		Switch: switchToResponse(a.Switch), AccessState: accessStateName(a.Access.State),
	}
}

func switchToResponse(sw domain.AgentSwitch) agentSwitchResponse {
	return agentSwitchResponse{
		Enabled: sw.Enabled, Step: string(sw.Step), Now: sw.Now, Error: sw.Error,
		ChangedBy: sw.ChangedBy, ChangedAt: timePtr(sw.ChangedAt),
	}
}

func agentRolesToResponse(roles []domain.AgentRole) []agentRoleResponse {
	out := make([]agentRoleResponse, len(roles))
	for i, r := range roles {
		out[i] = agentRoleResponse{AgentID: r.AgentID, RoleID: r.RoleID, Priority: r.Priority}
	}
	return out
}

func taskToResponse(t *domain.Task) taskResponse {
	return taskResponse{
		ID: t.ID, TeamID: t.TeamID, AgentID: t.AgentID,
		Title: t.Title, Description: t.Description, Status: string(t.Status),
		FlowTaskRef: t.FlowTaskRef,
		CreatedAt:   t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func permToResponse(p domain.AgentPermission) permissionResponse {
	return permissionResponse{
		AgentID: p.AgentID, PermissionID: p.PermissionID, ScopeTeamID: p.ScopeTeamID,
	}
}

func permEntityToResponse(p *domain.Permission) permissionEntityResponse {
	return permissionEntityResponse{ID: p.ID, Name: p.Name}
}

func authorizeDocument(ctx context.Context, store domain.Store, authz *AuthzService, doc *domain.Document, write bool) error {
	switch doc.Kind {
	case domain.DocumentKindOrgMemory:
		if write {
			return authz.AuthorizeOrgMemoryWrite(ctx)
		}
		return authz.AuthorizeOrgMemoryRead(ctx)
	case domain.DocumentKindProjectMemory:
		p, err := store.GetProject(ctx, doc.ProjectID)
		if err != nil {
			return err
		}
		if write {
			return authz.AuthorizeProjectMemoryWrite(ctx, p)
		}
		return authz.AuthorizeProjectMemoryRead(ctx, p)
	}
	if doc.Kind == domain.DocumentKindTeamMemory {
		if write {
			return authz.AuthorizeTeamMemoryWrite(ctx, doc.TeamID)
		}
		return authz.AuthorizeTeamMemoryRead(ctx, doc.TeamID)
	}
	if doc.Kind == domain.DocumentKindRole && write {
		role, err := store.GetRole(ctx, doc.RoleID)
		if err != nil {
			return err
		}
		return authorizeRoleWrite(ctx, store, authz, role)
	}
	if !authz.PolicyActive() {
		return nil
	}
	if doc.Kind == domain.DocumentKindRole {
		return authz.AuthorizeRESTReadRole(ctx)
	}
	agent, err := store.GetAgent(ctx, doc.AgentID)
	if err != nil {
		return err
	}
	capName := "memory:read"
	if write {
		capName = "memory:write"
	}
	return authz.AuthorizeREST(ctx, capName, agent.TeamID)
}

// documentTeam returns the team of a project memory document for audit logs,
// or "" for other documents.
func documentTeam(ctx context.Context, store domain.Store, doc *domain.Document) string {
	if doc.ProjectID == "" {
		return ""
	}
	if p, err := store.GetProject(ctx, doc.ProjectID); err == nil {
		return p.TeamID
	}
	return ""
}

// --- role routes ---

func registerRoleRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-roles",
		Method:      http.MethodGet,
		Path:        "/v1/roles",
		Summary:     "List roles",
		Tags:        []string{"Roles"},
	}, func(ctx context.Context, input *ListRolesInput) (*RoleListOutput, error) {
		if err := authz.AuthorizeRESTReadRole(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		roles, err := store.ListRoles(ctx, input.ParentID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]roleResponse, len(roles))
		teams := map[string]*domain.Team{}
		for i, r := range roles {
			team, seen := teams[r.OwnerTeamID]
			if !seen {
				if team, err = roleOwnerTeam(ctx, store, r); err != nil {
					return nil, mapDomainErr(err)
				}
				teams[r.OwnerTeamID] = team
			}
			resp[i] = roleToResponse(r, team)
		}
		return &RoleListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-role",
		Method:        http.MethodPost,
		Path:          "/v1/roles",
		Summary:       "Create a role",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Roles"},
	}, func(ctx context.Context, input *CreateRoleInput) (*RoleOutput, error) {
		role := &domain.Role{
			ID: NewID("rl"), Name: input.Body.Name, ParentID: input.Body.ParentID,
			OwnerTeamID: input.Body.OwnerTeamID, LockMode: input.Body.Lock,
		}
		if !domain.ValidRoleLockMode(role.LockMode) {
			return nil, mapDomainErr(fmt.Errorf("%w: lock mode %q", domain.ErrInvalidRole, role.LockMode))
		}
		if err := authorizeRoleEntry(ctx, store, authz, role); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.CreateRole(ctx, role); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "role.create", role.OwnerTeamID, "", "role_id", role.ID, "role", role.Name, "lock", role.LockMode)
		return roleOutput(ctx, store, role.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-role",
		Method:      http.MethodGet,
		Path:        "/v1/roles/{id}",
		Summary:     "Get a role",
		Tags:        []string{"Roles"},
	}, func(ctx context.Context, input *IDPathInput) (*RoleOutput, error) {
		if err := authz.AuthorizeRESTReadRole(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		role, err := store.GetRole(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp, err := roleResp(ctx, store, role)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &RoleOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-role",
		Method:      http.MethodPut,
		Path:        "/v1/roles/{id}",
		Summary:     "Update a role",
		Tags:        []string{"Roles"},
	}, func(ctx context.Context, input *UpdateRoleInput) (*RoleOutput, error) {
		role, err := loadRoleForWrite(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeRoleWrite(ctx, store, authz, role); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseBuiltinRole(ctx, store, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		err = authz.delegatedWrite(ctx, checkRoleRename(ctx, input.ID, input.Body.Name), func(w domain.GuardedWriter) error {
			return w.UpdateRole(ctx, input.ID, input.Body.Name, input.Body.ParentID)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return roleOutput(ctx, store, input.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-role",
		Method:        http.MethodDelete,
		Path:          "/v1/roles/{id}",
		Summary:       "Delete a role",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Roles"},
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		role, err := loadRoleForWrite(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeRoleWrite(ctx, store, authz, role); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseBuiltinRole(ctx, store, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		err = authz.delegatedWrite(ctx, checkRoleDelete(ctx, input.ID), func(w domain.GuardedWriter) error {
			return w.DeleteRole(ctx, input.ID, callerActor(ctx))
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		// Also ends the grants of the role to people and teams.
		auditTeam(ctx, "role.delete", role.OwnerTeamID, "", "role_id", role.ID, "role", role.Name)
		return nil, nil
	})
}

// refuseBuiltinRole returns ErrBuiltinReadOnly when roleID is a built-in
// role, and the lookup error when the role does not exist.
func refuseBuiltinRole(ctx context.Context, store domain.Store, roleID string) error {
	r, err := store.GetRole(ctx, roleID)
	if err != nil {
		return err
	}
	if r.Builtin {
		return fmt.Errorf("%w: %q; create a child role to customise it", domain.ErrBuiltinReadOnly, r.Name)
	}
	return nil
}

// refuseBuiltinDocument returns ErrBuiltinReadOnly when doc belongs to a
// built-in role.
func refuseBuiltinDocument(ctx context.Context, store domain.Store, doc *domain.Document) error {
	if doc.Kind != domain.DocumentKindRole || doc.RoleID == "" {
		return nil
	}
	return refuseBuiltinRole(ctx, store, doc.RoleID)
}

// --- document routes ---

// authorizedDocument returns document id if the caller may read or, with
// write, change it.
func authorizedDocument(ctx context.Context, store domain.Store, authz *AuthzService, id string, write bool) (*domain.Document, error) {
	doc, err := findDocument(ctx, store, authz, id, write)
	if err != nil {
		return nil, err
	}
	if err := authorizeDocument(ctx, store, authz, doc, write); err != nil {
		return nil, err
	}
	return doc, nil
}

// findDocument returns document id, not yet authorized. An unknown ID is
// refused or not found, depending on the caller. So is organization memory for
// a caller who may not read it: the answers must not differ.
func findDocument(ctx context.Context, store domain.Store, authz *AuthzService, id string, write bool) (*domain.Document, error) {
	doc, err := store.GetDocument(ctx, id)
	if err == nil && doc.Kind == domain.DocumentKindOrgMemory {
		if err = authz.AuthorizeOrgMemoryRead(ctx); errors.Is(err, domain.ErrPermissionDenied) {
			err = documentNotFound(id)
		}
	}
	if err == nil {
		return doc, nil
	}
	if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
		caps := []string{"role:read", "memory:read"}
		if write {
			caps = []string{"role:write", "memory:write"}
		}
		authErr := authz.AuthorizeRESTAny(ctx, "", caps...)
		if authErr != nil && !errors.Is(authErr, domain.ErrPermissionDenied) {
			log.Warn("document refused: could not read the caller's rights", "error", authErr)
			authErr = fmt.Errorf("%w: the caller's rights can't be read", domain.ErrPermissionDenied)
		}
		if authErr != nil {
			return nil, authErr
		}
	}
	return nil, err
}

// documentNotFound is the store's error for an unknown document.
func documentNotFound(id string) error {
	return fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
}

func registerDocumentRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	authorized := func(ctx context.Context, id string, write bool) (*domain.Document, error) {
		return authorizedDocument(ctx, store, authz, id, write)
	}

	huma.Register(api, huma.Operation{
		OperationID: "list-role-documents",
		Method:      http.MethodGet,
		Path:        "/v1/roles/{id}/documents",
		Summary:     "List documents for a role",
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *RoleDocPathInput) (*DocumentListOutput, error) {
		if err := authz.AuthorizeRESTReadRole(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := store.GetRole(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		docs, err := store.ListRoleDocuments(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]documentResponse, len(docs))
		for i, d := range docs {
			resp[i] = docToResponse(d)
		}
		return &DocumentListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-role-document",
		Method:        http.MethodPost,
		Path:          "/v1/roles/{id}/documents",
		Summary:       "Create a document for a role",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Documents"},
	}, func(ctx context.Context, input *CreateRoleDocumentInput) (*DocumentOutput, error) {
		role, err := loadRoleForWrite(ctx, store, authz, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeRoleWrite(ctx, store, authz, role); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseBuiltinRole(ctx, store, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		doc := &domain.Document{
			ID: NewID("doc"), Kind: domain.DocumentKindRole,
			Title: input.Body.Title, Content: input.Body.Content, RoleID: input.ID,
		}
		if err := store.CreateDocument(ctx, doc, callerActor(ctx)); err != nil {
			return nil, mapDomainErr(err)
		}
		created, err := store.GetDocument(ctx, doc.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &DocumentOutput{Body: docToResponse(created)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-document",
		Method:      http.MethodGet,
		Path:        "/v1/documents/{id}",
		Summary:     "Get a document",
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *IDPathInput) (*DocumentOutput, error) {
		doc, err := authorized(ctx, input.ID, false)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &DocumentOutput{Body: docToResponse(doc)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-memory",
		Method:      http.MethodGet,
		Path:        "/v1/memory/{id}",
		Summary:     "Get an agent, team, project or organization memory document",
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *IDPathInput) (*DocumentOutput, error) {
		doc, err := authorized(ctx, input.ID, false)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if doc.Kind == domain.DocumentKindRole {
			return nil, huma.Error404NotFound("document is not a memory document")
		}
		return &DocumentOutput{Body: docToResponse(doc)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-document",
		Method:      http.MethodPut,
		Path:        "/v1/documents/{id}",
		Summary:     "Update a document",
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *UpdateDocumentInput) (*DocumentOutput, error) {
		doc, err := authorized(ctx, input.ID, true)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseBuiltinDocument(ctx, store, doc); err != nil {
			return nil, mapDomainErr(err)
		}
		if doc.Kind == domain.DocumentKindTeamMemory {
			return updateTeamMemory(ctx, store, doc.TeamID, input.ID, input.Body.Title, input.Body.Content, input.Body.Load)
		}
		if doc.Kind.IsSharedMemory() {
			return updateSharedMemory(ctx, store, doc, documentTeam(ctx, store, doc), input.Body.Title, input.Body.Content, input.Body.Load)
		}
		if l, err := domain.ParseDocumentLoad(input.Body.Load); err != nil {
			return nil, mapDomainErr(err)
		} else if err := domain.ValidateDocumentLoad(doc.Kind, l); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.UpdateDocument(ctx, input.ID, documentUpdate(input.Body.Title, input.Body.Content, input.Body.Load), callerActor(ctx)); err != nil {
			return nil, mapDomainErr(err)
		}
		updated, err := store.GetDocument(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &DocumentOutput{Body: docToResponse(updated)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-document",
		Method:        http.MethodDelete,
		Path:          "/v1/documents/{id}",
		Summary:       "Delete a document",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Documents"},
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		doc, err := authorized(ctx, input.ID, true)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := refuseBuiltinDocument(ctx, store, doc); err != nil {
			return nil, mapDomainErr(err)
		}
		if doc.Kind == domain.DocumentKindTeamMemory {
			return nil, deleteTeamMemory(ctx, store, doc.TeamID, input.ID)
		}
		if doc.Kind.IsSharedMemory() {
			return nil, deleteSharedMemory(ctx, store, doc, documentTeam(ctx, store, doc))
		}
		return nil, mapDomainErr(store.DeleteDocument(ctx, input.ID, callerActor(ctx)))
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-agent-memory",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/memory",
		Summary:     "List memory documents for an agent",
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *AgentMemoryPathInput) (*DocumentListOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "memory:read", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "memory:read", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		docs, err := store.ListAgentMemory(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]documentResponse, len(docs))
		for i, d := range docs {
			resp[i] = docToResponse(d)
		}
		return &DocumentListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-agent-memory",
		Method:        http.MethodPost,
		Path:          "/v1/agents/{id}/memory",
		Summary:       "Create a memory document for an agent",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Documents"},
	}, func(ctx context.Context, input *CreateAgentMemoryInput) (*DocumentOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "memory:write", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "memory:write", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		doc := &domain.Document{
			ID: NewID("doc"), Kind: domain.DocumentKindMemory,
			Title: input.Body.Title, Content: input.Body.Content, AgentID: input.ID,
			Load: domain.DocumentLoad(input.Body.Load),
		}
		if err := store.CreateDocument(ctx, doc, callerActor(ctx)); err != nil {
			return nil, mapDomainErr(err)
		}
		created, err := store.GetDocument(ctx, doc.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &DocumentOutput{Body: docToResponse(created)}, nil
	})
}

// --- agent routes ---

// authorizeNexusVMID checks a change of an agent's VM mapping. The mapping
// decides which VM Hive drains and stops, so it needs org-wide agent:manage.
func authorizeNexusVMID(ctx context.Context, authz *AuthzService, old, id string) error {
	if id == old {
		return nil
	}
	if err := domain.ValidateNexusVMID(id); err != nil {
		return err
	}
	return authz.AuthorizeREST(ctx, "agent:manage", "")
}

// authorizeToolSet checks a change of an agent's tool set. The set decides what
// Hive runs in the agent's VM, so it needs org-wide agent:manage too.
func authorizeToolSet(ctx context.Context, authz *AuthzService, old, name string) error {
	if name == old {
		return nil
	}
	return authz.AuthorizeREST(ctx, "agent:manage", "")
}

// authorizeProject checks a change of an agent's project. The project decides
// whose memory the agent reads and may change, so it needs agent:manage on the
// project's team.
func authorizeProject(ctx context.Context, store domain.Store, authz *AuthzService, old, name string) error {
	if name == old || name == "" {
		return nil
	}
	p, err := store.LookupProjectByName(ctx, name)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
				return authErr
			}
		}
		return err
	}
	return authz.AuthorizeREST(ctx, "agent:manage", p.TeamID)
}

// readableAgents returns the listed agents. With a teamID the caller is
// authorized already; without one it keeps only the agents of teams whose agents
// the caller may read, and refuses a caller who may read those of no team.
func readableAgents(ctx context.Context, store domain.Store, authz *AuthzService, teamID string, agents []*domain.Agent) (*AgentListOutput, error) {
	readable := map[string]bool{}
	canRead := func(id string) bool {
		ok, seen := readable[id]
		if !seen {
			ok = authz.AuthorizeRESTAny(ctx, id, "agent:read", "agent:manage") == nil
			readable[id] = ok
		}
		return ok
	}
	resp := make([]agentResponse, 0, len(agents))
	for _, a := range agents {
		if teamID != "" || canRead(a.TeamID) {
			resp = append(resp, agentToResponse(a))
		}
	}
	if teamID != "" || len(resp) > 0 {
		return &AgentListOutput{Body: resp}, nil
	}
	// authorizeAnyTeam covers a global grant and the caller's own team only; a
	// grant on another team without (matching) agents also allows an empty list.
	if denied := authorizeAnyTeam(ctx, store, authz, "agent:read", "agent:manage"); denied != nil {
		teams, err := store.ListTeams(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !slices.ContainsFunc(teams, func(t *domain.Team) bool { return canRead(t.ID) }) {
			return nil, mapDomainErr(denied)
		}
	}
	return &AgentListOutput{Body: resp}, nil
}

func registerAgentRoutes(api huma.API, store domain.Store, provisioning *ProvisioningService, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-agents",
		Method:      http.MethodGet,
		Path:        "/v1/agents",
		Summary:     "List agents",
		Description: "Without team_id, returns the agents of every team the caller may read (agent:read or agent:manage); agents without a team need the permission across all teams. " +
			"Refused with 403 when the caller may read the agents of no team, or not those of the given team_id.",
		Tags: []string{"Agents"},
	}, func(ctx context.Context, input *ListAgentsInput) (*AgentListOutput, error) {
		if input.TeamID != "" {
			if err := authz.AuthorizeRESTAny(ctx, input.TeamID, "agent:read", "agent:manage"); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		var assigned *bool
		if input.Assigned == "true" {
			t := true
			assigned = &t
		} else if input.Assigned == "false" {
			f := false
			assigned = &f
		}
		if assigned != nil || input.WorkflowID != "" || input.Role != "" || input.Project != "" || input.LeadID != "" {
			filter := domain.AgentAssignmentFilter{
				TeamID: input.TeamID, Assigned: assigned,
				WorkflowID: input.WorkflowID, Role: input.Role, Project: input.Project,
				LeadID: input.LeadID,
			}
			agents, err := store.ListAgentsByAssignment(ctx, filter)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			return readableAgents(ctx, store, authz, input.TeamID, agents)
		}
		agents, err := store.ListAgents(ctx, input.TeamID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return readableAgents(ctx, store, authz, input.TeamID, agents)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-me",
		Method:      http.MethodGet,
		Path:        "/v1/agents/me",
		Summary:     "Get the agent record for the caller",
		Description: "Resolves the caller's authenticated identity (agent certificate name, API key principal, or the preferred_username/sub of an OIDC token with the agent claim; OIDC people get 404) and returns the matching agent record (including Model and Runtime). Used by adjutant runtimes to fetch their own configuration at startup.",
		Tags:        []string{"Agents"},
	}, func(ctx context.Context, _ *struct{}) (*AgentOutput, error) {
		id, ok := hiveauth.IdentityFromContext(ctx)
		if !ok || id.CanonicalName() == "" {
			return nil, huma.Error401Unauthorized("no authenticated identity")
		}
		if id.AgentID() == "" {
			return nil, huma.Error404NotFound("the caller is a person, not an agent")
		}
		agent, err := store.GetAgent(ctx, id.AgentID())
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, "role:read", "agent:read", "agent:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		return &AgentOutput{Body: agentToResponse(agent)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-my-provisioning",
		Method:      http.MethodGet,
		Path:        "/v1/agents/me/provisioning",
		Summary:     "Get composed provisioning for the caller",
		Description: "Resolves the caller's identity and returns composed role hierarchy documents, current pool assignment, personal memory documents and the resolved worker profile. " +
			"When project is set it must be the project of the caller's lead (lead_id == <project>-lead), else 403; work_item is recorded for audit only. " +
			"Each answer has a new handoff_context_ref, a secret: the session keeps the one it booted with and sends it as context_ref when it saves its handoff.",
		Tags: []string{"Agents"},
	}, func(ctx context.Context, input *MyProvisioningInput) (*ProvisioningOutput, error) {
		id, ok := hiveauth.IdentityFromContext(ctx)
		if !ok || id.CanonicalName() == "" {
			return nil, huma.Error401Unauthorized("no authenticated identity")
		}
		if id.AgentID() == "" {
			return nil, huma.Error404NotFound("the caller is a person, not an agent")
		}
		agent, err := store.GetAgent(ctx, id.AgentID())
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "role:read", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "memory:read", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeCallerProject(ctx, store, agent, input.Project); err != nil {
			return nil, mapDomainErr(err)
		}
		if input.Project != "" || input.WorkItem != "" {
			log.Info("provisioning requested", "agent_id", agent.ID, "project", input.Project, "work_item", input.WorkItem)
		}
		opt, err := provisioningOptions(input.Model, input.ContextWindow)
		if err != nil {
			return nil, err
		}
		// The proof comes first: if the agent loses access while the rest is
		// read, the session can't save what it was given.
		var ref string
		if err := authz.authorizedWrite(ctx, agent.ID, func(w domain.GuardedWriter) (err error) {
			ref, err = w.MintHandoffContextRef(ctx, agent.ID)
			return err
		}, "role:read", "memory:read"); err != nil {
			return nil, mapDomainErr(err)
		}
		resp, err := provisioning.Serve(ctx, agent.ID, opt)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp.HandoffContextRef = ref
		return &ProvisioningOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-provisioning",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/provisioning",
		Summary:     "Get composed provisioning for an agent",
		Tags:        []string{"Agents"},
	}, func(ctx context.Context, input *AgentProvisioningInput) (*ProvisioningOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "role:read", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "memory:read", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		// Only what the agent itself fetches counts as loaded, not a look at it
		// by someone else, such as on the agent's page in the web UI.
		provision := provisioning.Serve
		if id, ok := hiveauth.IdentityFromContext(ctx); ok && id.AgentID() != agent.ID {
			if err := authz.AuthorizeREST(ctx, "agent:manage", agent.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
			provision = provisioning.Resolve
		}
		opt, err := provisioningOptions(input.Model, input.ContextWindow)
		if err != nil {
			return nil, err
		}
		resp, err := provision(ctx, agent.ID, opt)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ProvisioningOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-agent",
		Method:        http.MethodPost,
		Path:          "/v1/agents",
		Summary:       "Create an agent",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Agents"},
	}, func(ctx context.Context, input *CreateAgentInput) (*AgentOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", input.Body.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		// The primary team makes the agent a team member, so agent:manage
		// alone must not be enough.
		if err := authz.AuthorizeREST(ctx, "team:manage", input.Body.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := validateNewAgentID(authz, input.Body.ID); err != nil {
			return nil, err
		}
		if err := checkNewAgentIDFormat(input.Body.ID); err != nil {
			return nil, err
		}
		if _, err := store.GetTeam(ctx, input.Body.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		agent := &domain.Agent{
			ID: input.Body.ID, Name: input.Body.Name, TeamID: input.Body.TeamID,
			Model: input.Body.Model, Runtime: input.Body.Runtime,
			LeadID: input.Body.LeadID,
		}
		agent.NexusVMID, agent.ToolSet, agent.Project = input.Body.NexusVMID, input.Body.ToolSet, input.Body.Project
		if err := authorizeNexusVMID(ctx, authz, "", agent.NexusVMID); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeProject(ctx, store, authz, "", agent.Project); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeToolSet(ctx, authz, "", agent.ToolSet); err != nil {
			return nil, mapDomainErr(err)
		}
		delegated := authz.isDelegated(ctx)
		err := authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			if err := checkNewAgent(ctx, tx, guard, delegated, agent, nil); err != nil {
				return err
			}
			if err := authz.checkRestrictedAgentID(ctx, tx, agent.ID, agent.TeamID); err != nil {
				return err
			}
			return tx.CreateAgent(ctx, agent)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "agent.create", agent.TeamID, agent.ID, "agent_id", agent.ID)
		if agent.ToolSet != "" {
			auditTeam(ctx, "agent.tool_set", agent.TeamID, agent.ID, "agent_id", agent.ID, "tool_set", agent.ToolSet, "from_tool_set", "")
		}
		if agent.Project != "" {
			auditTeam(ctx, "agent.project", agent.TeamID, agent.ID, "agent_id", agent.ID, "project", agent.Project, "from_project", "")
		}
		created, err := store.GetAgent(ctx, agent.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &AgentOutput{Body: agentToResponse(created)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}",
		Summary:     "Get an agent with role assignments",
		Tags:        []string{"Agents"},
	}, func(ctx context.Context, input *IDPathInput) (*AgentDetailOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeRESTAny(ctx, "", "agent:read", "agent:manage"); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, "agent:read", "agent:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		roles, err := store.GetAgentRoles(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if roles == nil {
			roles = []domain.AgentRole{}
		}
		return &AgentDetailOutput{Body: agentDetailResponse{
			ID: agent.ID, Name: agent.Name, TeamID: agent.TeamID,
			Model: agent.Model, Runtime: agent.Runtime, LeadID: agent.LeadID, NexusVMID: agent.NexusVMID, ToolSet: agent.ToolSet, Project: agent.Project,
			AssignedRole: agent.AssignedRole, CurrentProject: agent.CurrentProject,
			CurrentWorkflowID: agent.CurrentWorkflowID, LeaseExpiresAt: agent.LeaseExpiresAt,
			CreatedAt: agent.CreatedAt, UpdatedAt: agent.UpdatedAt,
			Roles: agentRolesToResponse(roles), Switch: switchToResponse(agent.Switch),
			AccessState: accessStateName(agent.Access.State),
		}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-agent",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}",
		Summary:     "Update an agent",
		Tags:        []string{"Agents"},
	}, func(ctx context.Context, input *UpdateAgentInput) (*AgentOutput, error) {
		existing, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", input.Body.TeamID); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if authz.PolicyActive() {
			if err := authz.AuthorizeREST(ctx, "agent:manage", existing.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
			if input.Body.TeamID != "" && input.Body.TeamID != existing.TeamID {
				if err := authz.AuthorizeREST(ctx, "agent:manage", input.Body.TeamID); err != nil {
					return nil, mapDomainErr(err)
				}
			}
		}
		// Changing the primary team changes team membership. A rename does not
		// (members are identified by ID), but needs the same permission.
		moved := input.Body.TeamID != existing.TeamID
		renamed := input.Body.Name != existing.Name
		if moved || renamed {
			if err := authz.AuthorizeREST(ctx, "team:manage", existing.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		if moved {
			if err := authz.AuthorizeREST(ctx, "team:manage", input.Body.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		// Start from the stored record so pool-assignment fields and (when
		// lead_id is omitted) the lead survive a metadata update.
		agent := *existing
		agent.Name = input.Body.Name
		agent.TeamID = input.Body.TeamID
		agent.Model = input.Body.Model
		agent.Runtime = input.Body.Runtime
		if input.Body.LeadID != nil {
			agent.LeadID = *input.Body.LeadID
		}
		if input.Body.NexusVMID != nil {
			agent.NexusVMID = *input.Body.NexusVMID
		}
		if input.Body.ToolSet != nil {
			agent.ToolSet = *input.Body.ToolSet
		}
		if input.Body.Project != nil {
			agent.Project = *input.Body.Project
		}
		if agent.NexusVMID != existing.NexusVMID || agent.ToolSet != existing.ToolSet || agent.Runtime != existing.Runtime ||
			agent.Model != existing.Model || agent.TeamID != existing.TeamID || agent.LeadID != existing.LeadID ||
			agent.Project != existing.Project {
			if err := refuseSelf(ctx, store, existing, "change the nexus_vm_id, tool_set, runtime, model, team_id, lead_id or project of"); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		if err := authorizeProject(ctx, store, authz, existing.Project, agent.Project); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeToolSet(ctx, authz, existing.ToolSet, agent.ToolSet); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeNexusVMID(ctx, authz, existing.NexusVMID, agent.NexusVMID); err != nil {
			return nil, mapDomainErr(err)
		}
		// Hive would lose track of the VM it is stopping or starting.
		if agent.NexusVMID != existing.NexusVMID && !existing.Switch.Step.Settled() {
			return nil, huma.Error409Conflict("the agent is being switched on or off; change its nexus_vm_id afterwards")
		}
		// Also when the team seems to stay: the agent may have been moved
		// meanwhile, and then this moves it back.
		delegated := authz.isDelegated(ctx)
		err = authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
			if err := authz.checkAgentMove(ctx, tx, agent.ID, existing.TeamID, agent.TeamID); err != nil {
				return err
			}
			if delegated {
				if err := checkAgentChange(ctx, &agent)(tx, guard); err != nil {
					return err
				}
			}
			return tx.UpdateAgent(ctx, &agent)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if moved {
			auditTeam(ctx, "agent.reassign", agent.TeamID, agent.ID, "agent_id", agent.ID, "from_team_id", existing.TeamID)
		}
		if renamed {
			auditTeam(ctx, "agent.rename", agent.TeamID, agent.ID, "agent_id", agent.ID, "name", agent.Name, "from_name", existing.Name)
		}
		if agent.NexusVMID != existing.NexusVMID {
			auditTeam(ctx, "agent.nexus_vm_id", agent.TeamID, agent.ID, "agent_id", agent.ID, "nexus_vm_id", agent.NexusVMID, "from_nexus_vm_id", existing.NexusVMID)
		}
		if agent.ToolSet != existing.ToolSet {
			auditTeam(ctx, "agent.tool_set", agent.TeamID, agent.ID, "agent_id", agent.ID, "tool_set", agent.ToolSet, "from_tool_set", existing.ToolSet)
		}
		if agent.Project != existing.Project {
			auditTeam(ctx, "agent.project", agent.TeamID, agent.ID, "agent_id", agent.ID, "project", agent.Project, "from_project", existing.Project)
		}
		updated, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &AgentOutput{Body: agentToResponse(updated)}, nil
	})

	registerAgentAccessRoute(api, store, authz)

	huma.Register(api, huma.Operation{
		OperationID:   "delete-agent",
		Method:        http.MethodDelete,
		Path:          "/v1/agents/{id}",
		Summary:       "Delete an agent",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Agents"},
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		existing, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := refuseSelf(ctx, store, existing, "delete"); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "agent:manage", existing.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		err = authz.delegatedWrite(ctx, checkAgentDelete(existing.ID), func(w domain.GuardedWriter) error {
			return w.DeleteAgent(ctx, input.ID, callerActor(ctx))
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "agent.delete", existing.TeamID, existing.ID, "agent_id", existing.ID)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "set-agent-roles",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/roles",
		Summary:     "Set role assignments for an agent",
		Tags:        []string{"Agents"},
	}, func(ctx context.Context, input *SetAgentRolesInput) (*AgentRoleListOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "agent:manage", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		roles := make([]domain.AgentRole, len(input.Body.Roles))
		for i, ar := range input.Body.Roles {
			roles[i] = domain.AgentRole{AgentID: input.ID, RoleID: ar.RoleID, Priority: ar.Priority}
		}
		err = authz.delegatedWrite(ctx, checkAgentRoles(ctx, agent.ID, roles), func(w domain.GuardedWriter) error {
			return w.SetAgentRoles(ctx, input.ID, roles)
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		updated, err := store.GetAgentRoles(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if updated == nil {
			updated = []domain.AgentRole{}
		}
		return &AgentRoleListOutput{Body: agentRolesToResponse(updated)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "claim-agent",
		Method:        http.MethodPost,
		Path:          "/v1/agents/claim",
		Summary:       "Atomically claim a free agent",
		DefaultStatus: http.StatusOK,
		Tags:          []string{"Agents"},
	}, func(ctx context.Context, input *ClaimAgentInput) (*AgentOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		req := input.Body.Message()
		if err := bodyMinimum("lease_ttl_seconds", int64(req.GetLeaseTtlSeconds()), 1); err != nil {
			return nil, err
		}
		expires := time.Now().UTC().Add(time.Duration(req.GetLeaseTtlSeconds()) * time.Second)
		agent, err := store.ClaimAgent(ctx, req.GetRole(), req.GetProject(), req.GetWorkflowId(), expires)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &AgentOutput{Body: agentToResponse(agent)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "release-agent",
		Method:        http.MethodPost,
		Path:          "/v1/agents/{id}/release",
		Summary:       "Release an agent's current assignment",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Agents"},
	}, func(ctx context.Context, input *ReleaseAgentInput) (*struct{}, error) {
		if authz.PolicyActive() {
			existing, err := store.GetAgent(ctx, input.ID)
			if err != nil {
				if errors.Is(err, domain.ErrNotFound) {
					if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
						return nil, mapDomainErr(authErr)
					}
				}
				return nil, mapDomainErr(err)
			}
			if err := authz.AuthorizeREST(ctx, "agent:manage", existing.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		if err := store.ReleaseAgent(ctx, input.ID, input.Body.Message().GetWorkflowId()); err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "renew-agent",
		Method:        http.MethodPost,
		Path:          "/v1/agents/{id}/renew",
		Summary:       "Renew an agent's lease",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Agents"},
	}, func(ctx context.Context, input *RenewAgentInput) (*struct{}, error) {
		req := input.Body.Message()
		if err := bodyMinimum("lease_ttl_seconds", int64(req.GetLeaseTtlSeconds()), 1); err != nil {
			return nil, err
		}
		if authz.PolicyActive() {
			existing, err := store.GetAgent(ctx, input.ID)
			if err != nil {
				if errors.Is(err, domain.ErrNotFound) {
					if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
						return nil, mapDomainErr(authErr)
					}
				}
				return nil, mapDomainErr(err)
			}
			if err := authz.AuthorizeREST(ctx, "agent:manage", existing.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		expires := time.Now().UTC().Add(time.Duration(req.GetLeaseTtlSeconds()) * time.Second)
		if err := store.RenewAgentLease(ctx, input.ID, req.GetWorkflowId(), expires); err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, nil
	})
}

// --- task routes ---

func registerTaskRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-team-tasks",
		Method:      http.MethodGet,
		Path:        "/v1/teams/{id}/tasks",
		Summary:     "List tasks for a team",
		Tags:        []string{"Tasks"},
	}, func(ctx context.Context, input *TeamTasksPathInput) (*TaskListOutput, error) {
		if err := authz.AuthorizeREST(ctx, "task:read", input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := store.GetTeam(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		tasks, err := store.ListTeamTasks(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]taskResponse, len(tasks))
		for i, t := range tasks {
			resp[i] = taskToResponse(t)
		}
		return &TaskListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-task",
		Method:        http.MethodPost,
		Path:          "/v1/tasks",
		Summary:       "Create a task",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Tasks"},
	}, func(ctx context.Context, input *CreateTaskInput) (*TaskOutput, error) {
		if err := authz.AuthorizeREST(ctx, "task:write", input.Body.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := store.GetTeam(ctx, input.Body.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}

		status := domain.TaskStatus(input.Body.Status)
		if status == "" {
			status = domain.TaskStatusPending
		}

		task := &domain.Task{
			ID: NewID("tk"), TeamID: input.Body.TeamID, AgentID: input.Body.AgentID,
			Title: input.Body.Title, Description: input.Body.Description, Status: status,
			FlowTaskRef: input.Body.FlowTaskRef,
		}
		if err := store.CreateTask(ctx, task); err != nil {
			return nil, mapDomainErr(err)
		}
		created, err := store.GetTask(ctx, task.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &TaskOutput{Body: taskToResponse(created)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-task",
		Method:      http.MethodGet,
		Path:        "/v1/tasks/{id}",
		Summary:     "Get a task",
		Tags:        []string{"Tasks"},
	}, func(ctx context.Context, input *IDPathInput) (*TaskOutput, error) {
		task, err := store.GetTask(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "task:read", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "task:read", task.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		return &TaskOutput{Body: taskToResponse(task)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-task",
		Method:      http.MethodPut,
		Path:        "/v1/tasks/{id}",
		Summary:     "Update a task",
		Tags:        []string{"Tasks"},
	}, func(ctx context.Context, input *UpdateTaskInput) (*TaskOutput, error) {
		existing, err := store.GetTask(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "task:write", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "task:write", existing.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if input.Body.Title != "" {
			existing.Title = input.Body.Title
		}
		if input.Body.Description != "" {
			existing.Description = input.Body.Description
		}
		if input.Body.Status != "" {
			existing.Status = domain.TaskStatus(input.Body.Status)
		}
		existing.AgentID = input.Body.AgentID
		existing.FlowTaskRef = input.Body.FlowTaskRef

		if err := store.UpdateTask(ctx, input.ID, existing); err != nil {
			return nil, mapDomainErr(err)
		}
		updated, err := store.GetTask(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &TaskOutput{Body: taskToResponse(updated)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-task",
		Method:        http.MethodDelete,
		Path:          "/v1/tasks/{id}",
		Summary:       "Delete a task",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Tasks"},
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		if authz.PolicyActive() {
			existing, err := store.GetTask(ctx, input.ID)
			if err != nil {
				if errors.Is(err, domain.ErrNotFound) {
					if authErr := authz.AuthorizeREST(ctx, "task:write", ""); authErr != nil {
						return nil, mapDomainErr(authErr)
					}
				}
				return nil, mapDomainErr(err)
			}
			if err := authz.AuthorizeREST(ctx, "task:write", existing.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		if err := store.DeleteTask(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, nil
	})
}

// --- permission entity routes ---

func registerPermissionEntityRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "list-permissions",
		Method:      http.MethodGet,
		Path:        "/v1/permissions",
		Summary:     "List all permissions",
		Tags:        []string{"Permissions"},
	}, func(ctx context.Context, input *struct{}) (*ListPermissionsOutput, error) {
		if err := authz.AuthorizeREST(ctx, "team:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		perms, err := store.ListPermissions(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]permissionEntityResponse, len(perms))
		for i, p := range perms {
			resp[i] = permEntityToResponse(p)
		}
		return &ListPermissionsOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-permission",
		Method:        http.MethodPost,
		Path:          "/v1/permissions",
		Summary:       "Create a permission",
		DefaultStatus: 201,
		Tags:          []string{"Permissions"},
	}, func(ctx context.Context, input *CreatePermissionInput) (*CreatePermissionOutput, error) {
		if err := authz.AuthorizeREST(ctx, "team:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.SeedPermissions(ctx, []string{input.Body.Name}); err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := store.LookupPermissionByName(ctx, input.Body.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &CreatePermissionOutput{Body: permEntityToResponse(p)}, nil
	})
}

// --- permission routes ---

func registerPermissionRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "get-agent-permissions",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/permissions",
		Summary:     "Get permissions for an agent",
		Tags:        []string{"Permissions"},
	}, func(ctx context.Context, input *IDPathInput) (*PermissionsOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "agent:manage", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		perms, err := store.GetAgentPermissions(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]permissionResponse, len(perms))
		for i, p := range perms {
			resp[i] = permToResponse(p)
		}
		return &PermissionsOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "set-agent-permissions",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/permissions",
		Summary:     "Set permissions for an agent",
		Tags:        []string{"Permissions"},
	}, func(ctx context.Context, input *SetAgentPermissionsInput) (*PermissionsOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "agent:manage", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		perms := make([]domain.AgentPermission, len(input.Body.Permissions))
		for i, p := range input.Body.Permissions {
			perms[i] = domain.AgentPermission{AgentID: input.ID, PermissionID: p.Permission, ScopeTeamID: p.ScopeTeamID}
		}
		if err := store.SetAgentPermissions(ctx, input.ID, perms); err != nil {
			return nil, mapDomainErr(err)
		}
		updated, err := store.GetAgentPermissions(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]permissionResponse, len(updated))
		for i, p := range updated {
			resp[i] = permToResponse(p)
		}
		return &PermissionsOutput{Body: resp}, nil
	})
}

func apiKeyToResponse(k *domain.APIKey) apiKeyResponse {
	scopes := k.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return apiKeyResponse{APIKeyFields{
		ID:         k.ID,
		Name:       k.Name,
		Principal:  k.Principal,
		KeyPrefix:  k.KeyPrefix,
		Scopes:     scopes,
		ExpiresAt:  k.ExpiresAt,
		RevokedAt:  k.RevokedAt,
		LastUsedAt: k.LastUsedAt,
		CreatedAt:  k.CreatedAt,
	}}
}

func normalizeAndValidateScopes(raw []string) ([]string, error) {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !policy.IsKnownCapability(s) {
			return nil, huma.Error400BadRequest("unknown scope capability: " + s)
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out, nil
}

func registerAPIKeyRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "create-api-key",
		Method:      http.MethodPost,
		Path:        "/v1/api-keys",
		Summary:     "Create a scoped API key",
		Description: "Needs agent:manage, and policy:admin except for local workers (local mode) and for the first key of an agent without any rights; " +
			"without policy:admin the scopes must be explicit and unprivileged.",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"API Keys"},
	}, func(ctx context.Context, input *CreateAPIKeyInput) (*CreateAPIKeyOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		req := input.Body.Message()
		name := strings.TrimSpace(req.GetName())
		principal := strings.TrimSpace(req.GetPrincipal())
		if name == "" {
			return nil, huma.Error400BadRequest("name must not be empty")
		}
		if principal == "" {
			return nil, huma.Error400BadRequest("principal must not be empty")
		}
		scopes, err := normalizeAndValidateScopes(req.GetScopes())
		if err != nil {
			return nil, err
		}
		isAdmin := authz.HasCapability(ctx, "policy:admin")
		if !isAdmin {
			// Needs nothing from the store; the rest is checked with the write.
			if err := checkKeyScopes(scopes); err != nil {
				return nil, err
			}
		}
		now := time.Now().UTC()
		var expiresAt *time.Time
		if req.GetExpiresAt() != nil {
			exp := req.GetExpiresAt().AsTime().UTC()
			if !exp.After(now) {
				return nil, huma.Error400BadRequest("expires_at must be in the future")
			}
			expiresAt = &exp
		}
		localWorker := authz.isLocalWorker(principal)
		runtime := strings.TrimSpace(req.GetRuntime())
		if runtime != "" && !localWorker {
			return nil, huma.Error400BadRequest("runtime is only accepted in local mode, for a local worker principal")
		}
		plaintext, prefix, hash, err := hiveauth.GenerateAPIKey()
		if err != nil {
			return nil, mapDomainErr(err)
		}
		key := &domain.APIKey{
			ID:        NewID("ak"),
			Name:      name,
			Principal: principal,
			KeyPrefix: prefix,
			KeyHash:   hash,
			Scopes:    scopes,
			ExpiresAt: expiresAt,
			CreatedAt: now,
		}
		write := func(w domain.GuardedWriter) error {
			if localWorker {
				return w.CreateAPIKeyWithAgent(ctx, key, &domain.Agent{
					ID: principal, Name: principal, TeamID: authz.localWorkers.WorkerTeamID, Runtime: runtime,
				})
			}
			return w.CreateAPIKey(ctx, key)
		}
		if isAdmin && !localWorker {
			err = write(store)
		} else {
			err = authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
				if !isAdmin {
					if err := checkAPIKeyIssue(ctx, tx, authz, guard, principal, scopes); err != nil {
						return err
					}
				}
				if localWorker { // may create the agent
					if err := authz.checkRestrictedAgentID(ctx, tx, principal, authz.localWorkers.WorkerTeamID); err != nil {
						return err
					}
				}
				return write(tx)
			})
		}
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &CreateAPIKeyOutput{
			Body: createAPIKeyResponse{
				APIKeyFields: apiKeyToResponse(key).APIKeyFields,
				Key:          plaintext,
			},
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-api-keys",
		Method:      http.MethodGet,
		Path:        "/v1/api-keys",
		Summary:     "List API keys",
		Tags:        []string{"API Keys"},
	}, func(ctx context.Context, input *ListAPIKeysInput) (*APIKeyListOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		principal := strings.TrimSpace(input.Principal)
		isAdmin := authz.HasCapability(ctx, "policy:admin")
		var guard *policy.Guard
		if !isAdmin {
			var err error
			if guard, err = authz.CurrentGuard(ctx); err != nil {
				return nil, mapDomainErr(err)
			}
			if principal != "" {
				if err := authorizeAPIKeyPrincipal(ctx, store, authz, guard, principal, nil); err != nil {
					return nil, err
				}
			}
		}
		keys, err := store.ListAPIKeys(ctx, principal)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]apiKeyResponse, 0, len(keys))
		allowed := map[string]bool{}
		for _, k := range keys {
			if !isAdmin {
				ok, seen := allowed[k.Principal]
				if !seen {
					ok = authorizeAPIKeyPrincipal(ctx, store, authz, guard, k.Principal, nil) == nil
					allowed[k.Principal] = ok
				}
				if !ok || refusePrivilegedScopes(k.Scopes) != nil {
					continue
				}
			}
			resp = append(resp, apiKeyToResponse(k))
		}
		return &APIKeyListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-api-key",
		Method:      http.MethodGet,
		Path:        "/v1/api-keys/{id}",
		Summary:     "Get API key metadata by ID",
		Tags:        []string{"API Keys"},
	}, func(ctx context.Context, input *IDPathInput) (*APIKeyOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		key, err := store.GetAPIKey(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authorizeAPIKeyAccess(ctx, store, authz, key); err != nil {
			return nil, err
		}
		return &APIKeyOutput{Body: apiKeyToResponse(key)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "revoke-api-key",
		Method:        http.MethodDelete,
		Path:          "/v1/api-keys/{id}",
		Summary:       "Revoke an API key",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"API Keys"},
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		var err error
		if authz.HasCapability(ctx, "policy:admin") {
			err = store.RevokeAPIKey(ctx, input.ID, time.Now().UTC())
		} else {
			err = authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
				key, err := tx.GetAPIKey(ctx, input.ID)
				if err != nil {
					return err
				}
				if err := authorizeAPIKeyPrincipal(ctx, tx, authz, guard, key.Principal, key.Scopes); err != nil {
					return err
				}
				return tx.RevokeAPIKey(ctx, input.ID, time.Now().UTC())
			})
		}
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, nil
	})
}
