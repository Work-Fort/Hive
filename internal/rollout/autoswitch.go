// SPDX-License-Identifier: Apache-2.0
package rollout

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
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
	Reason string
}

// AutoSwitchAgent is an agent with the auto switch setting on.
type AutoSwitchAgent struct {
	Agent *domain.Agent
	// Account and Model are the agent's effective ones ("" when none resolve).
	Account       string
	Model         string
	RolloutActive bool
	Targets       []AutoSwitchTarget
}

// AutoSwitchAgents lists the agents with the setting on, each with the usable
// state of every listed account. Usable means the profile on that account
// resolves and the credential is mounted in the agent's VM or Hive can attach
// it (the credential preflight of a rollout).
func (s *Service) AutoSwitchAgents(ctx context.Context) ([]*AutoSwitchAgent, error) {
	everyone, err := s.Store.ListAgents(ctx, "")
	if err != nil {
		return nil, err
	}
	var on []*domain.Agent
	owns := map[string]*domain.ProfileSpec{}
	for _, a := range everyone {
		own, err := s.ownProfile(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		if own != nil && own.Routing.AutoSwitch.On() {
			on = append(on, a)
			owns[a.ID] = own
		}
	}
	if len(on) == 0 {
		return []*AutoSwitchAgent{}, nil
	}
	effective := map[string]*domain.ResolvedProfile{}
	for _, a := range everyone {
		if r, err := s.Profiles.Compute(ctx, a); err == nil && r != nil {
			effective[a.ID] = r
		}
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
	accounts := map[string]*domain.ProviderAccount{}
	offered := map[string]map[string]bool{}
	out := make([]*AutoSwitchAgent, 0, len(on))
	for _, a := range on {
		eff := effective[a.ID]
		res := &AutoSwitchAgent{Agent: a, RolloutActive: inRollout[a.ID]}
		if eff != nil {
			res.Account, res.Model = eff.Account, eff.Model
		}
		for _, e := range owns[a.ID].Routing.AutoSwitch.Accounts {
			t := AutoSwitchTarget{Account: e.Account, Model: e.Model}
			acct, ok := accounts[e.Account]
			if !ok {
				acct, err = s.Store.GetProviderAccount(ctx, e.Account)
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
			if acct == nil {
				t.Reason = fmt.Sprintf("unknown account %q", e.Account)
				res.Targets = append(res.Targets, t)
				continue
			}
			t.Usable, t.Reason = s.autoSwitchUsable(ctx, a, owns[a.ID], acct, e.Model, eff, offered[e.Account],
				defaultModel(acct.Name, offered[e.Account], effective))
			res.Targets = append(res.Targets, t)
		}
		out = append(out, res)
	}
	return out, nil
}

// autoSwitchUsable says whether the agent could be switched to acct now.
func (s *Service) autoSwitchUsable(ctx context.Context, a *domain.Agent, own *domain.ProfileSpec, acct *domain.ProviderAccount, model string, eff *domain.ResolvedProfile, offered map[string]bool, def string) (bool, string) {
	switch {
	case model != "":
	case eff != nil && offered[eff.Model]:
		model = eff.Model
	default:
		model = def
	}
	if model == "" {
		return false, fmt.Sprintf("account %s has no default model and does not offer the model of the agent; list a model", acct.Name)
	}
	spec := targetSpec(own, acct, model, "", eff)
	prof, err := s.resolve(ctx, a, spec)
	if err != nil {
		return false, "the profile does not resolve on this account: " + strings.TrimPrefix(err.Error(), domain.ErrInvalidProfile.Error()+": ")
	}
	if eff != nil && eff.Account == acct.Name && eff.Model == model {
		return true, fmt.Sprintf("already on %s with %s", acct.Name, model)
	}
	if s.Credentials != nil && a.Switch.Enabled && a.NexusVMID != "" {
		if err := s.Credentials.PreflightCredential(ctx, a, prof); err != nil {
			return false, err.Error()
		}
	}
	return true, ""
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
