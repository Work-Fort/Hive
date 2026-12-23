// SPDX-License-Identifier: Apache-2.0

// Package rollout switches many agents to another provider account, one at a
// time: it saves each agent's profile, replaces the agent, waits until it runs
// on the new profile, and pauses at the first failure.
package rollout

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// ErrConfirmationRequired is returned when a rollout would leave no agent on
// another account and the caller did not confirm that.
var ErrConfirmationRequired = errors.New("confirmation required")

// Request selects agents and the account to switch them to. Exactly one of
// AgentIDs, TeamID and All selects the agents.
type Request struct {
	AgentIDs []string
	TeamID   string
	All      bool
	// Exclude removes agents (IDs or names) from the selection, for example
	// to keep one on its current account as a fallback.
	Exclude []string
	Account string
	// Model, when set, is given to every agent. Otherwise each agent keeps its
	// model when the account offers it, else gets the account's default model.
	Model  string
	Preset string
	// Confirm accepts the warning that no agent would be left on another
	// account.
	Confirm bool
	// CallerID is the agent ID of the caller, empty for people.
	CallerID string
	Actor    string
	// Auto marks an auto switch rollout (never pauses at a failure).
	Auto bool
	// Authorize is called once for every distinct team of the selected
	// agents before anything else is read; an error refuses the rollout.
	Authorize func(teamID string) error
}

// PlanAgent is what the rollout plans for one agent.
type PlanAgent struct {
	domain.RolloutAgent
	TeamName    string
	FromRuntime string
	ToRuntime   string
	// Warnings are shown in the preview; they do not stop the rollout.
	Warnings []string
	agent    *domain.Agent
	spec     *domain.ProfileSpec
}

// Plan is the preview of a rollout.
type Plan struct {
	Account      string
	AccountKind  string
	Runtime      string
	Harness      string
	Model        string
	Preset       string
	DefaultModel string
	Scope        domain.RolloutScope
	TeamID       string
	Agents       []*PlanAgent
	Warnings     []string
	// AllOnOneAccount is set when more than one account exists and no agent
	// that is switched on would be left on another account.
	AllOnOneAccount bool
	// FallbackCandidates are agents of the rollout that should rather stay on
	// their account as a fallback (helper and infrastructure agents).
	FallbackCandidates []string
}

// Counts returns how many agents are switched, only updated and skipped.
func (p *Plan) Counts() (switched, updated, skipped int) {
	for _, a := range p.Agents {
		switch a.Action {
		case domain.RolloutActionSwitch:
			switched++
		case domain.RolloutActionUpdate:
			updated++
		default:
			skipped++
		}
	}
	return switched, updated, skipped
}

// DangerMessage explains AllOnOneAccount.
func (p *Plan) DangerMessage() string {
	return fmt.Sprintf("After this rollout no agent is left on another account than %s. If %s fails, every agent may stop answering, "+
		"including the helper or infrastructure agent you would use to fix it. Keep at least one agent, ideally the helper or "+
		"infrastructure agent, on a different account as a fallback.", p.Account, p.Account)
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", domain.ErrInvalidProfile, fmt.Sprintf(format, args...))
}

// Plan validates req and works out what the rollout does to each agent.
func (s *Service) Plan(ctx context.Context, req Request) (*Plan, error) {
	if req.Account == "" {
		return nil, invalid("account is required")
	}
	scope, agents, err := s.selectAgents(ctx, req)
	if err != nil {
		return nil, err
	}
	if req.Authorize != nil {
		teams := map[string]bool{}
		for _, a := range agents {
			if !teams[a.TeamID] {
				teams[a.TeamID] = true
				if err := req.Authorize(a.TeamID); err != nil {
					return nil, err
				}
			}
		}
	}
	acct, err := s.Store.GetProviderAccount(ctx, req.Account)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, invalid("unknown account %q", req.Account)
	}
	if err != nil {
		return nil, err
	}
	if req.Preset != "" {
		if _, err := s.Store.GetModelPreset(ctx, req.Preset); errors.Is(err, domain.ErrNotFound) {
			return nil, invalid("unknown preset %q", req.Preset)
		} else if err != nil {
			return nil, err
		}
	}
	runtime, harness, provider := acct.Effective()
	p := &Plan{
		Account: acct.Name, AccountKind: acct.Kind, Runtime: runtime, Harness: harness,
		Model: req.Model, Preset: req.Preset, Scope: scope,
	}
	if scope == domain.RolloutScopeTeam {
		p.TeamID = agents[0].TeamID
	}

	// The effective profile of every agent: the models in use count as
	// offered, and the fallback check looks at all of them.
	everyone, err := s.Store.ListAgents(ctx, "")
	if err != nil {
		return nil, err
	}
	effective := map[string]*domain.ResolvedProfile{}
	for _, a := range everyone {
		if r, err := s.Profiles.Compute(ctx, a); err == nil && r != nil {
			effective[a.ID] = r
		}
	}
	offered, err := s.offeredModels(ctx, acct, provider, effective)
	if err != nil {
		return nil, err
	}
	p.DefaultModel = defaultModel(acct.Name, offered, effective)
	if req.Model != "" && !offered[req.Model] {
		if len(offered) > 0 {
			return nil, invalid("account %s does not offer model %q", acct.Name, req.Model)
		}
		p.Warnings = append(p.Warnings, fmt.Sprintf("Hive knows no models of account %s, so it cannot check model %s.", acct.Name, req.Model))
	}

	teamNames := map[string]string{}
	for _, a := range agents {
		if _, ok := teamNames[a.TeamID]; !ok && a.TeamID != "" {
			teamNames[a.TeamID] = a.TeamID
			if t, err := s.Store.GetTeam(ctx, a.TeamID); err == nil {
				teamNames[a.TeamID] = t.Name
			}
		}
	}

	var missingModel []string
	for _, a := range agents {
		pa := &PlanAgent{
			RolloutAgent: domain.RolloutAgent{AgentID: a.ID, AgentName: a.Name, TeamID: a.TeamID, Status: domain.RolloutAgentWaiting},
			TeamName:     teamNames[a.TeamID], ToRuntime: runtime, agent: a,
		}
		p.Agents = append(p.Agents, pa)
		eff := effective[a.ID]
		if eff != nil {
			pa.FromAccount, pa.FromModel, pa.FromRuntime = eff.Account, eff.Model, eff.Runtime
		}
		switch {
		case req.Model != "":
			pa.ToModel = req.Model
		case eff != nil && offered[eff.Model]:
			pa.ToModel = eff.Model
		default:
			pa.ToModel = p.DefaultModel
		}
		if req.CallerID != "" && a.ID == req.CallerID {
			pa.skip("This is you: an agent cannot switch itself; another agent or a person has to do it.")
			continue
		}
		if eff != nil && eff.Account == acct.Name && eff.Model == pa.ToModel && (req.Preset == "" || eff.Preset == req.Preset) {
			pa.skip(fmt.Sprintf("Already on %s with %s.", acct.Name, eff.Model))
			continue
		}
		if pa.ToModel == "" {
			missingModel = append(missingModel, a.Name)
			continue
		}
		own, err := s.ownProfile(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		pa.spec = targetSpec(own, acct, pa.ToModel, req.Preset, eff)
		if _, err := s.resolve(ctx, a, pa.spec); err != nil {
			pa.skip("Its profile does not resolve on this account: " + strings.TrimPrefix(err.Error(), domain.ErrInvalidProfile.Error()+": "))
			continue
		}
		pa.Action, pa.Reason = s.action(a)
		pa.Warnings = s.warnings(ctx, a, eff, runtime, harness)
		if pa.Action == domain.RolloutActionSwitch && s.Sleep != nil && s.Sleep.Asleep(ctx, a) {
			pa.Warnings = append(pa.Warnings, "The agent is asleep: it is switched while asleep and stays asleep; it starts on the new account at its next wake (not verified).")
		}
	}
	if len(missingModel) > 0 {
		return nil, invalid("account %s has no default model and does not offer the model of %s; choose a model",
			acct.Name, strings.Join(missingModel, ", "))
	}

	accounts, err := s.Store.ListProviderAccounts(ctx)
	if err != nil {
		return nil, err
	}
	if sw, up, _ := p.Counts(); len(accounts) > 1 && sw+up > 0 {
		p.AllOnOneAccount = !leavesFallback(p, everyone, effective)
	}
	for _, a := range p.Agents {
		if a.Action != domain.RolloutActionSkip && a.helper() {
			p.FallbackCandidates = append(p.FallbackCandidates, a.AgentID)
		}
	}
	// Switch helper agents last: a broken account then shows on others first.
	sort.SliceStable(p.Agents, func(i, j int) bool {
		hi, hj := p.Agents[i].helper(), p.Agents[j].helper()
		return !hi && hj
	})
	for i, a := range p.Agents {
		a.Position = i
	}
	return p, nil
}

func (a *PlanAgent) skip(reason string) {
	a.Action, a.Status, a.Reason = domain.RolloutActionSkip, domain.RolloutAgentSkipped, reason
}

// selectAgents returns the selected agents ordered by name.
func (s *Service) selectAgents(ctx context.Context, req Request) (domain.RolloutScope, []*domain.Agent, error) {
	n := 0
	if req.All {
		n++
	}
	if req.TeamID != "" {
		n++
	}
	if len(req.AgentIDs) > 0 {
		n++
	}
	if n != 1 {
		return "", nil, invalid("choose the agents with exactly one of agents, team_id and all")
	}
	var scope domain.RolloutScope
	var agents []*domain.Agent
	var err error
	switch {
	case req.All:
		scope = domain.RolloutScopeAll
		agents, err = s.Store.ListAgents(ctx, "")
	case req.TeamID != "":
		scope = domain.RolloutScopeTeam
		var t *domain.Team
		t, err = s.Store.GetTeam(ctx, req.TeamID)
		if errors.Is(err, domain.ErrNotFound) {
			t, err = s.Store.LookupTeamByName(ctx, req.TeamID)
		}
		if err == nil {
			agents, err = s.Store.ListAgents(ctx, t.ID)
		}
	default:
		scope = domain.RolloutScopeAgents
		seen := map[string]bool{}
		for _, h := range req.AgentIDs {
			a, lerr := s.lookup(ctx, h)
			if lerr != nil {
				return "", nil, lerr
			}
			if !seen[a.ID] {
				seen[a.ID] = true
				agents = append(agents, a)
			}
		}
	}
	if err != nil {
		return "", nil, err
	}
	excluded := map[string]bool{}
	for _, h := range req.Exclude {
		a, err := s.lookup(ctx, h)
		if err != nil {
			return "", nil, err
		}
		excluded[a.ID] = true
	}
	agents = slices.DeleteFunc(agents, func(a *domain.Agent) bool { return excluded[a.ID] })
	if len(agents) == 0 {
		return "", nil, invalid("no agents selected")
	}
	sort.SliceStable(agents, func(i, j int) bool { return agents[i].Name < agents[j].Name })
	return scope, agents, nil
}

func (s *Service) lookup(ctx context.Context, handle string) (*domain.Agent, error) {
	a, err := s.Store.GetAgent(ctx, handle)
	if errors.Is(err, domain.ErrNotFound) {
		a, err = s.Store.LookupAgentByName(ctx, handle)
	}
	if errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("%w: agent %q", domain.ErrNotFound, handle)
	}
	return a, err
}

// ownProfile returns the agent's own profile spec, nil when it has none.
func (s *Service) ownProfile(ctx context.Context, agentID string) (*domain.ProfileSpec, error) {
	p, err := s.Store.GetAgentProfile(ctx, agentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p.ProfileSpec, nil
}

// resolve checks that spec resolves for the agent, as a profile save would.
func (s *Service) resolve(ctx context.Context, a *domain.Agent, spec *domain.ProfileSpec) (*domain.ResolvedProfile, error) {
	if err := domain.ValidateProfileSpec(spec); err != nil {
		return nil, err
	}
	r, err := s.Profiles.ComputeSpec(ctx, a, spec)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, invalid("no account and model resolve")
	}
	if err := domain.ValidateOwnSettings(r.AccountKind, spec.Settings); err != nil {
		return nil, err
	}
	return r, nil
}

// targetSpec is the agent's own profile moved to acct and model. An explicit
// preset is dropped when the account changes, and settings the account's
// kind does not support are dropped.
func targetSpec(own *domain.ProfileSpec, acct *domain.ProviderAccount, model, preset string, eff *domain.ResolvedProfile) *domain.ProfileSpec {
	spec := &domain.ProfileSpec{}
	if own != nil {
		spec.Preset = own.Preset
		spec.Settings = maps.Clone(own.Settings)
		spec.Routing = own.Routing.Clone()
	}
	if preset != "" {
		spec.Preset = preset
	} else if eff == nil || eff.Account != acct.Name || eff.Model != model {
		spec.Preset = ""
	}
	spec.Account, spec.Model = acct.Name, model
	if d, ok := domain.KnownAccountKinds[acct.Kind]; ok && spec.Settings != nil {
		spec.Settings = d.SupportedSettings(spec.Settings)
	}
	if len(spec.Settings) == 0 {
		spec.Settings = nil
	}
	return spec
}

// action decides how the agent gets its new profile.
// pendingReason is the plan text of an agent that waits for its next turn.
const pendingReason = "No VM of its own: the profile is updated and the agent applies it at its next turn; the rollout goes on and its applied-profile report verifies it (pending until then)."

// pends reports whether a, when its profile is only updated, waits as pending
// for an applied-profile report: it is switched on and has no VM of its own,
// and Hive has Nexus.
func (s *Service) pends(a *domain.Agent) bool {
	return a.Switch.Enabled && s.Replace != nil && a.NexusVMID == ""
}

func (s *Service) action(a *domain.Agent) (domain.RolloutAction, string) {
	switch {
	case !a.Switch.Enabled:
		return domain.RolloutActionUpdate, "Switched off: the profile is updated and applies when the agent is switched on."
	case s.Replace == nil:
		return domain.RolloutActionUpdate, "Hive cannot restart agents (no Nexus): the profile is updated and applies at the next start (not verified)."
	case a.NexusVMID == "":
		return domain.RolloutActionUpdate, pendingReason
	}
	return domain.RolloutActionSwitch, ""
}

// warnings are the preview notes for one agent.
func (s *Service) warnings(ctx context.Context, a *domain.Agent, eff *domain.ResolvedProfile, runtime, harness string) []string {
	var out []string
	from := ""
	if eff != nil {
		from = eff.Runtime
	}
	if from != "" && from != runtime {
		w := fmt.Sprintf("The runtime changes from %s to %s: the image comes from the runtime image list (not yet tried live).", from, runtime)
		if images := s.images(ctx); images != nil && images[strings.ToLower(runtime)] == nil {
			w = fmt.Sprintf("The runtime changes from %s to %s, but no image is listed for %s.", from, runtime, runtime)
		}
		out = append(out, w)
	}
	if harness != "" && (eff == nil || eff.Harness != harness) && a.ToolSet != "" {
		if t, err := s.Store.GetToolSet(ctx, a.ToolSet); err == nil && !toolSetHas(t, harness) {
			out = append(out, fmt.Sprintf("Its tool set %s does not list %s; the agent's image may lack it.", a.ToolSet, harness))
		}
	}
	return out
}

func toolSetHas(t *domain.ToolSet, name string) bool {
	for _, p := range t.Packages {
		if strings.EqualFold(p.Name, name) {
			return true
		}
	}
	for _, b := range t.Binaries {
		if strings.EqualFold(b.Name, name) {
			return true
		}
	}
	return false
}

// offeredModels are the models of acct Hive knows: discovered ones, exact
// models of curated presets for its provider, and the models agents run on it.
func (s *Service) offeredModels(ctx context.Context, acct *domain.ProviderAccount, provider string, effective map[string]*domain.ResolvedProfile) (map[string]bool, error) {
	offered := map[string]bool{}
	models, err := s.Store.ListDiscoveredModels(ctx, acct.Name)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		offered[m.ModelID] = true
	}
	presets, err := s.Store.ListModelPresets(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range presets {
		if !domain.MatchPromptPattern(p.ProviderPattern, provider) {
			continue
		}
		for _, alt := range strings.Split(p.ModelPattern, "|") {
			if alt = strings.TrimSpace(alt); alt != "" && !strings.ContainsAny(alt, "*?[") {
				offered[alt] = true
			}
		}
	}
	for _, r := range effective {
		if r.Account == acct.Name {
			offered[r.Model] = true
		}
	}
	return offered, nil
}

// defaultModel is the model most agents run on the account (ties: the first
// by name), else its only known model, else empty.
func defaultModel(account string, offered map[string]bool, effective map[string]*domain.ResolvedProfile) string {
	uses := map[string]int{}
	for _, r := range effective {
		if r.Account == account {
			uses[r.Model]++
		}
	}
	best := ""
	for m, n := range uses {
		if n > uses[best] || (n == uses[best] && m < best) {
			best = m
		}
	}
	if best != "" {
		return best
	}
	if len(offered) == 1 {
		for m := range offered {
			return m
		}
	}
	return ""
}

// leavesFallback reports whether an agent that is switched on stays on
// another account than the plan's.
func leavesFallback(p *Plan, everyone []*domain.Agent, effective map[string]*domain.ResolvedProfile) bool {
	moving := map[string]bool{}
	for _, a := range p.Agents {
		if a.Action != domain.RolloutActionSkip {
			moving[a.AgentID] = true
		}
	}
	for _, a := range everyone {
		if moving[a.ID] || !a.Switch.Enabled {
			continue
		}
		if r := effective[a.ID]; r != nil && r.Account != p.Account {
			return true
		}
	}
	return false
}

// helper reports whether the agent is a helper or infrastructure agent, one
// that is needed to repair a broken account: its ID, name or team says so.
func (a *PlanAgent) helper() bool {
	for _, s := range []string{a.AgentID, a.AgentName, a.TeamID, a.TeamName} {
		s = strings.ToLower(s)
		if strings.Contains(s, "infrastructure") || strings.Contains(s, "helper") {
			return true
		}
	}
	return false
}

// images returns the images of each runtime, or nil when none are known.
func (s *Service) images(ctx context.Context) map[string]map[string]string {
	if s.Images == nil {
		return nil
	}
	return s.Images(ctx)
}
