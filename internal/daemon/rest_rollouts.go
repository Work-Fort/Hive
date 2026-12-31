// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/Work-Fort/Hive/internal/rollout"
)

type createRolloutBody struct {
	Agents  []string `json:"agents,omitempty" maxItems:"1000" doc:"Agent IDs or names to switch"`
	TeamID  string   `json:"team_id,omitempty" doc:"Switch every agent of this team"`
	All     bool     `json:"all,omitempty" doc:"Switch every agent"`
	Exclude []string `json:"exclude,omitempty" maxItems:"1000" doc:"Agent IDs or names to leave out, e.g. to keep one on its account as a fallback"`
	Account string   `json:"account" minLength:"1" doc:"Provider account to switch to"`
	Model   string   `json:"model,omitempty" doc:"Model for every agent. Default: each agent keeps its model when the account offers it, else gets the account's default model"`
	Preset  string   `json:"preset,omitempty" doc:"Explicit preset for every agent. Default: auto-match"`
	DryRun  bool     `json:"dry_run,omitempty" doc:"Only preview what would happen"`
	Confirm bool     `json:"confirm_all_agents,omitempty" doc:"Start although no agent would be left on another account (see the preview's danger)"`
}

type autoSwitchTargetResponse struct {
	Account string `json:"account"`
	Model   string `json:"model" doc:"The model listed for the account; empty when none is listed"`
	Usable  bool   `json:"usable" doc:"Whether a switch to this account can work now (the profile resolves and its credential is mounted or Hive can attach it)"`
	Reason  string `json:"reason,omitempty" doc:"A note for people: when usable is false, why; when true, it may say something about the account (such as the agent already being on it)"`
}

type autoSwitchAgentResponse struct {
	ID        string                     `json:"id" doc:"Agent ID"`
	Name      string                     `json:"name"`
	Account   string                     `json:"account" doc:"Current account (effective profile)"`
	Model     string                     `json:"model" doc:"Current model (effective profile)"`
	Switching bool                       `json:"switching" doc:"An unfinished account rollout includes this agent"`
	OffList   bool                       `json:"off_list" doc:"The current account is not in the agent's own auto switch list (it was moved outside the list by hand): treat it as staying where it is and do not switch it"`
	Accounts  []autoSwitchTargetResponse `json:"accounts" doc:"The agent's auto switch list, best first"`
}

type AutoSwitchAgentsOutput struct {
	Body struct {
		Agents []autoSwitchAgentResponse `json:"agents" doc:"Every agent with auto switch enabled that the caller may switch"`
	}
}

// StartAutoSwitchInput reads a workfort.hive.v1 StartAutoSwitchRequest.
type StartAutoSwitchInput struct {
	Body startAutoSwitchBody
}

type startAutoSwitchBody struct {
	protoBody[hivev1.StartAutoSwitchRequest, *hivev1.StartAutoSwitchRequest]
}

func (startAutoSwitchBody) Schema(huma.Registry) *huma.Schema {
	s := requireProps(protoSchema(&hivev1.StartAutoSwitchRequest{}), "account", "agents")
	lo, hi := 1, 1000
	s.Properties["agents"].MinItems, s.Properties["agents"].MaxItems = &lo, &hi
	s.Properties["account"].Description = "Account to switch to; every agent must list it"
	s.Properties["model"].Description = "Model; when given, every agent must list the account with this model. Default: the model the agents list for the account (if they agree), else each agent keeps its model when the account offers it"
	s.Properties["agents"].Description = "Agent IDs or names"
	return s
}

type StartAutoSwitchOutput struct {
	Status int
	Body   struct {
		ID string `json:"id" doc:"Rollout ID; status: GET /v1/account-rollouts/{id}"`
	}
}

type CreateRolloutInput struct {
	Body createRolloutBody
}

type rolloutPreviewAgent struct {
	AgentID     string   `json:"agent_id"`
	AgentName   string   `json:"agent_name"`
	TeamID      string   `json:"team_id,omitempty"`
	TeamName    string   `json:"team_name,omitempty"`
	Action      string   `json:"action" enum:"switch,update,skip" doc:"switch: save the profile and restart the agent; update: save the profile only; skip: leave unchanged"`
	Reason      string   `json:"reason,omitempty" doc:"Why the agent is skipped or only updated"`
	FromAccount string   `json:"from_account,omitempty"`
	FromModel   string   `json:"from_model,omitempty"`
	ToModel     string   `json:"to_model,omitempty"`
	FromRuntime string   `json:"from_runtime,omitempty"`
	ToRuntime   string   `json:"to_runtime,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

type rolloutPreviewResponse struct {
	Account      string                `json:"account"`
	AccountKind  string                `json:"account_kind"`
	Runtime      string                `json:"runtime"`
	Harness      string                `json:"harness"`
	Model        string                `json:"model,omitempty" doc:"The model asked for"`
	Preset       string                `json:"preset,omitempty"`
	DefaultModel string                `json:"default_model,omitempty" doc:"Given to agents whose model the account does not offer"`
	Agents       []rolloutPreviewAgent `json:"agents" doc:"In the order they are switched"`
	Switch       int                   `json:"switch" doc:"Agents that are restarted"`
	Update       int                   `json:"update" doc:"Agents whose profile is only saved"`
	Skip         int                   `json:"skip"`
	Warnings     []string              `json:"warnings,omitempty"`
	// Danger is set when no agent would be left on another account.
	Danger               string   `json:"danger,omitempty" doc:"Set when no agent would be left on another account; starting then needs confirm_all_agents"`
	RequiresConfirmation bool     `json:"requires_confirmation"`
	FallbackCandidates   []string `json:"fallback_candidates,omitempty" doc:"Helper or infrastructure agents of the rollout to keep on their account (add them to exclude)"`
}

type rolloutAgentResponse struct {
	AgentID       string     `json:"agent_id"`
	AgentName     string     `json:"agent_name"`
	TeamID        string     `json:"team_id,omitempty"`
	Action        string     `json:"action" enum:"switch,update,skip"`
	Status        string     `json:"status" enum:"waiting,draining,restarting,switched,updated,pending,failed,skipped,cancelled" doc:"draining: finishing its turn; pending: an agent without a VM of its own that applies the new profile at its next turn, verified by its applied-profile report (the rollout does not wait for it)"`
	Reason        string     `json:"reason,omitempty"`
	FromAccount   string     `json:"from_account,omitempty"`
	FromModel     string     `json:"from_model,omitempty"`
	ToModel       string     `json:"to_model,omitempty"`
	ReplacementID string     `json:"replacement_id,omitempty"`
	HoldCheck     string     `json:"hold_check,omitempty" enum:"held,nexus_held,paused,unavailable" doc:"Set when the agent was skipped because of a hold: held (Flow), nexus_held (Nexus), paused (the agent, its team or the Fort is paused) or unavailable (the Flow hold lookup failed); unlike failed, the rollout goes on"`
	HoldID        string     `json:"hold_id,omitempty" doc:"The hold's ID, when known"`
	ToRevision    int64      `json:"to_revision,omitempty" doc:"Profile revision a pending agent must report applied"`
	PendingSince  *time.Time `json:"pending_since,omitempty" doc:"When the agent began waiting for its next turn (set once it was pending)"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type rolloutResponse struct {
	ID         string                 `json:"id"`
	State      string                 `json:"state" enum:"running,paused,cancelling,done,cancelled,failed"`
	Account    string                 `json:"account"`
	Model      string                 `json:"model,omitempty"`
	Preset     string                 `json:"preset,omitempty"`
	Scope      string                 `json:"scope" enum:"all,team,agents,auto"`
	TeamID     string                 `json:"team_id,omitempty"`
	Actor      string                 `json:"actor,omitempty"`
	Message    string                 `json:"message,omitempty" doc:"Why it paused, failed or ended"`
	Confirmed  bool                   `json:"confirmed_all_agents,omitempty"`
	Switched   int                    `json:"switched" doc:"Agents on the new account so far"`
	Total      int                    `json:"total" doc:"Agents the rollout switches (skipped ones excluded)"`
	CreatedAt  time.Time              `json:"created_at"`
	UpdatedAt  time.Time              `json:"updated_at"`
	FinishedAt *time.Time             `json:"finished_at,omitempty"`
	Agents     []rolloutAgentResponse `json:"agents,omitempty"`
}

type CreateRolloutOutput struct {
	Status int
	Body   struct {
		Preview rolloutPreviewResponse `json:"preview"`
		Rollout *rolloutResponse       `json:"rollout,omitempty" doc:"Absent for a dry run"`
	}
}

type RolloutOutput struct {
	Body rolloutResponse
}

type RolloutListOutput struct {
	Body []rolloutResponse
}

type ListRolloutsInput struct {
	Limit int `query:"limit" default:"20" minimum:"1" maximum:"100"`
}

type RolloutIDInput struct {
	ID string `path:"id" doc:"Rollout ID, or active"`
}

type SkipRolloutAgentInput struct {
	ID    string `path:"id" doc:"Rollout ID, or active"`
	Agent string `path:"agent" doc:"Agent ID or name"`
}

func previewToResponse(p *rollout.Plan) rolloutPreviewResponse {
	sw, up, sk := p.Counts()
	out := rolloutPreviewResponse{
		Account: p.Account, AccountKind: p.AccountKind, Runtime: p.Runtime, Harness: p.Harness, Model: p.Model, Preset: p.Preset,
		DefaultModel: p.DefaultModel, Switch: sw, Update: up, Skip: sk, Warnings: p.Warnings,
		RequiresConfirmation: p.AllOnOneAccount, FallbackCandidates: p.FallbackCandidates,
		Agents: make([]rolloutPreviewAgent, len(p.Agents)),
	}
	if p.AllOnOneAccount {
		out.Danger = p.DangerMessage()
	}
	for i, a := range p.Agents {
		out.Agents[i] = rolloutPreviewAgent{
			AgentID: a.AgentID, AgentName: a.AgentName, TeamID: a.TeamID, TeamName: a.TeamName, Action: string(a.Action), Reason: a.Reason,
			FromAccount: a.FromAccount, FromModel: a.FromModel, ToModel: a.ToModel, FromRuntime: a.FromRuntime, ToRuntime: a.ToRuntime,
			Warnings: a.Warnings,
		}
	}
	return out
}

func rolloutToResponse(r *domain.AccountRollout) rolloutResponse {
	done, total := r.Counts()
	out := rolloutResponse{
		ID: r.ID, State: string(r.State), Account: r.Account, Model: r.Model, Preset: r.Preset, Scope: string(r.Scope), TeamID: r.TeamID,
		Actor: r.Actor, Message: r.Message, Confirmed: r.Confirmed, Switched: done, Total: total,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, FinishedAt: timePtr(r.FinishedAt),
	}
	if r.Auto {
		out.Scope = "auto"
	}
	for _, a := range r.Agents {
		out.Agents = append(out.Agents, rolloutAgentResponse{
			AgentID: a.AgentID, AgentName: a.AgentName, TeamID: a.TeamID, Action: string(a.Action), Status: string(a.Status), Reason: a.Reason,
			FromAccount: a.FromAccount, FromModel: a.FromModel, ToModel: a.ToModel, ReplacementID: a.ReplacementID, HoldCheck: a.HoldCheck, HoldID: a.HoldID, UpdatedAt: a.UpdatedAt,
			ToRevision: a.ToRevision, PendingSince: timePtr(a.PendingSince),
		})
	}
	return out
}

// registerRolloutRoutes exposes account rollouts. Starting, previewing and
// changing one needs agent:manage on the team of every agent it covers.
func registerRolloutRoutes(api huma.API, store domain.Store, svc *rollout.Service, authz *AuthzService) {
	tags := []string{"Account rollouts"}

	// manageAll checks agent:manage on the team of every agent of r.
	manageAll := func(ctx context.Context, r *domain.AccountRollout) error {
		seen := map[string]bool{}
		for _, a := range r.Agents {
			if !seen[a.TeamID] {
				seen[a.TeamID] = true
				if err := authz.AuthorizeREST(ctx, "agent:manage", a.TeamID); err != nil {
					return err
				}
			}
		}
		if len(seen) == 0 {
			return authz.AuthorizeREST(ctx, "agent:manage", "")
		}
		return nil
	}
	// activeErr names the active rollout in the conflict.
	activeErr := func(ctx context.Context) error {
		msg := "another account rollout is active; wait for it, or cancel it first"
		if r, err := store.GetActiveAccountRollout(ctx); err == nil {
			done, total := r.Counts()
			msg = fmt.Sprintf("account rollout %s (to %s, %s, %d of %d agents switched) is active; wait for it, or cancel it first (hive rollout cancel %s)",
				r.ID, r.Account, r.State, done, total, r.ID)
		}
		return huma.Error409Conflict(msg)
	}

	huma.Register(api, huma.Operation{
		OperationID: "create-account-rollout",
		Method:      http.MethodPost,
		Path:        "/v1/account-rollouts",
		Summary:     "Switch many agents to another account",
		Description: "Previews (dry_run) or starts a rollout that switches the chosen agents to an account one at a time: it saves each agent's profile, " +
			"restarts the agent after its current turn and waits until it runs on the new profile. At the first failure the agent gets its previous " +
			"profile back and the rollout pauses. Agents without a VM of their own or switched off only get the profile. Only one rollout may be " +
			"active (409). Needs agent:manage on the team of every chosen agent. Returns 201 with the rollout, 200 for a dry run.",
		Tags: tags,
	}, func(ctx context.Context, input *CreateRolloutInput) (*CreateRolloutOutput, error) {
		req := rollout.Request{
			AgentIDs: input.Body.Agents, TeamID: input.Body.TeamID, All: input.Body.All, Exclude: input.Body.Exclude,
			Account: input.Body.Account, Model: input.Body.Model, Preset: input.Body.Preset, Confirm: input.Body.Confirm,
			Actor: callerName(ctx),
			Authorize: func(teamID string) error {
				return authz.AuthorizeREST(ctx, "agent:manage", teamID)
			},
		}
		if caller := callerAgent(ctx, store); caller != nil {
			req.CallerID = caller.ID
		}
		out := &CreateRolloutOutput{Status: http.StatusOK}
		if input.Body.DryRun {
			p, err := svc.Plan(ctx, req)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			out.Body.Preview = previewToResponse(p)
			return out, nil
		}
		p, r, err := svc.Create(ctx, req)
		switch {
		case errors.Is(err, rollout.ErrConfirmationRequired):
			return nil, huma.Error422UnprocessableEntity(err.Error())
		case errors.Is(err, domain.ErrRolloutActive):
			return nil, activeErr(ctx)
		case err != nil:
			return nil, mapDomainErr(err)
		}
		out.Status = http.StatusCreated
		out.Body.Preview = previewToResponse(p)
		resp := rolloutToResponse(r)
		out.Body.Rollout = &resp
		return out, nil
	})

	// autoSwitchAuth is the permission of the auto switch calls: agent:auto-switch
	// (or agent:manage) on the team. Both calls then still only cover agents
	// that have the setting on.
	autoSwitchAuth := func(ctx context.Context, teamID string) error {
		return authz.AuthorizeRESTAny(ctx, teamID, "agent:auto-switch", "agent:manage")
	}

	autoSwitchAll := func(ctx context.Context, r *domain.AccountRollout) bool {
		seen := map[string]bool{}
		for _, a := range r.Agents {
			if !seen[a.TeamID] {
				seen[a.TeamID] = true
				if autoSwitchAuth(ctx, a.TeamID) != nil {
					return false
				}
			}
		}
		return true
	}

	huma.Register(api, huma.Operation{
		OperationID: "list-auto-switch-agents",
		Method:      http.MethodGet,
		Path:        "/v1/auto-switch/agents",
		Summary:     "List the agents that may be switched by themselves",
		Description: "Every agent with auto_switch.enabled in its profile: its list of accounts, its current account and model, whether an account rollout is running " +
			"for it, off_list when its current account is not in its own list (moved outside the list by hand: an auto switch should leave it where it is), and for each listed account whether a switch can work now (usable, reason; an unmounted credential_ref that Hive cannot attach shows as not usable). " +
			"Needs agent:auto-switch (or agent:manage); only agents of teams the caller holds it for are listed.",
		Tags: []string{"Auto switch"},
	}, func(ctx context.Context, _ *struct{}) (*AutoSwitchAgentsOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, "agent:auto-switch", "agent:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		list, err := svc.AutoSwitchAgents(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &AutoSwitchAgentsOutput{}
		out.Body.Agents = []autoSwitchAgentResponse{}
		for _, a := range list {
			if autoSwitchAuth(ctx, a.Agent.TeamID) != nil {
				continue
			}
			r := autoSwitchAgentResponse{
				ID: a.Agent.ID, Name: a.Agent.Name,
				Account: a.Account, Model: a.Model, Switching: a.RolloutActive, OffList: a.OffList, Accounts: []autoSwitchTargetResponse{},
			}
			for _, t := range a.Targets {
				r.Accounts = append(r.Accounts, autoSwitchTargetResponse{Account: t.Account, Model: t.Model, Usable: t.Usable, Reason: t.Reason})
			}
			out.Body.Agents = append(out.Body.Agents, r)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "start-auto-switch",
		Method:      http.MethodPost,
		Path:        "/v1/auto-switch",
		Summary:     "Switch agents with auto switch on to one of their listed accounts",
		Description: "Starts ONE account rollout (scope agents) with exactly the given agents: drain, replace the VM, verify, give the old profile back on failure. " +
			"409 when another rollout is active; 422 when an agent has not got auto switch on or does not list the account (and model). " +
			"Needs agent:auto-switch (or agent:manage) on the team of every agent. Returns 201 with {id}; follow it with GET /v1/account-rollouts/{id} (scope auto: it never pauses, a failed agent gets its old profile back and the rollout goes on and ends done; agent:auto-switch may read it, not pause, resume, skip or cancel it).",
		Tags:          []string{"Auto switch"},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, input *StartAutoSwitchInput) (*StartAutoSwitchOutput, error) {
		req := rollout.AutoSwitchRequest{
			Account: input.Body.Message().GetAccount(), Model: input.Body.Message().GetModel(), Agents: input.Body.Message().GetAgents(), Actor: callerName(ctx),
			Authorize: func(teamID string) error { return autoSwitchAuth(ctx, teamID) },
		}
		if caller := callerAgent(ctx, store); caller != nil {
			req.CallerID = caller.ID
		}
		r, err := svc.CreateAutoSwitch(ctx, req)
		switch {
		case errors.Is(err, rollout.ErrAutoSwitchRefused), errors.Is(err, rollout.ErrConfirmationRequired):
			return nil, huma.Error422UnprocessableEntity(err.Error())
		case errors.Is(err, domain.ErrRolloutActive):
			return nil, activeErr(ctx)
		case err != nil:
			return nil, mapDomainErr(err)
		}
		out := &StartAutoSwitchOutput{Status: http.StatusCreated}
		out.Body.ID = r.ID
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-account-rollouts",
		Method:      http.MethodGet,
		Path:        "/v1/account-rollouts",
		Summary:     "List account rollouts",
		Description: "Newest first, without their agents.",
		Tags:        tags,
	}, func(ctx context.Context, input *ListRolloutsInput) (*RolloutListOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, "agent:manage", "agent:read"); err != nil {
			return nil, mapDomainErr(err)
		}
		list, err := store.ListAccountRollouts(ctx, input.Limit)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &RolloutListOutput{Body: make([]rolloutResponse, len(list))}
		for i, r := range list {
			out.Body[i] = rolloutToResponse(r)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-account-rollout",
		Method:      http.MethodGet,
		Path:        "/v1/account-rollouts/{id}",
		Summary:     "Get an account rollout with the status of each agent",
		Description: "The ID active returns the running, paused or cancelling rollout (404 without one).",
		Tags:        tags,
	}, func(ctx context.Context, input *RolloutIDInput) (*RolloutOutput, error) {
		r, err := svc.Get(ctx, input.ID)
		if aerr := authorizeAnyTeam(ctx, store, authz, "agent:manage", "agent:read"); aerr != nil {
			// An auto rollout may also be read with agent:auto-switch on the
			// team of every agent (and nothing else about rollouts).
			if err != nil || !r.Auto || !autoSwitchAll(ctx, r) {
				return nil, mapDomainErr(aerr)
			}
		} else if err != nil {
			return nil, mapDomainErr(err)
		}
		return &RolloutOutput{Body: rolloutToResponse(r)}, nil
	})

	type op func(ctx context.Context, id, actor string) (*domain.AccountRollout, error)
	change := func(id, summary, description string, do op) {
		huma.Register(api, huma.Operation{
			OperationID: id + "-account-rollout",
			Method:      http.MethodPost,
			Path:        "/v1/account-rollouts/{id}/" + id,
			Summary:     summary,
			Description: description,
			Tags:        tags,
		}, func(ctx context.Context, input *RolloutIDInput) (*RolloutOutput, error) {
			r, err := svc.Get(ctx, input.ID)
			if err == nil {
				err = manageAll(ctx, r)
			}
			if err == nil {
				r, err = do(ctx, r.ID, callerName(ctx))
			}
			if err != nil {
				return nil, mapDomainErr(err)
			}
			return &RolloutOutput{Body: rolloutToResponse(r)}, nil
		})
	}
	change("pause", "Pause an account rollout", "No further agent is started; an agent that is switching finishes.", svc.Pause)
	change("resume", "Resume a paused account rollout", "Failed agents are tried again (skip them first to leave them).", svc.Resume)
	change("cancel", "Cancel an account rollout",
		"Agents that were switched stay switched; the rest are left unchanged and marked cancelled. An agent that is switching finishes first.", svc.Cancel)

	huma.Register(api, huma.Operation{
		OperationID: "skip-account-rollout-agent",
		Method:      http.MethodPost,
		Path:        "/v1/account-rollouts/{id}/skip/{agent}",
		Summary:     "Leave one agent of a rollout unchanged",
		Description: "Only a waiting or failed agent can be skipped. A paused rollout stays paused: resume it to go on.",
		Tags:        tags,
	}, func(ctx context.Context, input *SkipRolloutAgentInput) (*RolloutOutput, error) {
		r, err := svc.Get(ctx, input.ID)
		if err == nil {
			err = manageAll(ctx, r)
		}
		if err == nil {
			r, err = svc.Skip(ctx, r.ID, input.Agent, callerName(ctx))
		}
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &RolloutOutput{Body: rolloutToResponse(r)}, nil
	})
}

// NewRollouts builds the account rollout service. svc may be nil (no Nexus):
// agents then only get their profile.
func NewRollouts(store domain.Store, profiles *ProfileService, svc *replace.Service, holds rollout.Holds) *rollout.Service {
	cfg := rollout.Config{Store: store, Profiles: profiles, Holds: holds, NewID: func() string { return NewID("ro") }}
	if svc != nil {
		cfg.Replace = svc
		cfg.Credentials = svc
		cfg.Sleep = svc
		cfg.Images = svc.RuntimeImagesMap
	}
	return rollout.New(cfg)
}
