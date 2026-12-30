// SPDX-License-Identifier: Apache-2.0
package transfer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Work-Fort/Hive/internal/domain"

	"gopkg.in/yaml.v3"
)

// ExportResult holds counts of exported entities.
type ExportResult struct {
	Teams       int
	Projects    int
	Roles       int
	Permissions int
	ToolSets    int
	Agents      int
	Documents   int
	Tasks       int
}

// Export fetches all entities from the DataSource and writes them
// to the target directory in dependency order.
func Export(ctx context.Context, ds DataSource, dir string) (*ExportResult, error) {
	subdirs := []string{"teams", "projects", "roles", "permissions", "tool_sets", "agents", "documents", "tasks"}
	for _, sub := range subdirs {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0755); err != nil {
			return nil, fmt.Errorf("create directory %s: %w", sub, err)
		}
	}

	var result ExportResult

	// Teams
	teams, err := ds.ListTeams(ctx)
	if err != nil {
		return nil, fmt.Errorf("list teams: %w", err)
	}
	for _, t := range teams {
		tf := TeamFile{
			Name: t.Name, Slug: t.Slug, DisplayName: t.DisplayName, SharkfinHandle: t.SharkfinHandle, RolesLocked: &t.RolesLocked,
			OrgMemory: string(t.OrgMemory),
			CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		}
		if err := writeYAML(filepath.Join(dir, "teams", SanitizeName(t.Name)+".yaml"), tf); err != nil {
			return nil, fmt.Errorf("write team %q: %w", t.Name, err)
		}
		result.Teams++
	}

	// Build team ID->name map
	teamNames := make(map[string]string)
	for _, t := range teams {
		teamNames[t.ID] = t.Name
	}

	// Projects
	projects, err := ds.ListProjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	for _, p := range projects {
		pf := ProjectFile{Name: p.Name, Team: teamNames[p.TeamID], CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
		if err := writeYAML(filepath.Join(dir, "projects", SanitizeName(p.Name)+".yaml"), pf); err != nil {
			return nil, fmt.Errorf("write project %q: %w", p.Name, err)
		}
		result.Projects++
	}

	// Roles
	roles, err := ds.ListAllRoles(ctx)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	// Build ID->name map for parent references
	roleNames := make(map[string]string)
	for _, r := range roles {
		roleNames[r.ID] = r.Name
	}
	for _, r := range roles {
		// Built-in roles ship inside Hive and exist on every fort; child
		// roles still name them as parents.
		if r.Builtin {
			continue
		}
		parentName := ""
		if r.ParentID != "" {
			parentName = roleNames[r.ParentID]
		}
		rf := RoleFile{Name: r.Name, Parent: parentName, Owner: teamNames[r.OwnerTeamID], Lock: r.LockMode, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
		if err := writeYAML(filepath.Join(dir, "roles", SanitizeName(r.Name)+".yaml"), rf); err != nil {
			return nil, fmt.Errorf("write role %q: %w", r.Name, err)
		}
		result.Roles++
	}

	// Permissions
	perms, err := ds.ListPermissions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list permissions: %w", err)
	}
	for _, p := range perms {
		pf := PermissionFile{Name: p.Name}
		if err := writeYAML(filepath.Join(dir, "permissions", SanitizeName(p.Name)+".yaml"), pf); err != nil {
			return nil, fmt.Errorf("write permission %q: %w", p.Name, err)
		}
		result.Permissions++
	}

	// Tool sets
	toolSets, err := ds.ListToolSets(ctx)
	if err != nil {
		return nil, fmt.Errorf("list tool sets: %w", err)
	}
	for _, t := range toolSets {
		tf := ToolSetFile{Name: t.Name, Description: t.Description, ToolSetContent: t.ToolSetContent}
		if err := writeYAML(filepath.Join(dir, "tool_sets", t.Name+".yaml"), tf); err != nil {
			return nil, fmt.Errorf("write tool set %q: %w", t.Name, err)
		}
		result.ToolSets++
	}

	// Agents (with roles and permissions)
	agents, err := ds.ListAllAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	// Agent ID->name map so lead_id is exported as the lead's name.
	agentNamesByID := make(map[string]string, len(agents))
	for _, a := range agents {
		agentNamesByID[a.ID] = a.Name
	}
	for _, a := range agents {
		agentRoles, err := ds.GetAgentRoles(ctx, a.ID)
		if err != nil {
			return nil, fmt.Errorf("get roles for agent %q: %w", a.Name, err)
		}
		agentPerms, err := ds.GetAgentPermissions(ctx, a.ID)
		if err != nil {
			return nil, fmt.Errorf("get permissions for agent %q: %w", a.Name, err)
		}

		var roleEntries []AgentRoleEntry
		for _, ar := range agentRoles {
			roleEntries = append(roleEntries, AgentRoleEntry{
				Role:     roleNames[ar.RoleID],
				Priority: ar.Priority,
			})
		}

		var permEntries []AgentPermissionEntry
		for _, ap := range agentPerms {
			entry := AgentPermissionEntry{Permission: ap.PermissionID}
			if ap.ScopeTeamID != "" {
				entry.ScopeTeam = teamNames[ap.ScopeTeamID]
			}
			permEntries = append(permEntries, entry)
		}

		af := AgentFile{
			Name: a.Name, Team: teamNames[a.TeamID],
			Model: a.Model, Runtime: a.Runtime, Lead: agentNamesByID[a.LeadID], ToolSet: a.ToolSet, Project: a.Project,
			CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
			Roles: roleEntries, Permissions: permEntries,
		}
		if a.Access.State == domain.AgentAccessDisabled {
			af.Access = string(a.Access.State)
		}
		if err := writeYAML(filepath.Join(dir, "agents", SanitizeName(a.Name)+".yaml"), af); err != nil {
			return nil, fmt.Errorf("write agent %q: %w", a.Name, err)
		}
		result.Agents++
	}

	// Documents
	for _, r := range roles {
		if r.Builtin {
			continue
		}
		docs, err := ds.ListRoleDocuments(ctx, r.ID)
		if err != nil {
			return nil, fmt.Errorf("list documents for role %q: %w", r.Name, err)
		}
		for _, d := range docs {
			if err := writeDocument(dir, docOwner{kind: "role", name: r.Name}, d); err != nil {
				return nil, fmt.Errorf("write document for role %q: %w", r.Name, err)
			}
			result.Documents++
		}
	}
	for _, a := range agents {
		docs, err := ds.ListAgentMemory(ctx, a.ID)
		if err != nil {
			return nil, fmt.Errorf("list memory for agent %q: %w", a.Name, err)
		}
		for _, d := range docs {
			if err := writeDocument(dir, docOwner{kind: "agent", name: a.Name}, d); err != nil {
				return nil, fmt.Errorf("write document for agent %q: %w", a.Name, err)
			}
			result.Documents++
		}
	}
	// Shared memory: organization, teams, projects
	type sharedOwner struct {
		kind  domain.DocumentKind
		id    string
		owner docOwner
	}
	shared := []sharedOwner{{kind: domain.DocumentKindOrgMemory, owner: docOwner{kind: "org"}}}
	for _, t := range teams {
		shared = append(shared, sharedOwner{domain.DocumentKindTeamMemory, t.ID, docOwner{kind: "team", name: t.Name}})
	}
	for _, p := range projects {
		shared = append(shared, sharedOwner{domain.DocumentKindProjectMemory, p.ID, docOwner{kind: "project", name: p.Name}})
	}
	for _, sh := range shared {
		docs, err := ds.ListSharedMemory(ctx, sh.kind, sh.id)
		if err != nil {
			return nil, fmt.Errorf("list %s %s: %w", sh.kind, sh.owner, err)
		}
		for _, d := range docs {
			if err := writeDocument(dir, sh.owner, d); err != nil {
				return nil, fmt.Errorf("write %s %s: %w", sh.kind, sh.owner, err)
			}
			result.Documents++
		}
	}

	// Tasks
	agentNames := make(map[string]string)
	for _, a := range agents {
		agentNames[a.ID] = a.Name
	}
	for _, t := range teams {
		tasks, err := ds.ListTeamTasks(ctx, t.ID)
		if err != nil {
			return nil, fmt.Errorf("list tasks for team %q: %w", t.Name, err)
		}
		for _, tk := range tasks {
			taskF := TaskFile{
				Title: tk.Title, Team: t.Name,
				Status:    string(tk.Status),
				CreatedAt: tk.CreatedAt, UpdatedAt: tk.UpdatedAt,
				Description: tk.Description,
			}
			if tk.AgentID != "" {
				taskF.Agent = agentNames[tk.AgentID]
			}
			filename := SanitizeName(t.Name) + "--" + SanitizeName(tk.Title) + ".yaml"
			if err := writeYAML(filepath.Join(dir, "tasks", filename), taskF); err != nil {
				return nil, fmt.Errorf("write task %q: %w", tk.Title, err)
			}
			result.Tasks++
		}
	}

	return &result, nil
}

func writeYAML(path string, v any) error {
	data, err := yaml.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal yaml: %w", err)
	}
	return os.WriteFile(path, data, 0644)
}

// docOwner names the owner of an exported document: kind is "role", "agent",
// "team", "project" or "org" (which has no name).
type docOwner struct {
	kind, name string
}

func (o docOwner) String() string {
	if o.name == "" {
		return o.kind
	}
	return fmt.Sprintf("%s %q", o.kind, o.name)
}

func writeDocument(dir string, owner docOwner, d *domain.Document) error {
	fm := &DocumentFrontMatter{
		Title: d.Title, Kind: string(d.Kind),
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if d.Kind.IsSharedMemory() {
		fm.Author, fm.UpdatedBy = d.AuthorID, d.UpdatedBy
	}
	if d.Load == domain.DocumentLoadReference || d.Load == domain.DocumentLoadScaffold {
		fm.Load = string(d.Load)
	}
	prefix := owner.kind + "-" + SanitizeName(owner.name)
	switch owner.kind {
	case "role":
		fm.Role = owner.name
	case "agent":
		fm.Agent = owner.name
	case "team":
		fm.Team = owner.name
	case "project":
		fm.Project = owner.name
	case "org":
		prefix = "org"
	default:
		return fmt.Errorf("unknown document owner kind %q", owner.kind)
	}
	data, err := MarshalFrontMatter(fm, d.Content)
	if err != nil {
		return fmt.Errorf("marshal document %q: %w", d.Title, err)
	}
	filename := prefix + "--" + SanitizeName(d.Title) + ".md"
	return os.WriteFile(filepath.Join(dir, "documents", filename), data, 0644)
}
