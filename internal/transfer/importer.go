// SPDX-License-Identifier: Apache-2.0
package transfer

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/validate"
	"gopkg.in/yaml.v3"
)

// ImportOptions configures import behavior.
type ImportOptions struct {
	Upsert bool // Update existing entities instead of failing
	DryRun bool // Validate only, don't create
}

// ImportResult holds counts of import actions.
type ImportResult struct {
	Teams       int
	Projects    int
	Roles       int
	Permissions int
	ToolSets    int
	Agents      int
	Documents   int
	Tasks       int
	Updated     int
}

// Import reads entity files from the directory and creates them in the
// DataSource in dependency order.
func Import(ctx context.Context, ds DataSource, dir string, opts ImportOptions) (*ImportResult, error) {
	// Phase 1: Parse all files
	teams, err := parseDir[TeamFile](filepath.Join(dir, "teams"), ".yaml")
	if err != nil {
		return nil, fmt.Errorf("parse teams: %w", err)
	}
	// Older exports have no projects directory.
	projects, err := parseDir[ProjectFile](filepath.Join(dir, "projects"), ".yaml")
	if err != nil {
		return nil, fmt.Errorf("parse projects: %w", err)
	}
	roles, err := parseDir[RoleFile](filepath.Join(dir, "roles"), ".yaml")
	if err != nil {
		return nil, fmt.Errorf("parse roles: %w", err)
	}
	permissions, err := parseDir[PermissionFile](filepath.Join(dir, "permissions"), ".yaml")
	if err != nil {
		return nil, fmt.Errorf("parse permissions: %w", err)
	}
	toolSets, err := parseToolSets(filepath.Join(dir, "tool_sets"))
	if err != nil {
		return nil, fmt.Errorf("parse tool sets: %w", err)
	}
	agents, err := parseDir[AgentFile](filepath.Join(dir, "agents"), ".yaml")
	if err != nil {
		return nil, fmt.Errorf("parse agents: %w", err)
	}
	documents, err := parseDocuments(filepath.Join(dir, "documents"))
	if err != nil {
		return nil, fmt.Errorf("parse documents: %w", err)
	}
	tasks, err := parseDir[TaskFile](filepath.Join(dir, "tasks"), ".yaml")
	if err != nil {
		return nil, fmt.Errorf("parse tasks: %w", err)
	}

	// Validate all parsed entities
	for _, tf := range teams {
		if err := validate.ValidateTeam(map[string]any{"name": tf.Name}); err != nil {
			return nil, fmt.Errorf("validate team %q: %w", tf.Name, err)
		}
	}
	for _, pf := range projects {
		if err := domain.ValidateProjectName(pf.Name); err != nil {
			return nil, fmt.Errorf("validate project %q: %w", pf.Name, err)
		}
		if pf.Team == "" {
			return nil, fmt.Errorf("validate project %q: team is required", pf.Name)
		}
	}
	for _, rf := range roles {
		if err := validate.ValidateRole(map[string]any{"name": rf.Name}); err != nil {
			return nil, fmt.Errorf("validate role %q: %w", rf.Name, err)
		}
	}
	for _, pf := range permissions {
		if err := validate.ValidatePermission(map[string]any{"name": pf.Name}); err != nil {
			return nil, fmt.Errorf("validate permission %q: %w", pf.Name, err)
		}
	}
	for _, af := range agents {
		if af.Access != "" && af.Access != string(domain.AgentAccessActive) && af.Access != string(domain.AgentAccessDisabled) {
			return nil, fmt.Errorf("agent %q: access must be active or disabled, not %q", af.Name, af.Access)
		}
		if err := validate.ValidateAgent(map[string]any{"name": af.Name, "team": af.Team, "lead": af.Lead}); err != nil {
			return nil, fmt.Errorf("validate agent %q: %w", af.Name, err)
		}
	}
	sortedAgents, err := topoSortAgents(agents)
	if err != nil {
		return nil, fmt.Errorf("validate agents: %w", err)
	}
	for _, doc := range documents {
		if err := validate.ValidateDocument(map[string]any{"title": doc.FM.Title, "kind": doc.FM.Kind}); err != nil {
			return nil, fmt.Errorf("validate document %q: %w", doc.FM.Title, err)
		}
		if err := validate.Markdown(doc.Body); err != nil {
			return nil, fmt.Errorf("validate document %q content: %w", doc.FM.Title, err)
		}
		if err := validateDocumentOwner(doc.FM); err != nil {
			return nil, fmt.Errorf("validate document %q: %w", doc.FM.Title, err)
		}
	}
	for _, tf := range tasks {
		if err := validate.ValidateTask(map[string]any{
			"title": tf.Title, "team": tf.Team, "status": tf.Status,
		}); err != nil {
			return nil, fmt.Errorf("validate task %q: %w", tf.Title, err)
		}
	}

	var result ImportResult

	// created holds the IDs of the owners this import creates (in a dry run,
	// placeholders): they own no documents yet, so those need no lookup.
	created := make(map[string]bool)

	// Phase 2: Import teams
	teamIDs := make(map[string]string) // name -> ID
	for _, tf := range teams {
		id, updated, err := importTeam(ctx, ds, tf, opts)
		if err != nil {
			return nil, fmt.Errorf("import team %q: %w", tf.Name, err)
		}
		teamIDs[tf.Name] = id
		if updated {
			result.Updated++
		} else {
			created[id] = true
			result.Teams++
		}
	}
	resolveTeam := func(name string) (string, error) {
		if id, ok := teamIDs[name]; ok {
			return id, nil
		}
		existing, err := ds.LookupTeamByName(ctx, name)
		if err != nil {
			return "", err
		}
		teamIDs[name] = existing.ID
		return existing.ID, nil
	}

	// Import projects, which agents and project memory refer to
	projectIDs := make(map[string]string) // name -> ID
	for _, pf := range projects {
		tID, err := resolveTeam(pf.Team)
		if err != nil {
			return nil, fmt.Errorf("resolve team %q for project %q: %w", pf.Team, pf.Name, err)
		}
		id, updated, err := importProject(ctx, ds, pf, tID, opts)
		if err != nil {
			return nil, fmt.Errorf("import project %q: %w", pf.Name, err)
		}
		projectIDs[pf.Name] = id
		if updated {
			result.Updated++
		} else {
			created[id] = true
			result.Projects++
		}
	}
	resolveProject := func(name string) (string, error) {
		if id, ok := projectIDs[name]; ok {
			return id, nil
		}
		existing, err := ds.LookupProjectByName(ctx, name)
		if err != nil {
			return "", err
		}
		projectIDs[name] = existing.ID
		return existing.ID, nil
	}
	for _, af := range agents {
		if af.Project == "" {
			continue
		}
		if _, err := resolveProject(af.Project); err != nil {
			return nil, fmt.Errorf("resolve project %q for agent %q: %w", af.Project, af.Name, err)
		}
	}

	// Phase 3: Import roles (topological order)
	roleIDs := make(map[string]string) // name -> ID
	sortedRoles := topoSortRoles(roles)
	for _, rf := range sortedRoles {
		parentID := ""
		if rf.Parent != "" {
			var ok bool
			parentID, ok = roleIDs[rf.Parent]
			if !ok {
				existing, err := ds.LookupRoleByName(ctx, rf.Parent)
				if err != nil {
					return nil, fmt.Errorf("resolve parent role %q: %w", rf.Parent, err)
				}
				parentID = existing.ID
				roleIDs[rf.Parent] = parentID
			}
		}
		id, updated, err := importRole(ctx, ds, rf, parentID, teamIDs, opts)
		if err != nil {
			return nil, fmt.Errorf("import role %q: %w", rf.Name, err)
		}
		roleIDs[rf.Name] = id
		if updated {
			result.Updated++
		} else {
			created[id] = true
			result.Roles++
		}
	}

	// Phase 4: Import permissions
	for _, pf := range permissions {
		if !opts.DryRun {
			if err := ds.EnsurePermission(ctx, pf.Name); err != nil {
				return nil, fmt.Errorf("import permission %q: %w", pf.Name, err)
			}
		}
		result.Permissions++
	}

	// Import tool sets, which the agents refer to
	if err := importToolSets(ctx, ds, toolSets, agents, opts, &result); err != nil {
		return nil, err
	}

	// Phase 5: Import agents (with roles and permissions), leads first
	agentIDs := make(map[string]string) // name -> ID
	for _, af := range sortedAgents {
		tID, err := resolveTeam(af.Team)
		if err != nil {
			return nil, fmt.Errorf("resolve team %q for agent %q: %w", af.Team, af.Name, err)
		}

		leadID := ""
		if af.Lead != "" {
			var ok bool
			leadID, ok = agentIDs[af.Lead]
			if !ok {
				existing, err := ds.LookupAgentByName(ctx, af.Lead)
				if err != nil {
					return nil, fmt.Errorf("resolve lead %q for agent %q: %w", af.Lead, af.Name, err)
				}
				leadID = existing.ID
				agentIDs[af.Lead] = leadID
			}
		}

		id, updated, err := importAgent(ctx, ds, af, tID, leadID, roleIDs, teamIDs, opts)
		if err != nil {
			return nil, fmt.Errorf("import agent %q: %w", af.Name, err)
		}
		agentIDs[af.Name] = id
		if updated {
			result.Updated++
		} else {
			created[id] = true
			result.Agents++
		}
	}

	// Phase 6: Import documents
	for _, doc := range documents {
		ownerID := ""
		var err error
		switch domain.DocumentKind(doc.FM.Kind) {
		case domain.DocumentKindRole:
			id, ok := roleIDs[doc.FM.Role]
			if !ok {
				existing, err := ds.LookupRoleByName(ctx, doc.FM.Role)
				if err != nil {
					return nil, fmt.Errorf("resolve role %q for document %q: %w", doc.FM.Role, doc.FM.Title, err)
				}
				id = existing.ID
			}
			ownerID = id
		case domain.DocumentKindMemory:
			id, ok := agentIDs[doc.FM.Agent]
			if !ok {
				existing, err := ds.LookupAgentByName(ctx, doc.FM.Agent)
				if err != nil {
					return nil, fmt.Errorf("resolve agent %q for document %q: %w", doc.FM.Agent, doc.FM.Title, err)
				}
				id = existing.ID
			}
			ownerID = id
		case domain.DocumentKindTeamMemory:
			if ownerID, err = resolveTeam(doc.FM.Team); err != nil {
				return nil, fmt.Errorf("resolve team %q for document %q: %w", doc.FM.Team, doc.FM.Title, err)
			}
		case domain.DocumentKindProjectMemory:
			if ownerID, err = resolveProject(doc.FM.Project); err != nil {
				return nil, fmt.Errorf("resolve project %q for document %q: %w", doc.FM.Project, doc.FM.Title, err)
			}
		}

		updated, err := importDocument(ctx, ds, doc, ownerID, created[ownerID], opts)
		if err != nil {
			return nil, fmt.Errorf("import document %q: %w", doc.FM.Title, err)
		}
		if updated {
			result.Updated++
		} else {
			result.Documents++
		}
	}

	// Phase 7: Import tasks
	for _, tf := range tasks {
		tID, err := resolveTeam(tf.Team)
		if err != nil {
			return nil, fmt.Errorf("resolve team %q for task %q: %w", tf.Team, tf.Title, err)
		}

		agentID := ""
		if tf.Agent != "" {
			aID, ok := agentIDs[tf.Agent]
			if !ok {
				existing, err := ds.LookupAgentByName(ctx, tf.Agent)
				if err != nil {
					return nil, fmt.Errorf("resolve agent %q for task %q: %w", tf.Agent, tf.Title, err)
				}
				aID = existing.ID
			}
			agentID = aID
		}

		updated, err := importTask(ctx, ds, tf, tID, agentID, opts)
		if err != nil {
			return nil, fmt.Errorf("import task %q: %w", tf.Title, err)
		}
		if updated {
			result.Updated++
		} else {
			result.Tasks++
		}
	}

	return &result, nil
}

// --- helpers ---

type parsedDocument struct {
	FM   DocumentFrontMatter
	Body string
}

func parseDir[T any](dir, ext string) ([]T, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil // empty directory is fine
	}
	if err != nil {
		return nil, err
	}
	var items []T
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ext) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", e.Name(), err)
		}
		var item T
		if err := yaml.Unmarshal(data, &item); err != nil {
			return nil, fmt.Errorf("parse %s: %w", e.Name(), err)
		}
		items = append(items, item)
	}
	return items, nil
}

// parseToolSets is parseDir for tool sets, and validates them: unknown fields
// are refused as in the API.
func parseToolSets(dir string) ([]*domain.ToolSet, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sets []*domain.ToolSet
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", e.Name(), err)
		}
		var tf ToolSetFile
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&tf); err != nil {
			return nil, fmt.Errorf("parse %s: %w", e.Name(), err)
		}
		t := &domain.ToolSet{Name: tf.Name, Description: tf.Description, ToolSetContent: tf.ToolSetContent}
		if err := t.Normalize(); err != nil {
			return nil, fmt.Errorf("validate %s: %w", e.Name(), err)
		}
		sets = append(sets, t)
	}
	return sets, nil
}

func importToolSets(ctx context.Context, ds DataSource, sets []*domain.ToolSet, agents []AgentFile, opts ImportOptions, result *ImportResult) error {
	if len(sets) == 0 && !slices.ContainsFunc(agents, func(a AgentFile) bool { return a.ToolSet != "" }) {
		return nil
	}
	existing, err := ds.ListToolSets(ctx)
	if err != nil {
		return fmt.Errorf("list tool sets: %w", err)
	}
	known := map[string]bool{}
	for _, t := range existing {
		known[t.Name] = true
	}
	for _, t := range sets {
		if known[t.Name] && !opts.Upsert {
			return fmt.Errorf("import tool set %q: it already exists", t.Name)
		}
		if !opts.DryRun {
			if err := ds.PutToolSet(ctx, t); err != nil {
				return fmt.Errorf("import tool set %q: %w", t.Name, err)
			}
		}
		if known[t.Name] {
			result.Updated++
		} else {
			result.ToolSets++
		}
		known[t.Name] = true
	}
	for _, a := range agents {
		if a.ToolSet != "" && !known[a.ToolSet] {
			return fmt.Errorf("resolve tool set %q for agent %q: %w", a.ToolSet, a.Name, domain.ErrNotFound)
		}
	}
	return nil
}

func parseDocuments(dir string) ([]parsedDocument, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var docs []parsedDocument
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		fm, body, err := UnmarshalFrontMatter(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", e.Name(), err)
		}
		docs = append(docs, parsedDocument{FM: *fm, Body: body})
	}
	return docs, nil
}

func topoSortRoles(roles []RoleFile) []RoleFile {
	byName := make(map[string]RoleFile)
	for _, r := range roles {
		byName[r.Name] = r
	}
	var sorted []RoleFile
	visited := make(map[string]bool)
	var visit func(name string)
	visit = func(name string) {
		if visited[name] {
			return
		}
		visited[name] = true
		r, ok := byName[name]
		if !ok {
			return // external parent, already in system
		}
		if r.Parent != "" {
			visit(r.Parent)
		}
		sorted = append(sorted, r)
	}
	for _, r := range roles {
		visit(r.Name)
	}
	return sorted
}

// topoSortAgents orders agents so every lead in the set precedes its reports.
// Leads not in the set are assumed to already exist in the target. Returns
// domain.ErrCycleDetected for self-references or cycles among the files.
func topoSortAgents(agents []AgentFile) ([]AgentFile, error) {
	byName := make(map[string]AgentFile, len(agents))
	for _, a := range agents {
		byName[a.Name] = a
	}
	const (
		unvisited = iota
		visiting
		done
	)
	state := make(map[string]int, len(agents))
	sorted := make([]AgentFile, 0, len(agents))
	var visit func(name string) error
	visit = func(name string) error {
		a, ok := byName[name]
		if !ok {
			return nil // external lead, resolved against the target store
		}
		switch state[name] {
		case done:
			return nil
		case visiting:
			return fmt.Errorf("%w: agent lead chain through %q", domain.ErrCycleDetected, name)
		}
		if a.Lead == a.Name {
			return fmt.Errorf("%w: agent %q cannot be its own lead", domain.ErrCycleDetected, a.Name)
		}
		state[name] = visiting
		if a.Lead != "" {
			if err := visit(a.Lead); err != nil {
				return err
			}
		}
		state[name] = done
		sorted = append(sorted, a)
		return nil
	}
	for _, a := range agents {
		if err := visit(a.Name); err != nil {
			return nil, err
		}
	}
	return sorted, nil
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s_%x", prefix, b)
}

func importTeam(ctx context.Context, ds DataSource, tf TeamFile, opts ImportOptions) (string, bool, error) {
	existing, err := ds.LookupTeamByName(ctx, tf.Name)
	if err == nil {
		if !opts.Upsert {
			return "", false, fmt.Errorf("team %q already exists", tf.Name)
		}
		if tf.Slug != "" && tf.Slug != existing.Slug {
			return "", false, fmt.Errorf("team %q has slug %q, not %q: slugs are immutable", tf.Name, existing.Slug, tf.Slug)
		}
		if !opts.DryRun {
			// Fields missing from the file (older exports) stay unchanged.
			u := domain.TeamUpdate{Name: &tf.Name}
			if tf.DisplayName != "" {
				u.DisplayName = &tf.DisplayName
			}
			if tf.SharkfinHandle != "" {
				u.SharkfinHandle = &tf.SharkfinHandle
			}
			if tf.RolesLocked != nil && *tf.RolesLocked != existing.RolesLocked {
				u.RolesLocked = tf.RolesLocked
			}
			if mode := domain.OrgMemoryMode(tf.OrgMemory); mode != "" && mode != existing.OrgMemory {
				u.OrgMemory = &mode
			}
			if err := ds.UpdateTeam(ctx, existing.ID, u); err != nil {
				return "", false, err
			}
		}
		return existing.ID, true, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return "", false, err
	}
	id := newID("tm")
	if !opts.DryRun {
		t := &domain.Team{
			ID: id, Name: tf.Name, Slug: tf.Slug, DisplayName: tf.DisplayName, SharkfinHandle: tf.SharkfinHandle, RolesLocked: tf.RolesLocked != nil && *tf.RolesLocked,
			OrgMemory: domain.OrgMemoryMode(tf.OrgMemory),
			CreatedAt: tf.CreatedAt, UpdatedAt: tf.UpdatedAt,
		}
		if err := ds.CreateTeam(ctx, t); err != nil {
			return "", false, err
		}
		id = t.ID // REST data sources return a server-assigned ID
	}
	return id, false, nil
}

// roleOwnerID resolves the owner named in a role file.
func roleOwnerID(ctx context.Context, ds DataSource, owner string, teamIDs map[string]string) (string, error) {
	if owner == "" {
		return "", nil
	}
	if id, ok := teamIDs[owner]; ok {
		return id, nil
	}
	t, err := ds.LookupTeamByName(ctx, owner)
	if err != nil {
		return "", fmt.Errorf("resolve owner team %q: %w", owner, err)
	}
	teamIDs[owner] = t.ID
	return t.ID, nil
}

func importRole(ctx context.Context, ds DataSource, rf RoleFile, parentID string, teamIDs map[string]string, opts ImportOptions) (string, bool, error) {
	existing, err := ds.LookupRoleByName(ctx, rf.Name)
	if err == nil {
		if existing.Builtin {
			// Built-in roles are owned by Hive; keep the target's copy.
			return existing.ID, true, nil
		}
		if !opts.Upsert {
			return "", false, fmt.Errorf("role %q already exists", rf.Name)
		}
		if !opts.DryRun {
			ownerID, err := roleOwnerID(ctx, ds, rf.Owner, teamIDs)
			if err != nil {
				return "", false, err
			}
			// The owner first: the parent may belong to the same team.
			if ownerID != "" && ownerID != existing.OwnerTeamID {
				if err := ds.SetRoleOwner(ctx, existing.ID, ownerID); err != nil {
					return "", false, err
				}
			}
			if err := ds.UpdateRole(ctx, existing.ID, rf.Name, parentID); err != nil {
				return "", false, err
			}
			if lock := rf.Lock; lock != "" && lock != existing.LockMode {
				if err := ds.SetRoleLock(ctx, existing.ID, lock); err != nil {
					return "", false, err
				}
			}
		}
		return existing.ID, true, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return "", false, err
	}
	id := newID("rl")
	if !opts.DryRun {
		ownerID, err := roleOwnerID(ctx, ds, rf.Owner, teamIDs)
		if err != nil {
			return "", false, err
		}
		r := &domain.Role{ID: id, Name: rf.Name, ParentID: parentID, OwnerTeamID: ownerID, LockMode: rf.Lock, CreatedAt: rf.CreatedAt, UpdatedAt: rf.UpdatedAt}
		if err := ds.CreateRole(ctx, r); err != nil {
			return "", false, err
		}
		id = r.ID // REST data sources return a server-assigned ID
	}
	return id, false, nil
}

func importAgent(ctx context.Context, ds DataSource, af AgentFile, teamID, leadID string, roleIDs, teamIDs map[string]string, opts ImportOptions) (string, bool, error) {
	existing, err := ds.LookupAgentByName(ctx, af.Name)
	isNew := errors.Is(err, domain.ErrNotFound)
	if err != nil && !isNew {
		return "", false, err
	}
	if !isNew && !opts.Upsert {
		return "", false, fmt.Errorf("agent %q already exists", af.Name)
	}

	var id string
	updated := false
	if isNew {
		id = newID("ag")
		if !opts.DryRun {
			a := &domain.Agent{
				ID: id, Name: af.Name, TeamID: teamID,
				Model: af.Model, Runtime: af.Runtime, LeadID: leadID, ToolSet: af.ToolSet, Project: af.Project,
				CreatedAt: af.CreatedAt, UpdatedAt: af.UpdatedAt,
			}
			if err := ds.CreateAgent(ctx, a); err != nil {
				return "", false, err
			}
		}
	} else {
		id = existing.ID
		updated = true
		if !opts.DryRun {
			// Start from the stored record so pool-assignment fields survive.
			a := *existing
			a.Name, a.TeamID = af.Name, teamID
			a.Model, a.Runtime, a.LeadID = af.Model, af.Runtime, leadID
			if af.ToolSet != "" { // older exports lack it
				a.ToolSet = af.ToolSet
			}
			// The file is authoritative for the project, as for the lead:
			// no project clears it.
			a.Project = af.Project
			if err := ds.UpdateAgent(ctx, &a); err != nil {
				return "", false, err
			}
		}
	}

	if opts.DryRun {
		return id, updated, nil
	}

	// An import keeps a quarantine and never ends one.
	if af.Access == string(domain.AgentAccessDisabled) && (isNew || existing.Access.Allowed()) {
		if err := ds.DisableAgentAccess(ctx, id, "disabled in the imported data"); err != nil {
			return "", false, fmt.Errorf("disable access: %w", err)
		}
	}

	// Set roles
	if len(af.Roles) > 0 {
		var domainRoles []domain.AgentRole
		for _, ar := range af.Roles {
			rID, ok := roleIDs[ar.Role]
			if !ok {
				r, err := ds.LookupRoleByName(ctx, ar.Role)
				if err != nil {
					return "", false, fmt.Errorf("resolve role %q: %w", ar.Role, err)
				}
				rID = r.ID
			}
			domainRoles = append(domainRoles, domain.AgentRole{AgentID: id, RoleID: rID, Priority: ar.Priority})
		}
		if err := ds.SetAgentRoles(ctx, id, domainRoles); err != nil {
			return "", false, fmt.Errorf("set roles: %w", err)
		}
	}

	// Set permissions
	if len(af.Permissions) > 0 {
		var domainPerms []domain.AgentPermission
		for _, ap := range af.Permissions {
			scopeTeamID := ""
			if ap.ScopeTeam != "" {
				tID, ok := teamIDs[ap.ScopeTeam]
				if !ok {
					t, err := ds.LookupTeamByName(ctx, ap.ScopeTeam)
					if err != nil {
						return "", false, fmt.Errorf("resolve scope team %q: %w", ap.ScopeTeam, err)
					}
					tID = t.ID
				}
				scopeTeamID = tID
			}
			domainPerms = append(domainPerms, domain.AgentPermission{
				AgentID: id, PermissionID: ap.Permission, ScopeTeamID: scopeTeamID,
			})
		}
		if err := ds.SetAgentPermissions(ctx, id, domainPerms); err != nil {
			return "", false, fmt.Errorf("set permissions: %w", err)
		}
	}

	return id, updated, nil
}

// importDocument imports doc for its owner ownerID (empty for organization
// memory). newOwner reports that this import created the owner, so the
// document cannot exist yet.
func importDocument(ctx context.Context, ds DataSource, doc parsedDocument, ownerID string, newOwner bool, opts ImportOptions) (bool, error) {
	kind := domain.DocumentKind(doc.FM.Kind)
	// A document without load is loaded always, as before loads existed.
	load, err := domain.ParseDocumentLoad(doc.FM.Load)
	if err == nil {
		err = domain.ValidateDocumentLoad(kind, load)
	}
	if err != nil {
		return false, fmt.Errorf("document %q: %w", doc.FM.Title, err)
	}
	var existing *domain.Document
	if !newOwner {
		var err error
		existing, err = lookupDocument(ctx, ds, kind, ownerID, doc.FM.Title)
		if err != nil {
			return false, err
		}
	}
	if existing != nil {
		if !opts.Upsert {
			return false, fmt.Errorf("document %q already exists", doc.FM.Title)
		}
		if !opts.DryRun {
			var err error
			u := domain.DocumentUpdate{Title: doc.FM.Title, Content: doc.Body}
			if kind.IsMemory() {
				u.Load = load
			}
			if kind.IsSharedMemory() {
				u.UpdatedBy = doc.FM.UpdatedBy
				err = ds.UpdateSharedMemory(ctx, kind, ownerID, existing.ID, u)
			} else {
				err = ds.UpdateDocument(ctx, existing.ID, u)
			}
			if err != nil {
				return false, err
			}
		}
		return true, nil
	}
	if !opts.DryRun {
		d := &domain.Document{
			ID: newID("doc"), Kind: kind,
			Title: doc.FM.Title, Content: doc.Body, Load: load,
			CreatedAt: doc.FM.CreatedAt, UpdatedAt: doc.FM.UpdatedAt,
		}
		switch kind {
		case domain.DocumentKindRole:
			d.RoleID = ownerID
		case domain.DocumentKindMemory:
			d.AgentID = ownerID
		case domain.DocumentKindTeamMemory:
			d.TeamID = ownerID
		case domain.DocumentKindProjectMemory:
			d.ProjectID = ownerID
		}
		if kind.IsSharedMemory() {
			d.AuthorID, d.UpdatedBy = doc.FM.Author, doc.FM.UpdatedBy
		}
		if err := ds.CreateDocument(ctx, d); err != nil {
			return false, err
		}
	}
	return false, nil
}

// lookupDocument returns the document of kind owned by ownerID titled title,
// or nil when there is none.
func lookupDocument(ctx context.Context, ds DataSource, kind domain.DocumentKind, ownerID, title string) (*domain.Document, error) {
	if !kind.IsSharedMemory() {
		d, err := ds.LookupDocumentByOwnerAndTitle(ctx, ownerID, title)
		if errors.Is(err, domain.ErrNotFound) {
			return nil, nil
		}
		return d, err
	}
	docs, err := ds.ListSharedMemory(ctx, kind, ownerID)
	if err != nil {
		return nil, err
	}
	for _, d := range docs {
		if d.Title == title {
			return d, nil
		}
	}
	return nil, nil
}

// validateDocumentOwner checks that a document names exactly the owner its
// kind requires.
func validateDocumentOwner(fm DocumentFrontMatter) error {
	owners := map[string]string{"role": fm.Role, "agent": fm.Agent, "team": fm.Team, "project": fm.Project}
	want := map[domain.DocumentKind]string{
		domain.DocumentKindRole:          "role",
		domain.DocumentKindMemory:        "agent",
		domain.DocumentKindTeamMemory:    "team",
		domain.DocumentKindProjectMemory: "project",
		domain.DocumentKindOrgMemory:     "",
	}
	field, ok := want[domain.DocumentKind(fm.Kind)]
	if !ok {
		return fmt.Errorf("unknown kind %q", fm.Kind)
	}
	for name, value := range owners {
		switch {
		case name == field && value == "":
			return fmt.Errorf("kind %q requires %s", fm.Kind, name)
		case name != field && value != "":
			return fmt.Errorf("kind %q does not take %s", fm.Kind, name)
		}
	}
	return nil
}

// importProject creates the project, or with Upsert accepts an existing one
// of the same team: project names and teams never change.
func importProject(ctx context.Context, ds DataSource, pf ProjectFile, teamID string, opts ImportOptions) (string, bool, error) {
	existing, err := ds.LookupProjectByName(ctx, pf.Name)
	if err == nil {
		if !opts.Upsert {
			return "", false, fmt.Errorf("project %q already exists", pf.Name)
		}
		if existing.TeamID != teamID {
			return "", false, fmt.Errorf("project %q belongs to another team than %q: project teams are immutable", pf.Name, pf.Team)
		}
		return existing.ID, true, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return "", false, err
	}
	id := newID("prj")
	if !opts.DryRun {
		p := &domain.Project{ID: id, Name: pf.Name, TeamID: teamID, CreatedAt: pf.CreatedAt, UpdatedAt: pf.UpdatedAt}
		if err := ds.CreateProject(ctx, p); err != nil {
			return "", false, err
		}
		id = p.ID // REST data sources return a server-assigned ID
	}
	return id, false, nil
}

func importTask(ctx context.Context, ds DataSource, tf TaskFile, teamID, agentID string, opts ImportOptions) (bool, error) {
	existing, err := ds.LookupTaskByTeamAndTitle(ctx, teamID, tf.Title)
	if err == nil {
		if !opts.Upsert {
			return false, fmt.Errorf("task %q already exists", tf.Title)
		}
		if !opts.DryRun {
			t := &domain.Task{
				Title: tf.Title, Description: tf.Description,
				Status: domain.TaskStatus(tf.Status), AgentID: agentID,
			}
			if err := ds.UpdateTask(ctx, existing.ID, t); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return false, err
	}
	if !opts.DryRun {
		t := &domain.Task{
			ID: newID("tk"), TeamID: teamID, AgentID: agentID,
			Title: tf.Title, Description: tf.Description,
			Status:    domain.TaskStatus(tf.Status),
			CreatedAt: tf.CreatedAt, UpdatedAt: tf.UpdatedAt,
		}
		if err := ds.CreateTask(ctx, t); err != nil {
			return false, err
		}
	}
	return false, nil
}
