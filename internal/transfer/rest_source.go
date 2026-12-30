// SPDX-License-Identifier: Apache-2.0
package transfer

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/domain"
)

// restDataSource wraps a client.Client for REST API access.
type restDataSource struct {
	c *client.Client
}

// NewRESTDataSource creates a DataSource backed by the Hive REST API.
func NewRESTDataSource(c *client.Client) DataSource {
	return &restDataSource{c: c}
}

func teamFromClient(t client.Team) *domain.Team {
	return &domain.Team{
		ID: t.ID, Name: t.Name, Slug: t.Slug, DisplayName: t.DisplayName, SharkfinHandle: t.SharkfinHandle, RolesLocked: t.RolesLocked,
		OrgMemory: domain.OrgMemoryMode(t.OrgMemory),
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func (r *restDataSource) ListTeams(ctx context.Context) ([]*domain.Team, error) {
	teams, err := r.c.ListTeams(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Team, len(teams))
	for i, t := range teams {
		out[i] = teamFromClient(t)
	}
	return out, nil
}

func (r *restDataSource) CreateTeam(ctx context.Context, t *domain.Team) error {
	// The server assigns the ID; write it back so the importer maps the
	// team name to the real ID.
	created, err := r.c.CreateTeamWithInput(ctx, client.CreateTeamInput{
		Name: t.Name, Slug: t.Slug, DisplayName: t.DisplayName, SharkfinHandle: t.SharkfinHandle, OrgMemory: string(t.OrgMemory),
	})
	if err != nil {
		return err
	}
	t.ID = created.ID
	if err := r.checkOrgMemory(ctx, t.ID, t.OrgMemory); err != nil {
		return err
	}
	if t.RolesLocked {
		_, err = r.c.UpdateTeamWithInput(ctx, created.ID, client.UpdateTeamInput{RolesLocked: &t.RolesLocked})
		return err
	}
	return nil
}

func (r *restDataSource) UpdateTeam(ctx context.Context, id string, u domain.TeamUpdate) error {
	_, err := r.c.UpdateTeamWithInput(ctx, id, client.UpdateTeamInput{
		Name: u.Name, DisplayName: u.DisplayName, SharkfinHandle: u.SharkfinHandle, RolesLocked: u.RolesLocked,
		Memory: (*string)(u.Memory), OrgMemory: (*string)(u.OrgMemory),
	})
	if err != nil || u.OrgMemory == nil {
		return err
	}
	return r.checkOrgMemory(ctx, id, *u.OrgMemory)
}

// checkOrgMemory stops the import before it adds agents to a team that should
// have no organization memory, unless the server says that it has none: an
// older Hive may ignore the setting.
func (r *restDataSource) checkOrgMemory(ctx context.Context, id string, want domain.OrgMemoryMode) error {
	if want != domain.OrgMemoryNone {
		return nil
	}
	t, err := r.c.GetTeam(ctx, id)
	if err != nil {
		return fmt.Errorf("check org_memory of team %s: %w", id, err)
	}
	if !t.WithoutOrgMemory() {
		return fmt.Errorf("team %s must have org_memory %q, but the server answers %q", id, want, t.OrgMemory)
	}
	return nil
}

func (r *restDataSource) LookupTeamByName(ctx context.Context, name string) (*domain.Team, error) {
	teams, err := r.c.ListTeams(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range teams {
		if t.Name == name {
			return teamFromClient(t), nil
		}
	}
	return nil, fmt.Errorf("%w: team named %q", domain.ErrNotFound, name)
}

func (r *restDataSource) ListAllRoles(ctx context.Context) ([]*domain.Role, error) {
	roles, err := r.c.ListRoles(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Role, len(roles))
	for i, rl := range roles {
		out[i] = &domain.Role{ID: rl.ID, Name: rl.Name, ParentID: rl.ParentID, Builtin: rl.Builtin, BuiltinVersion: rl.BuiltinVersion, OwnerTeamID: rl.OwnerTeamID, LockMode: rl.Lock, CreatedAt: rl.CreatedAt, UpdatedAt: rl.UpdatedAt}
	}
	return out, nil
}

func (r *restDataSource) CreateRole(ctx context.Context, rl *domain.Role) error {
	created, err := r.c.CreateRoleOwned(ctx, rl.Name, rl.ParentID, rl.OwnerTeamID, rl.LockMode)
	if err != nil {
		return err
	}
	rl.ID = created.ID // server-assigned; see CreateTeam
	return nil
}

func (r *restDataSource) UpdateRole(ctx context.Context, id, name, parentID string) error {
	_, err := r.c.UpdateRole(ctx, id, name, parentID)
	return err
}

func (r *restDataSource) SetRoleOwner(ctx context.Context, id, ownerTeamID string) error {
	_, err := r.c.SetRoleOwner(ctx, id, ownerTeamID)
	return err
}

func (r *restDataSource) SetRoleLock(ctx context.Context, id, mode string) error {
	_, err := r.c.SetRoleLock(ctx, id, mode)
	return err
}

func (r *restDataSource) LookupRoleByName(ctx context.Context, name string) (*domain.Role, error) {
	roles, err := r.c.ListRoles(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, rl := range roles {
		if rl.Name == name {
			return &domain.Role{ID: rl.ID, Name: rl.Name, ParentID: rl.ParentID, Builtin: rl.Builtin, BuiltinVersion: rl.BuiltinVersion, OwnerTeamID: rl.OwnerTeamID, LockMode: rl.Lock, CreatedAt: rl.CreatedAt, UpdatedAt: rl.UpdatedAt}, nil
		}
	}
	return nil, fmt.Errorf("%w: role named %q", domain.ErrNotFound, name)
}

func (r *restDataSource) ListPermissions(ctx context.Context) ([]*domain.Permission, error) {
	perms, err := r.c.ListPermissions(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Permission, len(perms))
	for i, p := range perms {
		out[i] = &domain.Permission{ID: p.ID, Name: p.Name}
	}
	return out, nil
}

func (r *restDataSource) EnsurePermission(ctx context.Context, name string) error {
	_, err := r.c.CreatePermission(ctx, name)
	return err
}

func (r *restDataSource) LookupPermissionByName(ctx context.Context, name string) (*domain.Permission, error) {
	perms, err := r.c.ListPermissions(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range perms {
		if p.Name == name {
			return &domain.Permission{ID: p.ID, Name: p.Name}, nil
		}
	}
	return nil, fmt.Errorf("%w: permission named %q", domain.ErrNotFound, name)
}

func (r *restDataSource) ListToolSets(ctx context.Context) ([]*domain.ToolSet, error) {
	sets, err := r.c.ListToolSets(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.ToolSet, len(sets))
	for i, t := range sets {
		out[i] = &domain.ToolSet{Name: t.Name, Description: t.Description, Revision: t.Revision, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
		if err := convertJSON(t.ToolSetInput, &out[i].ToolSetContent); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *restDataSource) PutToolSet(ctx context.Context, t *domain.ToolSet) error {
	in := client.ToolSetInput{}
	if err := convertJSON(t.ToolSetContent, &in); err != nil {
		return err
	}
	in.Description = t.Description
	_, err := r.c.PutToolSet(ctx, t.Name, in)
	return err
}

// convertJSON copies from into to, whose types have the same JSON form.
func convertJSON(from, to any) error {
	b, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}

// agentFromClient maps a REST agent record onto the domain type.
func agentFromClient(a client.Agent) *domain.Agent {
	return &domain.Agent{
		ID: a.ID, Name: a.Name, TeamID: a.TeamID,
		Model: a.Model, Runtime: a.Runtime, LeadID: a.LeadID, NexusVMID: a.NexusVMID, ToolSet: a.ToolSet,
		Project:      a.Project,
		AssignedRole: a.AssignedRole, CurrentProject: a.CurrentProject,
		CurrentWorkflowID: a.CurrentWorkflowID, LeaseExpiresAt: a.LeaseExpiresAt,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
		Access: accessFromClient(a.AccessState),
	}
}

func accessFromClient(state string) domain.AgentAccess {
	switch state {
	case client.AgentAccessActive:
		return domain.AgentAccess{State: domain.AgentAccessActive}
	case client.AgentAccessDisabled:
		return domain.AgentAccess{State: domain.AgentAccessDisabled}
	}
	return domain.AgentAccess{}
}

func (r *restDataSource) ListAllAgents(ctx context.Context) ([]*domain.Agent, error) {
	agents, err := r.c.ListAgents(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Agent, len(agents))
	for i, a := range agents {
		out[i] = agentFromClient(a)
	}
	return out, nil
}

func (r *restDataSource) CreateAgent(ctx context.Context, a *domain.Agent) error {
	_, err := r.c.CreateAgentWithInput(ctx, client.CreateAgentInput{
		ID: a.ID, Name: a.Name, TeamID: a.TeamID,
		Model: a.Model, Runtime: a.Runtime, LeadID: a.LeadID, ToolSet: a.ToolSet, Project: a.Project,
	})
	return err
}

func (r *restDataSource) UpdateAgent(ctx context.Context, a *domain.Agent) error {
	// a.LeadID and a.Project are authoritative (callers start from the stored
	// record), so always send them: "" clears them.
	lead, project := a.LeadID, a.Project
	in := client.UpdateAgentInput{Name: a.Name, TeamID: a.TeamID, Model: a.Model, Runtime: a.Runtime, LeadID: &lead, Project: &project}
	if a.ToolSet != "" { // an import never clears it
		in.ToolSet = &a.ToolSet
	}
	_, err := r.c.UpdateAgentWithInput(ctx, a.ID, in)
	return err
}

func (r *restDataSource) DisableAgentAccess(ctx context.Context, agentID, reason string) error {
	_, err := r.c.SetAgentAccess(ctx, agentID, client.AgentAccessDisabled, reason)
	return err
}

func (r *restDataSource) LookupAgentByName(ctx context.Context, name string) (*domain.Agent, error) {
	agents, err := r.c.ListAgents(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		if a.Name == name {
			return agentFromClient(a), nil
		}
	}
	return nil, fmt.Errorf("%w: agent named %q", domain.ErrNotFound, name)
}

func (r *restDataSource) GetAgentRoles(ctx context.Context, agentID string) ([]domain.AgentRole, error) {
	// GetAgent returns roles inline
	a, err := r.c.GetAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	var roles []domain.AgentRole
	for _, ar := range a.Roles {
		roles = append(roles, domain.AgentRole{AgentID: agentID, RoleID: ar.RoleID, Priority: ar.Priority})
	}
	return roles, nil
}

func (r *restDataSource) SetAgentRoles(ctx context.Context, agentID string, roles []domain.AgentRole) error {
	assignments := make([]client.RoleAssignment, len(roles))
	for i, ar := range roles {
		assignments[i] = client.RoleAssignment{RoleID: ar.RoleID, Priority: ar.Priority}
	}
	_, err := r.c.SetAgentRoles(ctx, agentID, assignments)
	return err
}

func (r *restDataSource) GetAgentPermissions(ctx context.Context, agentID string) ([]domain.AgentPermission, error) {
	perms, err := r.c.GetAgentPermissions(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]domain.AgentPermission, len(perms))
	for i, p := range perms {
		out[i] = domain.AgentPermission{AgentID: agentID, PermissionID: p.PermissionID, ScopeTeamID: p.ScopeTeamID}
	}
	return out, nil
}

func (r *restDataSource) SetAgentPermissions(ctx context.Context, agentID string, perms []domain.AgentPermission) error {
	grants := make([]client.PermissionGrant, len(perms))
	for i, p := range perms {
		grants[i] = client.PermissionGrant{Permission: p.PermissionID, ScopeTeamID: p.ScopeTeamID}
	}
	_, err := r.c.SetAgentPermissions(ctx, agentID, grants)
	return err
}

func (r *restDataSource) ListRoleDocuments(ctx context.Context, roleID string) ([]*domain.Document, error) {
	docs, err := r.c.ListRoleDocuments(ctx, roleID)
	if err != nil {
		return nil, err
	}
	return clientDocsToDomain(docs), nil
}

func (r *restDataSource) ListAgentMemory(ctx context.Context, agentID string) ([]*domain.Document, error) {
	docs, err := r.c.ListAgentMemory(ctx, agentID)
	if err != nil {
		return nil, err
	}
	return clientDocsToDomain(docs), nil
}

func (r *restDataSource) CreateDocument(ctx context.Context, d *domain.Document) error {
	var err error
	load := client.WithLoad(string(d.Load))
	switch {
	case d.Kind == domain.DocumentKindOrgMemory:
		_, err = r.c.CreateOrgMemory(ctx, d.Title, d.Content, load)
	case d.Kind == domain.DocumentKindTeamMemory:
		_, err = r.c.CreateTeamMemory(ctx, d.TeamID, d.Title, d.Content, load)
	case d.Kind == domain.DocumentKindProjectMemory:
		_, err = r.c.CreateProjectMemory(ctx, d.ProjectID, d.Title, d.Content, load)
	case d.RoleID != "":
		_, err = r.c.CreateRoleDocument(ctx, d.RoleID, d.Title, d.Content)
	default:
		_, err = r.c.CreateAgentMemory(ctx, d.AgentID, d.Title, d.Content, load)
	}
	return err
}

func (r *restDataSource) ListSharedMemory(ctx context.Context, kind domain.DocumentKind, ownerID string) ([]*domain.Document, error) {
	var docs []client.Document
	var err error
	switch kind {
	case domain.DocumentKindOrgMemory:
		docs, err = r.c.ListOrgMemory(ctx)
	case domain.DocumentKindTeamMemory:
		docs, err = r.c.ListTeamMemory(ctx, ownerID)
	case domain.DocumentKindProjectMemory:
		docs, err = r.c.ListProjectMemory(ctx, ownerID)
	default:
		return nil, fmt.Errorf("document kind %q is not shared memory", kind)
	}
	if err != nil {
		return nil, err
	}
	return clientDocsToDomain(docs), nil
}

// UpdateSharedMemory ignores u.UpdatedBy: the server records the caller.
func (r *restDataSource) UpdateSharedMemory(ctx context.Context, kind domain.DocumentKind, ownerID, id string, u domain.DocumentUpdate) error {
	var err error
	load := client.WithLoad(string(u.Load))
	switch kind {
	case domain.DocumentKindOrgMemory:
		_, err = r.c.UpdateOrgMemory(ctx, id, u.Title, u.Content, load)
	case domain.DocumentKindTeamMemory:
		_, err = r.c.UpdateTeamMemory(ctx, ownerID, id, u.Title, u.Content, load)
	case domain.DocumentKindProjectMemory:
		_, err = r.c.UpdateProjectMemory(ctx, ownerID, id, u.Title, u.Content, load)
	default:
		err = fmt.Errorf("document kind %q is not shared memory", kind)
	}
	return err
}

func projectFromClient(p client.Project) *domain.Project {
	return &domain.Project{ID: p.ID, Name: p.Name, TeamID: p.TeamID, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

func (r *restDataSource) ListProjects(ctx context.Context) ([]*domain.Project, error) {
	projects, err := r.c.ListProjects(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Project, len(projects))
	for i, p := range projects {
		out[i] = projectFromClient(p)
	}
	return out, nil
}

func (r *restDataSource) CreateProject(ctx context.Context, p *domain.Project) error {
	created, err := r.c.CreateProject(ctx, p.Name, p.TeamID)
	if err != nil {
		return err
	}
	p.ID = created.ID // server-assigned; see CreateTeam
	return nil
}

func (r *restDataSource) LookupProjectByName(ctx context.Context, name string) (*domain.Project, error) {
	projects, err := r.c.ListProjects(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		if p.Name == name {
			return projectFromClient(p), nil
		}
	}
	return nil, fmt.Errorf("%w: project named %q", domain.ErrNotFound, name)
}

func (r *restDataSource) UpdateDocument(ctx context.Context, id string, u domain.DocumentUpdate) error {
	_, err := r.c.UpdateDocument(ctx, id, u.Title, u.Content, client.WithLoad(string(u.Load)))
	return err
}

func (r *restDataSource) LookupDocumentByOwnerAndTitle(ctx context.Context, ownerID, title string) (*domain.Document, error) {
	// Try role documents first, then agent memory
	roleDocs, err := r.c.ListRoleDocuments(ctx, ownerID)
	if err == nil {
		for _, d := range roleDocs {
			if d.Title == title {
				return clientDocToDomain(d), nil
			}
		}
	}
	agentDocs, err2 := r.c.ListAgentMemory(ctx, ownerID)
	if err2 == nil {
		for _, d := range agentDocs {
			if d.Title == title {
				return clientDocToDomain(d), nil
			}
		}
	}
	if err != nil && err2 != nil {
		return nil, fmt.Errorf("lookup document: role err: %w, agent err: %v", err, err2)
	}
	return nil, fmt.Errorf("%w: document %q for owner %q", domain.ErrNotFound, title, ownerID)
}

func (r *restDataSource) ListTeamTasks(ctx context.Context, teamID string) ([]*domain.Task, error) {
	tasks, err := r.c.ListTeamTasks(ctx, teamID)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Task, len(tasks))
	for i, tk := range tasks {
		out[i] = &domain.Task{
			ID: tk.ID, TeamID: tk.TeamID, AgentID: tk.AgentID,
			Title: tk.Title, Description: tk.Description,
			Status:    domain.TaskStatus(tk.Status),
			CreatedAt: tk.CreatedAt, UpdatedAt: tk.UpdatedAt,
		}
	}
	return out, nil
}

func (r *restDataSource) CreateTask(ctx context.Context, t *domain.Task) error {
	_, err := r.c.CreateTask(ctx, client.CreateTaskInput{
		TeamID:      t.TeamID,
		Title:       t.Title,
		Description: t.Description,
	})
	return err
}

func (r *restDataSource) UpdateTask(ctx context.Context, id string, t *domain.Task) error {
	_, err := r.c.UpdateTask(ctx, id, client.UpdateTaskInput{
		Title:       t.Title,
		Description: t.Description,
		Status:      string(t.Status),
		AgentID:     t.AgentID,
	})
	return err
}

func (r *restDataSource) LookupTaskByTeamAndTitle(ctx context.Context, teamID, title string) (*domain.Task, error) {
	tasks, err := r.c.ListTeamTasks(ctx, teamID)
	if err != nil {
		return nil, err
	}
	for _, tk := range tasks {
		if tk.Title == title {
			return &domain.Task{
				ID: tk.ID, TeamID: tk.TeamID, AgentID: tk.AgentID,
				Title: tk.Title, Description: tk.Description,
				Status:    domain.TaskStatus(tk.Status),
				CreatedAt: tk.CreatedAt, UpdatedAt: tk.UpdatedAt,
			}, nil
		}
	}
	return nil, fmt.Errorf("%w: task %q in team %q", domain.ErrNotFound, title, teamID)
}

// helpers

func clientDocsToDomain(docs []client.Document) []*domain.Document {
	out := make([]*domain.Document, len(docs))
	for i, d := range docs {
		out[i] = clientDocToDomain(d)
	}
	return out
}

func clientDocToDomain(d client.Document) *domain.Document {
	return &domain.Document{
		ID: d.ID, Kind: domain.DocumentKind(d.Kind), Title: d.Title,
		Content: d.Content, RoleID: d.RoleID, AgentID: d.AgentID, TeamID: d.TeamID, ProjectID: d.ProjectID,
		AuthorID: d.AuthorID, UpdatedBy: d.UpdatedBy, Load: domain.DocumentLoad(d.Load),
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}
