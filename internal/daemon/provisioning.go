// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/metrics"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/charmbracelet/log"
)

// ProvisioningService resolves agent provisioning data by composing
// role inheritance chains, base prompts, and team and agent memory into a hierarchical response.
type ProvisioningService struct {
	store        domain.Store
	health       *HealthService
	profiles     *ProfileService
	maxRoleDepth int
	metrics      *metrics.Metrics
	memoryShare  float64
	// wake wakes persistent agents; it decides Wakeable. Nil: the nexus
	// backend without --nexus-url.
	wake *replace.Service
}

// SetWake sets the service that wakes persistent agents (nil: the nexus
// backend without --nexus-url), which decides whether an agent is wakeable.
// Call it before serving requests.
func (ps *ProvisioningService) SetWake(wake *replace.Service) {
	ps.wake = wake
}

// ProvisioningOptions are what the caller reports about itself. Both are
// optional: the model is the one the runtime really runs (it follows
// auto-switches), the window the harness really gets.
type ProvisioningOptions struct {
	Model         string
	ContextWindow int64
}

// SetMemoryShare sets the share of the context window that the memory loaded
// at start may take (default domain.DefaultMemoryShare). Values outside
// (0, 1] are ignored.
func (ps *ProvisioningService) SetMemoryShare(share float64) {
	if share > 0 && share <= 1 {
		ps.memoryShare = share
	}
}

// NewProvisioningService creates a new ProvisioningService.
func NewProvisioningService(store domain.Store, health *HealthService, maxRoleDepth int) *ProvisioningService {
	if maxRoleDepth <= 0 {
		maxRoleDepth = 10 // fallback to default
	}
	return &ProvisioningService{
		store:        store,
		health:       health,
		profiles:     NewProfileService(store),
		maxRoleDepth: maxRoleDepth,
		memoryShare:  domain.DefaultMemoryShare,
	}
}

// Profiles returns the profile service used for provisioning.
func (ps *ProvisioningService) Profiles() *ProfileService {
	return ps.profiles
}

// SetMetrics records resolutions in m. Call it before serving requests.
func (ps *ProvisioningService) SetMetrics(m *metrics.Metrics) {
	ps.metrics = m
}

// Resolve builds the complete provisioning response for an agent.
func (ps *ProvisioningService) Resolve(ctx context.Context, agentID string, opts ...ProvisioningOptions) (*domain.ProvisioningResponse, error) {
	var opt ProvisioningOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	resp, err := ps.resolve(ctx, agentID, opt)
	ps.metrics.Provisioning(err)
	return resp, err
}

// Serve is Resolve for the agent itself: it also records which document
// versions the agent was given. Someone else looking at an agent's
// provisioning must use Resolve, or the record would show documents the agent
// never loaded.
func (ps *ProvisioningService) Serve(ctx context.Context, agentID string, opts ...ProvisioningOptions) (*domain.ProvisioningResponse, error) {
	resp, err := ps.Resolve(ctx, agentID, opts...)
	if err == nil {
		ps.recordLoaded(ctx, agentID, resp)
	}
	return resp, err
}

// loadedRecordTimeout bounds the recording of what was served, so that it can
// never hold up provisioning for long.
const loadedRecordTimeout = 2 * time.Second

// recordLoaded records the document versions in resp for the agent when they
// differ from the last record. A failure is only logged: provisioning goes on.
func (ps *ProvisioningService) recordLoaded(ctx context.Context, agentID string, resp *domain.ProvisioningResponse) {
	var ids []string
	add := func(docs []domain.Document) {
		for _, d := range docs {
			if !strings.HasPrefix(d.ID, "synthetic:") {
				ids = append(ids, d.ID)
			}
		}
	}
	for _, g := range resp.Roles {
		for _, e := range g.Chain {
			add(e.Documents)
		}
	}
	add(resp.OrgMemory)
	add(resp.TeamMemory)
	add(resp.ProjectMemory)
	add(resp.Memory)
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadedRecordTimeout)
	defer cancel()
	if _, err := ps.store.RecordLoadedDocuments(rctx, agentID, ids, time.Now().UTC()); err != nil {
		log.Warn("provisioning: could not record the loaded documents", "agent_id", agentID, "error", err)
	}
}

func (ps *ProvisioningService) resolve(ctx context.Context, agentID string, opt ProvisioningOptions) (*domain.ProvisioningResponse, error) {
	agent, err := ps.store.GetAgent(ctx, agentID)
	if err != nil {
		return nil, fmt.Errorf("get agent: %w", err)
	}

	var groups []domain.ProvisioningRoleGroup
	var memory []domain.Document
	var currentAssignment *domain.CurrentAssignment

	if agent.CurrentWorkflowID != "" {
		currentAssignment = &domain.CurrentAssignment{
			Role:           agent.AssignedRole,
			Project:        agent.CurrentProject,
			WorkflowID:     agent.CurrentWorkflowID,
			LeaseExpiresAt: agent.LeaseExpiresAt,
		}

		role, err := ps.store.LookupRoleByName(ctx, agent.AssignedRole)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				log.Warn("provisioning: claimed agent has unknown assigned_role",
					"agent_id", agent.ID, "assigned_role", agent.AssignedRole)
				// groups stays empty; fall through to memory synthesis.
			} else {
				return nil, fmt.Errorf("lookup current role %q: %w", agent.AssignedRole, err)
			}
		} else {
			chain, err := ps.store.GetRoleChain(ctx, role.ID, ps.maxRoleDepth)
			if err != nil {
				return nil, fmt.Errorf("get current role chain: %w", err)
			}
			entries := make([]domain.ProvisioningChainEntry, 0, len(chain))
			for _, r := range chain {
				docs, err := ps.store.ListRoleDocuments(ctx, r.ID)
				if err != nil {
					return nil, fmt.Errorf("list documents for role %s: %w", r.ID, err)
				}
				docSlice := make([]domain.Document, len(docs))
				for i, d := range docs {
					docSlice[i] = *d
				}
				entries = append(entries, domain.ProvisioningChainEntry{
					Role: r.Name, Documents: docSlice,
				})
			}
			groups = []domain.ProvisioningRoleGroup{{Priority: 0, Chain: entries}}
		}

		now := time.Now().UTC()
		memory = append(memory, domain.Document{
			ID:        "synthetic:current-project",
			Kind:      domain.DocumentKindMemory,
			Title:     "Current Project",
			Content:   fmt.Sprintf("You are currently acting as **%s** for project **%s**.\n", agent.AssignedRole, agent.CurrentProject),
			AgentID:   agent.ID,
			CreatedAt: now, UpdatedAt: now,
		})
	} else {
		agentRoles, err := ps.store.GetAgentRoles(ctx, agentID)
		if err != nil {
			return nil, fmt.Errorf("get agent roles: %w", err)
		}

		groups = make([]domain.ProvisioningRoleGroup, 0, len(agentRoles))
		for _, ar := range agentRoles {
			chain, err := ps.store.GetRoleChain(ctx, ar.RoleID, ps.maxRoleDepth)
			if err != nil {
				return nil, fmt.Errorf("get role chain for %s: %w", ar.RoleID, err)
			}

			entries := make([]domain.ProvisioningChainEntry, 0, len(chain))
			for _, role := range chain {
				docs, err := ps.store.ListRoleDocuments(ctx, role.ID)
				if err != nil {
					return nil, fmt.Errorf("list documents for role %s: %w", role.ID, err)
				}

				docSlice := make([]domain.Document, len(docs))
				for i, d := range docs {
					docSlice[i] = *d
				}

				entries = append(entries, domain.ProvisioningChainEntry{
					Role:      role.Name,
					Documents: docSlice,
				})
			}

			groups = append(groups, domain.ProvisioningRoleGroup{
				Priority: ar.Priority,
				Chain:    entries,
			})
		}
	}

	memDocs, err := ps.store.ListAgentMemory(ctx, agentID)
	if err != nil {
		return nil, fmt.Errorf("list agent memory: %w", err)
	}
	var refs domain.ProvisioningReferenceCounts
	memDocs, refs.Memory = splitReference(memDocs)
	for _, d := range memDocs {
		memory = append(memory, *d)
	}

	teamDocs, err := ps.store.ListTeamMemory(ctx, agent.TeamID)
	if err != nil {
		return nil, fmt.Errorf("list team memory: %w", err)
	}
	teamDocs, refs.Team = splitReference(teamDocs)
	teamMemory := derefDocs(teamDocs)

	// Decided before anything is listed, so that the budget, the dropped IDs
	// and the counts say nothing about it either. The agent's grants to read
	// organization memory don't matter here.
	var orgMemory []domain.Document
	if !restrictedFromOrgMemory(ctx, ps.store, agent.TeamID) {
		orgDocs, err := ps.store.ListOrgMemory(ctx)
		if err != nil {
			return nil, fmt.Errorf("list org memory: %w", err)
		}
		orgDocs, refs.Org = splitReference(orgDocs)
		orgMemory = derefDocs(orgDocs)
	}

	projectMemory, projectRefs, err := ps.projectMemory(ctx, agent)
	if err != nil {
		return nil, err
	}
	refs.Project = projectRefs

	// Resolve the profile first: base prompts match the reported model, else
	// the profile's effective provider, model and harness/runtime/account kind
	// (falling back to the agent's legacy fields), since profile-managed agents carry a generic
	// runtime and no model of their own.
	profile, err := ps.profiles.Resolve(ctx, agent)
	if err != nil {
		return nil, fmt.Errorf("resolve profile: %w", err)
	}
	// The model the runtime reports wins over the profile's (it follows
	// auto-switches and per-item model overrides).
	target := domain.ProfileBasePromptTarget(profile, agent.Runtime, agent.Model).WithReportedModel(opt.Model)
	provider := target.Provider
	allPrompts, err := ps.store.ListBasePrompts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list base prompts: %w", err)
	}
	memberships, err := ps.store.ListTeamMemberships(ctx, domain.MemberKindAgent, agent.ID)
	if err != nil {
		return nil, fmt.Errorf("list agent teams: %w", err)
	}
	teamIDs := make([]string, len(memberships))
	for i, m := range memberships {
		teamIDs[i] = m.TeamID
	}
	basePrompts := domain.ComposeBasePromptsFor(allPrompts, target, teamIDs...)

	var shutdownPrompt string
	for _, b := range allPrompts {
		if b.ID == domain.ShutdownHandoffPromptID && b.Enabled {
			shutdownPrompt = b.Content
		}
	}

	var handoff *domain.ProvisioningHandoff
	h, err := ps.store.GetAgentHandoff(ctx, agentID)
	switch {
	case err == nil:
		handoff = &domain.ProvisioningHandoff{AgentID: h.AgentID, Content: h.Content, UpdatedAt: h.UpdatedAt, NoteVersion: h.NoteVersion}
	case !errors.Is(err, domain.ErrNotFound):
		return nil, fmt.Errorf("get agent handoff: %w", err)
	}

	toolBindings, err := ps.store.ListToolBindings(ctx, agentID)
	if err != nil {
		return nil, fmt.Errorf("list tool bindings: %w", err)
	}

	wakeSpec, err := ps.store.GetAgentWakeSpec(ctx, agentID)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		wakeSpec = nil
	case err != nil:
		return nil, fmt.Errorf("get agent wake spec: %w", err)
	}
	wakeBlocker := ps.wake.WakeBlocker(agent, wakeSpec)

	sel, err := ps.selectMemory(ctx, agent, profile, provider, opt, &memory, &teamMemory, &orgMemory, &projectMemory, &refs)
	if err != nil {
		return nil, err
	}

	// The memory switch of the agent's team or project removes memory at
	// every level; role documents and base prompts are instructions and stay.
	memoryOff, err := agentMemoryOff(ctx, ps.store, agent)
	if err != nil {
		return nil, err
	}
	if memoryOff != "" {
		memory, teamMemory, orgMemory, projectMemory = nil, nil, nil, nil
		refs = domain.ProvisioningReferenceCounts{}
		sel.tokens, sel.dropped = 0, nil
	}

	pause, err := ps.store.GetAgentPause(ctx, agent.ID)
	if err != nil {
		return nil, fmt.Errorf("get agent pause: %w", err)
	}

	return &domain.ProvisioningResponse{
		Profile: profile,
		Agent: domain.AgentIdentity{
			ID:       agent.ID,
			Name:     agent.Name,
			TeamID:   agent.TeamID,
			Model:    agent.Model,
			Runtime:  agent.Runtime,
			Provider: provider,
			LeadID:   agent.LeadID,
			Project:  agent.Project,
		},
		CurrentAssignment: currentAssignment,
		BasePrompts:       basePrompts,
		Roles:             groups,
		OrgMemory:         orgMemory,
		TeamMemory:        teamMemory,
		ProjectMemory:     projectMemory,
		Memory:            memory,
		ReferenceCounts:   refs,
		MemoryDisabled:    memoryOff != "",

		Model:              sel.model,
		Tier:               sel.tier,
		ContextWindow:      sel.window,
		MemoryBudgetTokens: sel.budget,
		MemoryTokens:       sel.tokens,
		ScaffoldDropped:    sel.dropped,

		Handoff:               handoff,
		ShutdownHandoffPrompt: shutdownPrompt,
		ToolBindings:          toolBindings,
		Wakeable:              wakeBlocker == "",
		WakeBlocker:           wakeBlocker,
		AgentPause:            provisioningPause(pause),
	}, nil
}

// splitReference returns the documents that may load (always and scaffold; the
// scaffold ones are decided by selectMemory), and how many have load
// reference: those are left out of provisioning and only counted.
func splitReference(docs []*domain.Document) ([]*domain.Document, int) {
	kept := docs[:0:0]
	for _, d := range docs {
		if d.Load == domain.DocumentLoadReference {
			continue
		}
		kept = append(kept, d)
	}
	return kept, len(docs) - len(kept)
}

// derefDocs copies documents out of their pointers; nil when there are none,
// so empty memory levels are left out of the response.
func derefDocs(docs []*domain.Document) []domain.Document {
	if len(docs) == 0 {
		return nil
	}
	out := make([]domain.Document, len(docs))
	for i, d := range docs {
		out[i] = *d
	}
	return out
}

// projectMemory returns the memory of the agent's project, then that of the
// project named by its current assignment when that is another known project,
// with the number of reference documents left out.
func (ps *ProvisioningService) projectMemory(ctx context.Context, agent *domain.Agent) ([]domain.Document, int, error) {
	var out []domain.Document
	refs := 0
	seen := map[string]bool{}
	for _, name := range []string{agent.Project, agent.CurrentProject} {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		p, err := ps.store.LookupProjectByName(ctx, name)
		if errors.Is(err, domain.ErrNotFound) {
			// current_assignment.project is free-form; only known projects count.
			continue
		}
		if err != nil {
			return nil, 0, fmt.Errorf("lookup project %q: %w", name, err)
		}
		docs, err := ps.store.ListProjectMemory(ctx, p.ID)
		if err != nil {
			return nil, 0, fmt.Errorf("list project memory: %w", err)
		}
		docs, n := splitReference(docs)
		refs += n
		out = append(out, derefDocs(docs)...)
	}
	// Both projects' memory together, most recently updated first.
	slices.SortStableFunc(out, func(a, b domain.Document) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out, refs, nil
}

// ValidateRoleParent checks that setting roleID's parent to newParentID
// would not create a cycle or exceed the max role depth.
func (ps *ProvisioningService) ValidateRoleParent(ctx context.Context, roleID, newParentID string) error {
	if newParentID == "" {
		return nil
	}

	if roleID != "" && roleID == newParentID {
		return fmt.Errorf("%w: role cannot be its own parent", domain.ErrCycleDetected)
	}

	ancestorChain, err := ps.store.GetRoleChain(ctx, newParentID, ps.maxRoleDepth)
	if err != nil {
		return fmt.Errorf("get ancestor chain: %w", err)
	}

	if roleID != "" {
		for _, ancestor := range ancestorChain {
			if ancestor.ID == roleID {
				return fmt.Errorf("%w: %s already appears in the ancestor chain of %s",
					domain.ErrCycleDetected, roleID, newParentID)
			}
		}
	}

	descendantDepth := 0
	if roleID != "" {
		descendantDepth, err = ps.maxDescendantDepth(ctx, roleID)
		if err != nil {
			return fmt.Errorf("get descendant depth: %w", err)
		}
	}

	totalDepth := descendantDepth + 1 + len(ancestorChain)
	if totalDepth > ps.maxRoleDepth {
		return fmt.Errorf("%w: depth %d exceeds max %d",
			domain.ErrDepthExceeded, totalDepth, ps.maxRoleDepth)
	}

	return nil
}

func (ps *ProvisioningService) maxDescendantDepth(ctx context.Context, roleID string) (int, error) {
	return ps.walkDescendants(ctx, roleID, 0)
}

func (ps *ProvisioningService) walkDescendants(ctx context.Context, roleID string, currentDepth int) (int, error) {
	if currentDepth >= ps.maxRoleDepth {
		return currentDepth, nil
	}

	children, err := ps.store.ListRoles(ctx, roleID)
	if err != nil {
		return 0, fmt.Errorf("list children of %s: %w", roleID, err)
	}

	if len(children) == 0 {
		return currentDepth, nil
	}

	maxDepth := currentDepth
	for _, child := range children {
		d, err := ps.walkDescendants(ctx, child.ID, currentDepth+1)
		if err != nil {
			return 0, err
		}
		if d > maxDepth {
			maxDepth = d
		}
	}
	return maxDepth, nil
}

// AuditRoleDepths scans all role chains at boot time and reports any that
// exceed maxRoleDepth to the HealthService as warnings.
func (ps *ProvisioningService) AuditRoleDepths(ctx context.Context) {
	roles, err := ps.store.ListRoles(ctx, "")
	if err != nil {
		ps.health.AddError(fmt.Sprintf("role depth audit failed: %v", err))
		return
	}

	checked := 0
	violations := 0
	for _, role := range roles {
		chain, err := ps.store.GetRoleChain(ctx, role.ID, ps.maxRoleDepth+1)
		if err != nil {
			ps.health.AddWarning(fmt.Sprintf("role depth audit: failed to get chain for role %q: %v", role.Name, err))
			continue
		}
		checked++
		if len(chain) > ps.maxRoleDepth {
			violations++
			ps.health.AddWarning(fmt.Sprintf(
				"role %q has chain depth %d (max %d)",
				role.Name, len(chain), ps.maxRoleDepth,
			))
		}
	}

	log.Debug("role depth audit complete", "roles_checked", checked, "violations", violations)
}

// memorySelection is what selectMemory decided, for the response.
type memorySelection struct {
	model   string
	tier    domain.ModelTier
	window  int64
	budget  int64
	tokens  int64
	dropped []string
}

// selectMemory decides which scaffold documents load for the model the agent
// runs, and removes the others from the memory levels (counting them as
// reference). The model is the one the caller reports, else the profile's,
// else the agent's configured one; its tier comes from the matching preset
// and its window from the report, else the catalog. Frontier models get all
// scaffold documents as reference; standard and basic models load them within
// a share of the window, dropping the lowest priority ones first.
func (ps *ProvisioningService) selectMemory(ctx context.Context, agent *domain.Agent, profile *domain.ResolvedProfile, provider string, opt ProvisioningOptions,
	memory, team, org, project *[]domain.Document, refs *domain.ProvisioningReferenceCounts) (memorySelection, error) {
	model := opt.Model
	if model == "" && profile != nil {
		model = profile.Model
	}
	if model == "" {
		model = agent.Model
	}
	sel := memorySelection{model: model, tier: domain.ModelTierStandard}

	presets, err := ps.store.ListModelPresets(ctx)
	if err != nil {
		return sel, fmt.Errorf("list model presets: %w", err)
	}
	var preset *domain.ModelPreset
	profileModel := profile != nil && model == profile.Model
	if profileModel && profile.Preset != "" {
		for _, p := range presets {
			if p != nil && p.Name == profile.Preset {
				preset = p
			}
		}
	}
	if preset == nil && model != "" {
		preset = domain.MatchPreset(presets, provider, model)
	}
	if preset != nil {
		sel.tier = preset.Tier.Effective()
	}

	// The harness report wins, then the resolved selection (including
	// overrides), then the matched preset and provider default. Never use a
	// different model's limits when the harness switches models.
	sel.window = opt.ContextWindow
	var metadata *domain.ModelContextMetadata
	if profileModel {
		metadata = profile.ModelContext
		if sel.window <= 0 {
			sel.window = settingInt(profile.Settings, "context_window")
		}
	} else if profile != nil && model != "" {
		models, err := ps.store.ListDiscoveredModels(ctx, profile.Account)
		if err != nil {
			return sel, fmt.Errorf("list discovered models: %w", err)
		}
		for _, m := range models {
			if m.ModelID == model {
				metadata = m.ModelContext()
				break
			}
		}
	}
	if sel.window <= 0 && preset != nil {
		sel.window = settingInt(preset.Settings, "context_window")
	}
	if sel.window <= 0 {
		sel.window = metadata.GetContextWindow()
	}
	if limit := metadata.GetMaxContextWindow(); limit > 0 {
		sel.window = min(sel.window, limit)
	}
	sel.budget = domain.MemoryBudget(sel.window, ps.memoryShare)

	// Gather what loads at start: always documents are fixed, scaffold ones
	// are candidates.
	levels := []struct {
		docs  *[]domain.Document
		rank  domain.MemoryLevelRank
		count *int
	}{
		{org, domain.MemoryLevelOrg, &refs.Org},
		{team, domain.MemoryLevelTeam, &refs.Team},
		{project, domain.MemoryLevelProject, &refs.Project},
		{memory, domain.MemoryLevelAgent, &refs.Memory},
	}
	var always int64
	var cands []domain.ScaffoldCandidate
	for _, l := range levels {
		for i := range *l.docs {
			d := &(*l.docs)[i]
			if d.Load == domain.DocumentLoadScaffold {
				cands = append(cands, domain.ScaffoldCandidate{ID: d.ID, Level: l.rank, UpdatedAt: d.UpdatedAt, Tokens: domain.DocumentTokens(d)})
			} else {
				always += domain.DocumentTokens(d)
			}
		}
	}
	keep, dropped, tokens := domain.SelectScaffold(sel.tier, always, sel.budget, cands)
	sel.tokens = tokens
	for _, c := range cands {
		if dropped[c.ID] {
			sel.dropped = append(sel.dropped, c.ID)
		}
	}
	slices.Sort(sel.dropped)
	for _, l := range levels {
		kept := (*l.docs)[:0:0]
		for _, d := range *l.docs {
			if d.Load == domain.DocumentLoadScaffold && !keep[d.ID] {
				*l.count++
				continue
			}
			kept = append(kept, d)
		}
		if len(kept) == 0 {
			kept = nil
		}
		*l.docs = kept
	}
	return sel, nil
}

// settingInt reads an integer setting such as context_window.
func settingInt(settings map[string]any, key string) int64 {
	switch v := settings[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	}
	return 0
}
