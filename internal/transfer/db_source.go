// SPDX-License-Identifier: Apache-2.0
package transfer

import (
	"context"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// dbDataSource wraps a domain.Store for direct database access.
type dbDataSource struct {
	store domain.Store
}

// NewDBDataSource creates a DataSource backed by a domain.Store.
func NewDBDataSource(store domain.Store) DataSource {
	return &dbDataSource{store: store}
}

func (d *dbDataSource) ListTeams(ctx context.Context) ([]*domain.Team, error) {
	return d.store.ListTeams(ctx)
}

func (d *dbDataSource) CreateTeam(ctx context.Context, t *domain.Team) error {
	return d.store.CreateTeam(ctx, t)
}

func (d *dbDataSource) UpdateTeam(ctx context.Context, id string, u domain.TeamUpdate) error {
	return d.store.UpdateTeam(ctx, id, u)
}

func (d *dbDataSource) LookupTeamByName(ctx context.Context, name string) (*domain.Team, error) {
	return d.store.LookupTeamByName(ctx, name)
}

func (d *dbDataSource) ListAllRoles(ctx context.Context) ([]*domain.Role, error) {
	return d.store.ListRoles(ctx, "")
}

func (d *dbDataSource) CreateRole(ctx context.Context, r *domain.Role) error {
	return d.store.CreateRole(ctx, r)
}

func (d *dbDataSource) UpdateRole(ctx context.Context, id, name, parentID string) error {
	return d.store.UpdateRole(ctx, id, name, parentID)
}

func (d *dbDataSource) SetRoleOwner(ctx context.Context, id, ownerTeamID string) error {
	return d.store.SetRoleOwner(ctx, id, ownerTeamID)
}

func (d *dbDataSource) SetRoleLock(ctx context.Context, id, mode string) error {
	return d.store.SetRoleLock(ctx, id, mode)
}

func (d *dbDataSource) LookupRoleByName(ctx context.Context, name string) (*domain.Role, error) {
	return d.store.LookupRoleByName(ctx, name)
}

func (d *dbDataSource) ListPermissions(ctx context.Context) ([]*domain.Permission, error) {
	return d.store.ListPermissions(ctx)
}

func (d *dbDataSource) EnsurePermission(ctx context.Context, name string) error {
	return d.store.SeedPermissions(ctx, []string{name})
}

func (d *dbDataSource) LookupPermissionByName(ctx context.Context, name string) (*domain.Permission, error) {
	return d.store.LookupPermissionByName(ctx, name)
}

func (d *dbDataSource) ListToolSets(ctx context.Context) ([]*domain.ToolSet, error) {
	return d.store.ListToolSets(ctx)
}

func (d *dbDataSource) PutToolSet(ctx context.Context, t *domain.ToolSet) error {
	return d.store.PutToolSet(ctx, t)
}

func (d *dbDataSource) ListAllAgents(ctx context.Context) ([]*domain.Agent, error) {
	return d.store.ListAgents(ctx, "")
}

func (d *dbDataSource) CreateAgent(ctx context.Context, a *domain.Agent) error {
	return d.store.CreateAgent(ctx, a)
}

func (d *dbDataSource) UpdateAgent(ctx context.Context, a *domain.Agent) error {
	return d.store.UpdateAgent(ctx, a)
}

func (d *dbDataSource) LookupAgentByName(ctx context.Context, name string) (*domain.Agent, error) {
	return d.store.LookupAgentByName(ctx, name)
}

func (d *dbDataSource) GetAgentRoles(ctx context.Context, agentID string) ([]domain.AgentRole, error) {
	return d.store.GetAgentRoles(ctx, agentID)
}

func (d *dbDataSource) DisableAgentAccess(ctx context.Context, agentID, reason string) error {
	return d.store.SetAgentAccess(ctx, agentID, domain.AgentAccess{
		State: domain.AgentAccessDisabled, Reason: reason, ChangedBy: "hive import", ChangedAt: time.Now().UTC(),
	})
}

func (d *dbDataSource) SetAgentRoles(ctx context.Context, agentID string, roles []domain.AgentRole) error {
	return d.store.SetAgentRoles(ctx, agentID, roles)
}

func (d *dbDataSource) GetAgentPermissions(ctx context.Context, agentID string) ([]domain.AgentPermission, error) {
	return d.store.GetAgentPermissions(ctx, agentID)
}

func (d *dbDataSource) SetAgentPermissions(ctx context.Context, agentID string, perms []domain.AgentPermission) error {
	return d.store.SetAgentPermissions(ctx, agentID, perms)
}

func (d *dbDataSource) ListRoleDocuments(ctx context.Context, roleID string) ([]*domain.Document, error) {
	return d.store.ListRoleDocuments(ctx, roleID)
}

func (d *dbDataSource) ListAgentMemory(ctx context.Context, agentID string) ([]*domain.Document, error) {
	return d.store.ListAgentMemory(ctx, agentID)
}

func (d *dbDataSource) CreateDocument(ctx context.Context, doc *domain.Document) error {
	return d.store.CreateDocument(ctx, doc, domain.ImportActor)
}

func (d *dbDataSource) UpdateDocument(ctx context.Context, id string, u domain.DocumentUpdate) error {
	_, err := d.store.UpdateDocument(ctx, id, u, domain.ImportActor)
	return err
}

func (d *dbDataSource) LookupDocumentByOwnerAndTitle(ctx context.Context, ownerID, title string) (*domain.Document, error) {
	return d.store.LookupDocumentByOwnerAndTitle(ctx, ownerID, title)
}

func (d *dbDataSource) ListTeamTasks(ctx context.Context, teamID string) ([]*domain.Task, error) {
	return d.store.ListTeamTasks(ctx, teamID)
}

func (d *dbDataSource) CreateTask(ctx context.Context, t *domain.Task) error {
	return d.store.CreateTask(ctx, t)
}

func (d *dbDataSource) UpdateTask(ctx context.Context, id string, t *domain.Task) error {
	return d.store.UpdateTask(ctx, id, t)
}

func (d *dbDataSource) LookupTaskByTeamAndTitle(ctx context.Context, teamID, title string) (*domain.Task, error) {
	return d.store.LookupTaskByTeamAndTitle(ctx, teamID, title)
}

func (d *dbDataSource) ListProjects(ctx context.Context) ([]*domain.Project, error) {
	return d.store.ListProjects(ctx, "")
}

func (d *dbDataSource) CreateProject(ctx context.Context, p *domain.Project) error {
	return d.store.CreateProject(ctx, p)
}

func (d *dbDataSource) LookupProjectByName(ctx context.Context, name string) (*domain.Project, error) {
	return d.store.LookupProjectByName(ctx, name)
}

func (d *dbDataSource) ListSharedMemory(ctx context.Context, kind domain.DocumentKind, ownerID string) ([]*domain.Document, error) {
	switch kind {
	case domain.DocumentKindOrgMemory:
		return d.store.ListOrgMemory(ctx)
	case domain.DocumentKindTeamMemory:
		return d.store.ListTeamMemory(ctx, ownerID)
	case domain.DocumentKindProjectMemory:
		return d.store.ListProjectMemory(ctx, ownerID)
	}
	return nil, fmt.Errorf("document kind %q is not shared memory", kind)
}

func (d *dbDataSource) UpdateSharedMemory(ctx context.Context, kind domain.DocumentKind, ownerID, id string, u domain.DocumentUpdate) error {
	if kind == domain.DocumentKindTeamMemory {
		_, err := d.store.UpdateTeamMemory(ctx, ownerID, id, u, domain.ImportActor)
		return err
	}
	_, err := d.store.UpdateSharedMemory(ctx, kind, id, u, domain.ImportActor)
	return err
}
