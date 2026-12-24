// SPDX-License-Identifier: Apache-2.0
package rollout

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/charmbracelet/log"
)

// ErrAutoSwitchRefused is returned when an agent has not got the auto switch
// setting on, or does not list the account (and model) asked for.
var ErrAutoSwitchRefused = errors.New("auto switch refused")

// AutoSwitchTarget is one account of an agent's auto switch list and whether
// a switch to it can work now.
type AutoSwitchTarget struct {
	Account string
	// Model is the listed model, empty when the list names none.
	Model  string
	Usable bool
	// Reason is a note for people: when Usable is false it says why; when
	// true it may say something about the account (such as the agent
	// already being on it with that model).
	Reason string
}

// AutoSwitchAgent is an agent with the auto switch setting on.
type AutoSwitchAgent struct {
	Agent *domain.Agent
	// Account and Model are the agent's effective ones ("" when none resolve).
	Account       string
	Model         string
	RolloutActive bool
	// OffList is set when Account is not in the agent's own list: it was
	// moved outside the list by hand, and a switch would move it back.
	OffList bool
	Targets []AutoSwitchTarget
}

// autoSwitchWorkers bounds how many agents AutoSwitchAgents works out at once,
// and how many profiles it computes at once. It is above the number of agents
// that have auto switch on in a usual fleet, so their Nexus round trips run in
// one wave and not in several.
const autoSwitchWorkers = 32

// CredentialsBatch is implemented by Credentials that can check several
// profiles of one agent with one read of its VM (see
// replace.Service.PreflightCredentials).
type CredentialsBatch interface {
	PreflightCredentials(ctx context.Context, agent *domain.Agent, profs []*domain.ResolvedProfile) []error
}

// AutoSwitchAgents lists the agents with the setting on, each with the usable
// state of every listed account. Usable means the profile on that account
// resolves and the credential is mounted in the agent's VM or Hive can attach
// it (the credential preflight of a rollout). Agents are worked out
// concurrently; each agent's VM is read once, not once per account.
func (s *Service) AutoSwitchAgents(ctx context.Context) ([]*AutoSwitchAgent, error) {
	start := time.Now()
	everyone, err := s.Store.ListAgents(ctx, "")
	if err != nil {
		return nil, err
	}
	// The own and the effective profile of every agent, worked out
	// concurrently: offeredModels and defaultModel read the models every agent
	// runs, so the effective profiles of all agents are needed, and each takes
	// a few store reads.
	owns := make([]*domain.ProfileSpec, len(everyone))
	effs := make([]*domain.ResolvedProfile, len(everyone))
	ownErrs := make([]error, len(everyone))
	forEach(len(everyone), autoSwitchWorkers, func(i int) {
		a := everyone[i]
		if owns[i], ownErrs[i] = s.ownProfile(ctx, a.ID); ownErrs[i] != nil {
			return
		}
		if r, err := s.Profiles.Compute(ctx, a); err == nil && r != nil {
			effs[i] = r
		}
	})
	var on []*domain.Agent
	own := map[string]*domain.ProfileSpec{}
	effective := map[string]*domain.ResolvedProfile{}
	for i, a := range everyone {
		if ownErrs[i] != nil {
			return nil, ownErrs[i]
		}
		if effs[i] != nil {
			effective[a.ID] = effs[i]
		}
		if owns[i] != nil && owns[i].Routing.AutoSwitch.On() {
			on = append(on, a)
			own[a.ID] = owns[i]
		}
	}
	profilesTook := time.Since(start)
	if len(on) == 0 {
		return []*AutoSwitchAgent{}, nil
	}
	inRollout := map[string]bool{}
	if r, err := s.Store.GetActiveAccountRollout(ctx); err == nil {
		for _, ra := range r.Agents {
			if !ra.Status.Settled() {
				inRollout[ra.AgentID] = true
			}
		}
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	// Accounts first, in list order: a store error here fails the list, as
	// it did before; nothing after it can.
	accounts := map[string]*domain.ProviderAccount{}
	offered := map[string]map[string]bool{}
	for _, a := range on {
		for _, e := range own[a.ID].Routing.AutoSwitch.Accounts {
			if _, ok := accounts[e.Account]; ok {
				continue
			}
			acct, err := s.Store.GetProviderAccount(ctx, e.Account)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return nil, err
			}
			accounts[e.Account] = acct // nil when unknown
			if acct != nil {
				_, _, provider := acct.Effective()
				if offered[e.Account], err = s.offeredModels(ctx, acct, provider, effective); err != nil {
					return nil, err
				}
			}
		}
	}
	defaults := map[string]string{}
	for name, acct := range accounts {
		if acct != nil {
			defaults[name] = defaultModel(acct.Name, offered[name], effective)
		}
	}
	accountsTook := time.Since(start) - profilesTook
	out := make([]*AutoSwitchAgent, len(on))
	forEach(len(on), autoSwitchWorkers, func(i int) {
		a := on[i]
		res := &AutoSwitchAgent{Agent: a, RolloutActive: inRollout[a.ID]}
		eff := effective[a.ID]
		if eff != nil {
			res.Account, res.Model = eff.Account, eff.Model
		}
		res.OffList = own[a.ID].Routing.AutoSwitch.OffList(res.Account)
		res.Targets = s.autoSwitchTargets(ctx, a, own[a.ID], eff, accounts, offered, defaults)
		out[i] = res
	})
	log.Debug("auto switch agents: listed", "agents", len(everyone), "auto_switch", len(on),
		"profiles", profilesTook, "accounts", accountsTook, "targets", time.Since(start)-profilesTook-accountsTook, "total", time.Since(start))
	return out, nil
}

// forEach calls do(0) … do(n-1) with at most workers calls at once, and
// returns when all have returned.
func forEach(n, workers int, do func(i int)) {
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			do(i)
		}()
	}
	wg.Wait()
}

// autoSwitchTargets works out every listed account of one agent. The read
// maps are shared between goroutines and must not be written.
func (s *Service) autoSwitchTargets(ctx context.Context, a *domain.Agent, own *domain.ProfileSpec, eff *domain.ResolvedProfile,
	accounts map[string]*domain.ProviderAccount, offered map[string]map[string]bool, defaults map[string]string) []AutoSwitchTarget {
	list := own.Routing.AutoSwitch.Accounts
	targets := make([]AutoSwitchTarget, len(list))
	// Profiles still to be preflighted, and the target each belongs to.
	var profs []*domain.ResolvedProfile
	var at []int
	for i, e := range list {
		t := AutoSwitchTarget{Account: e.Account, Model: e.Model}
		acct := accounts[e.Account]
		if acct == nil {
			t.Reason = fmt.Sprintf("unknown account %q", e.Account)
			targets[i] = t
			continue
		}
		var prof *domain.ResolvedProfile
		t.Usable, t.Reason, prof = s.autoSwitchUsable(ctx, a, own, acct, e.Model, eff, offered[e.Account], defaults[e.Account])
		if prof != nil {
			profs = append(profs, prof)
			at = append(at, i)
		}
		targets[i] = t
	}
	if len(profs) == 0 {
		return targets
	}
	var errs []error
	if b, ok := s.Credentials.(CredentialsBatch); ok {
		errs = b.PreflightCredentials(ctx, a, profs)
	} else {
		errs = make([]error, len(profs))
		for j, prof := range profs {
			errs[j] = s.Credentials.PreflightCredential(ctx, a, prof)
		}
	}
	for j, i := range at {
		if j < len(errs) && errs[j] != nil {
			targets[i].Usable, targets[i].Reason = false, errs[j].Error()
		}
	}
	return targets
}

// autoSwitchUsable says whether the agent could be switched to acct now, but
// for the credential preflight: when that is still to be done it returns the
// profile to check (the target is then usable if the check passes).
func (s *Service) autoSwitchUsable(ctx context.Context, a *domain.Agent, own *domain.ProfileSpec, acct *domain.ProviderAccount, model string, eff *domain.ResolvedProfile, offered map[string]bool, def string) (bool, string, *domain.ResolvedProfile) {
	switch {
	case model != "":
	case eff != nil && offered[eff.Model]:
		model = eff.Model
	default:
		model = def
	}
	if model == "" {
		return false, fmt.Sprintf("account %s has no default model and does not offer the model of the agent; list a model", acct.Name), nil
	}
	spec := targetSpec(own, acct, model, "", eff)
	prof, err := s.resolve(ctx, a, spec)
	if err != nil {
		return false, "the profile does not resolve on this account: " + strings.TrimPrefix(err.Error(), domain.ErrInvalidProfile.Error()+": "), nil
	}
	if eff != nil && eff.Account == acct.Name && eff.Model == model {
		return true, fmt.Sprintf("already on %s with %s", acct.Name, model), nil
	}
	if s.Credentials != nil && a.Switch.Enabled && a.NexusVMID != "" {
		return true, "", prof
	}
	return true, "", nil
}

// AutoSwitchRequest asks to move agents to one account.
type AutoSwitchRequest struct {
	Account string
	Model   string
	Agents  []string
	Actor   string
	// CallerID is the agent ID of the caller, empty for people.
	CallerID string
	// Authorize is called for the team of every agent before anything else.
	Authorize func(teamID string) error
}

// CreateAutoSwitch starts ONE account rollout, scope agents, for agents that
// have the setting on and list the account (and model). It returns
// ErrAutoSwitchRefused (wrapped) otherwise, domain.ErrRolloutActive while
// another rollout is active.
func (s *Service) CreateAutoSwitch(ctx context.Context, req AutoSwitchRequest) (*domain.AccountRollout, error) {
	if req.Account == "" {
		return nil, invalid("account is required")
	}
	if len(req.Agents) == 0 {
		return nil, invalid("agents is required")
	}
	agents := make([]*domain.Agent, 0, len(req.Agents))
	for _, h := range req.Agents {
		a, err := s.lookup(ctx, h)
		if err != nil {
			return nil, err
		}
		agents = append(agents, a)
	}
	if req.Authorize != nil {
		seen := map[string]bool{}
		for _, a := range agents {
			if !seen[a.TeamID] {
				seen[a.TeamID] = true
				if err := req.Authorize(a.TeamID); err != nil {
					return nil, err
				}
			}
		}
	}
	if _, err := s.Store.GetActiveAccountRollout(ctx); err == nil {
		return nil, domain.ErrRolloutActive
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	for _, a := range agents {
		own, err := s.ownProfile(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		switch as := ownAutoSwitch(own); {
		case !as.On():
			return nil, fmt.Errorf("%w: agent %s has not got auto switch on", ErrAutoSwitchRefused, a.Name)
		case !as.Lists(req.Account, req.Model):
			what := "account " + req.Account
			if req.Model != "" {
				what += " with model " + req.Model
			}
			return nil, fmt.Errorf("%w: agent %s does not list %s", ErrAutoSwitchRefused, a.Name, what)
		}
	}
	model := req.Model
	if model == "" {
		// No model asked for: the model every agent lists for the account,
		// when they all list the same one.
		for i, a := range agents {
			own, _ := s.ownProfile(ctx, a.ID)
			m := ""
			for _, e := range ownAutoSwitch(own).Accounts {
				if e.Account == req.Account {
					m = e.Model
				}
			}
			if i == 0 {
				model = m
			} else if m != model {
				model = ""
				break
			}
		}
	}
	// No confirmation of the all-on-one-account danger: the agents opted in to
	// these accounts, and the caller (Flow) cannot confirm. Without this, moving
	// every agent off an account that has run out would be refused.
	_, r, err := s.Create(ctx, Request{
		AgentIDs: req.Agents, Account: req.Account, Model: model,
		CallerID: req.CallerID, Actor: req.Actor, Auto: true, Confirm: true,
	})
	return r, err
}

func ownAutoSwitch(own *domain.ProfileSpec) *domain.AutoSwitch {
	if own == nil {
		return nil
	}
	return own.Routing.AutoSwitch
}
