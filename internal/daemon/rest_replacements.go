// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

const defaultLockTTLSeconds = 600

// replacementResponse never includes the previous environment.
type replacementResponse struct {
	ID             string          `json:"id"`
	AgentID        string          `json:"agent_id"`
	NexusVMID      string          `json:"nexus_vm_id"`
	TargetRevision int64           `json:"target_revision" doc:"Profile revision the restarted agent must report (0 = no profile)"`
	State          string          `json:"state" enum:"pending,draining,stopping,updating,starting,verifying,applied,rolling_back,failed"`
	PrevImage      string          `json:"prev_image,omitempty"`
	TargetImage    string          `json:"target_image,omitempty" doc:"Absent when the image does not change"`
	Error          string          `json:"error,omitempty" doc:"Why it failed or is being rolled back"`
	HoldCheck      string          `json:"hold_check,omitempty" enum:"held,nexus_held,paused,unavailable" doc:"Set when a hold ended it without changing the agent further: held (Flow), nexus_held (Nexus), paused (the agent, its team or the Fort is paused) or unavailable (the Flow hold lookup failed)"`
	HoldID         string          `json:"hold_id,omitempty" doc:"The hold's ID, when known"`
	Resize         *resizeResponse `json:"resize,omitempty" doc:"Set when the replacement resized the stopped VM to the agent's wake spec, or tried to"`
	Actor          string          `json:"actor,omitempty" doc:"Who requested it"`
	Source         string          `json:"source" doc:"profile (apply_immediately), manual, tool_set (a new image was reported) or recovery (automatic recovery to the verified state)"`
	DrainStartedAt *time.Time      `json:"drain_started_at,omitempty"`
	DrainedAt      *time.Time      `json:"drained_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type replacementLockResponse struct {
	AgentID   string    `json:"agent_id"`
	Holder    string    `json:"holder"`
	Reason    string    `json:"reason,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type ReplacementOutput struct {
	Body replacementResponse
}

type SwitchAgentInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body struct {
		Enabled bool `json:"enabled" doc:"true brings the agent back, false takes it offline"`
		Now     bool `json:"now,omitempty" doc:"With enabled false: stop at once instead of waiting for the current turn. Also speeds up a switch-off in progress"`
	}
}

type ListReplacementsInput struct {
	ID    string `path:"id" doc:"Agent ID"`
	Limit int    `query:"limit" default:"20" minimum:"1" maximum:"100" doc:"Newest entries to return"`
}

type ReplacementListOutput struct {
	Body struct {
		Available     bool                     `json:"available" doc:"Hive can replace this agent: Nexus is configured and the agent has a nexus_vm_id"`
		Lock          *replacementLockResponse `json:"lock,omitempty" doc:"Current replacement lock"`
		Replacements  []replacementResponse    `json:"replacements" doc:"Newest first"`
		VerifiedState *verifiedStateResponse   `json:"verified_state,omitempty" doc:"Last state the agent was verified to run in; automatic recovery returns it there"`
	}
}

type AcquireReplacementLockInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body struct {
		Holder     string `json:"holder,omitempty" maxLength:"128" doc:"Tells apart several runs of one caller; the lock holder is <caller> or <caller>/<holder>"`
		Reason     string `json:"reason,omitempty" maxLength:"256" doc:"Shown to others who want the lock"`
		TTLSeconds int    `json:"ttl_seconds,omitempty" minimum:"30" maximum:"7200" doc:"Lease duration (default 600); renew before it ends"`
	}
}

type ReleaseReplacementLockInput struct {
	ID     string `path:"id" doc:"Agent ID"`
	Holder string `query:"holder" maxLength:"128" doc:"The holder sent when acquiring"`
	Force  bool   `query:"force" doc:"Release whoever holds it (agent:manage only)"`
}

type ReplacementLockOutput struct {
	Body replacementLockResponse
}

// lockedError is a 409 problem that also says who holds the lock.
type lockedError struct {
	huma.ErrorModel
	Holder    string    `json:"holder"`
	ExpiresAt time.Time `json:"expires_at"`
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func replacementToResponse(r *domain.AgentReplacement) replacementResponse {
	return replacementResponse{
		ID: r.ID, AgentID: r.AgentID, NexusVMID: r.NexusVMID, TargetRevision: r.TargetRevision, State: string(r.State),
		PrevImage: r.PrevImage, TargetImage: r.TargetImage, Error: r.Error, HoldCheck: r.HoldCheck, HoldID: r.HoldID, Resize: resizeToResponse(r.Resize), Actor: r.Actor, Source: r.Source,
		DrainStartedAt: timePtr(r.DrainStartedAt), DrainedAt: timePtr(r.DrainedAt), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

// vmSizeResponse is a VM's size; 0 is no limit.
type vmSizeResponse struct {
	Cores     int `json:"cores" doc:"CPU core limit (0 = no limit)"`
	MemoryGiB int `json:"memory_gib" doc:"Memory limit in GiB (0 = no limit)"`
}

// resizeResponse is a resize of a stopped VM to its wake spec's size.
type resizeResponse struct {
	From         vmSizeResponse `json:"from" doc:"The VM's size before"`
	To           vmSizeResponse `json:"to" doc:"The wake spec's size"`
	ResizeFailed string         `json:"resize_failed,omitempty" doc:"Set when Nexus refused the resize (quota, policy limit, VM not stopped), with its reason: the VM started at its old size"`
}

func resizeToResponse(rz *domain.VMResize) *resizeResponse {
	if rz == nil {
		return nil
	}
	return &resizeResponse{
		From:         vmSizeResponse{Cores: rz.From.Cores, MemoryGiB: rz.From.MemoryGiB},
		To:           vmSizeResponse{Cores: rz.To.Cores, MemoryGiB: rz.To.MemoryGiB},
		ResizeFailed: rz.Failed,
	}
}

func lockToResponse(l *domain.ReplacementLock) replacementLockResponse {
	return replacementLockResponse(*l)
}

// replaceErr maps the errors of replace.Service.
func replaceErr(err error) error {
	switch {
	case errors.Is(err, replace.ErrDisabled):
		return huma.Error503ServiceUnavailable(err.Error())
	case errors.Is(err, replace.ErrNoVM), errors.Is(err, replace.ErrSwitchRefused), errors.Is(err, replace.ErrRecoveryCheck):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, replace.ErrNexusUnavailable):
		return huma.Error503ServiceUnavailable(err.Error())
	case errors.Is(err, replace.ErrSwitchedOff):
		return huma.Error409Conflict(err.Error())
	}
	return mapDomainErr(err)
}

func auditLock(ctx context.Context, action, agentID, holder string, extra ...any) {
	log.Info("audit", append([]any{
		"actor", callerName(ctx), "action", action, "agent_id", agentID, "holder", holder,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano),
	}, extra...)...)
}

// registerReplacementRoutes exposes agent replacements, the agent switch and the
// replacement lock that Hive shares with rollout tools. Changes need the same
// rights as changing the agent's profile with apply_immediately.
func registerReplacementRoutes(api huma.API, store domain.Store, svc, wake *replace.Service, profiles *ProfileService, authz *AuthzService) {
	tags := []string{"Replacements"}

	// target loads the agent and authorizes the caller to replace it.
	target := func(ctx context.Context, id string) (*domain.Agent, error) {
		agent, err := store.GetAgent(ctx, id)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authorizeAnyTeam(ctx, store, authz, "agent:manage", "agent:configure"); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		return agent, mapDomainErr(authorizeConfigureAgent(ctx, store, authz, agent))
	}
	// holderName prefixes the caller, so nobody can pose as another holder.
	holderName := func(ctx context.Context, label string) string {
		name := callerName(ctx)
		if name == "" {
			name = "anonymous"
		}
		if label != "" {
			name += "/" + label
		}
		return name
	}

	huma.Register(api, huma.Operation{
		OperationID:   "replace-agent",
		Method:        http.MethodPost,
		Path:          "/v1/agents/{id}/replace",
		Summary:       "Replace an agent gracefully",
		Description:   "Queues a drain, stop, in-place update, start and verification of the agent's Nexus VM. The current turn is finished first. An already pending replacement is returned unchanged. Follow it at /v1/agents/{id}/replacements.",
		DefaultStatus: http.StatusAccepted,
		Tags:          tags,
	}, func(ctx context.Context, input *IDPathInput) (*ReplacementOutput, error) {
		agent, err := target(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		r, err := svc.Request(ctx, agent, callerName(ctx), domain.ReplacementSourceManual)
		if err != nil {
			return nil, replaceErr(err)
		}
		return &ReplacementOutput{Body: replacementToResponse(r)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "switch-agent",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/switch",
		Summary:     "Switch an agent on or off",
		Description: "Off stops the agent's Nexus VM, by default after its current turn however long that takes, and keeps it stopped. Nothing is deleted. " +
			"On applies what changed meanwhile and starts it. Returns the agent at once; follow Switch.step. Repeating a request is harmless, and retries an agent that failed to start.",
		DefaultStatus: http.StatusAccepted,
		Tags:          tags,
	}, func(ctx context.Context, input *SwitchAgentInput) (*AgentOutput, error) {
		agent, err := target(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		if input.Body.Enabled && input.Body.Now {
			return nil, huma.Error422UnprocessableEntity("now applies only to enabled=false")
		}
		agent, err = svc.SetSwitch(ctx, agent, input.Body.Enabled, input.Body.Now, callerName(ctx))
		if err != nil {
			return nil, replaceErr(err)
		}
		return &AgentOutput{Body: agentToResponse(agent)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-agent-replacements",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/replacements",
		Summary:     "List an agent's replacements",
		Tags:        tags,
	}, func(ctx context.Context, input *ListReplacementsInput) (*ReplacementListOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authorizeAnyTeam(ctx, store, authz, "agent:manage", "agent:configure", "agent:read"); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, "agent:manage", "agent:configure", "agent:read"); err != nil {
			return nil, mapDomainErr(err)
		}
		list, err := store.ListAgentReplacements(ctx, agent.ID, input.Limit)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &ReplacementListOutput{}
		out.Body.Available = svc != nil && agent.NexusVMID != ""
		out.Body.Replacements = make([]replacementResponse, len(list))
		for i, r := range list {
			out.Body.Replacements[i] = replacementToResponse(r)
		}
		lock, err := store.GetReplacementLock(ctx, agent.ID)
		if err == nil {
			l := lockToResponse(lock)
			out.Body.Lock = &l
		} else if !errors.Is(err, domain.ErrNotFound) {
			return nil, mapDomainErr(err)
		}
		vs, err := store.GetAgentVerifiedState(ctx, agent.ID)
		if err == nil {
			v := verifiedStateToResponse(vs)
			out.Body.VerifiedState = &v
		} else if !errors.Is(err, domain.ErrNotFound) {
			return nil, mapDomainErr(err)
		}
		return out, nil
	})

	registerRecoveryRoutes(api, store, svc, profiles, authz, target)
	if wake == nil {
		wake = svc
	}
	registerWakeRoutes(api, store, wake, authz)

	huma.Register(api, huma.Operation{
		OperationID: "acquire-agent-replacement-lock",
		Method:      http.MethodPost,
		Path:        "/v1/agents/{id}/replacement-lock",
		Summary:     "Acquire or renew an agent's replacement lock",
		Description: "Whoever drains, stops or updates the agent's VM must hold this expiring lock. The same holder renews it by calling again. Returns 409 with holder and expires_at while someone else holds it.",
		Tags:        tags,
	}, func(ctx context.Context, input *AcquireReplacementLockInput) (*ReplacementLockOutput, error) {
		agent, err := target(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		ttl := input.Body.TTLSeconds
		if ttl == 0 {
			ttl = defaultLockTTLSeconds
		}
		lock, err := store.AcquireReplacementLock(ctx, agent.ID, holderName(ctx, input.Body.Holder), input.Body.Reason, time.Duration(ttl)*time.Second)
		if errors.Is(err, domain.ErrReplacementLocked) && lock != nil {
			return nil, &lockedError{
				ErrorModel: huma.ErrorModel{Status: http.StatusConflict, Title: http.StatusText(http.StatusConflict), Detail: err.Error()},
				Holder:     lock.Holder, ExpiresAt: lock.ExpiresAt,
			}
		}
		if err != nil {
			return nil, mapDomainErr(err)
		}
		auditLock(ctx, "agent.replacement_lock.acquire", agent.ID, lock.Holder, "reason", lock.Reason, "expires_at", lock.ExpiresAt.Format(time.RFC3339))
		return &ReplacementLockOutput{Body: lockToResponse(lock)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "release-agent-replacement-lock",
		Method:        http.MethodDelete,
		Path:          "/v1/agents/{id}/replacement-lock",
		Summary:       "Release an agent's replacement lock",
		Description:   "Succeeds when there is no lock and returns 409 when someone else holds it. With force, agent:manage holders can release any lock.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *ReleaseReplacementLockInput) (*struct{}, error) {
		agent, err := target(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		if input.Force {
			if err := authz.AuthorizeREST(ctx, "agent:manage", agent.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		holder := holderName(ctx, input.Holder)
		if err := store.ReleaseReplacementLock(ctx, agent.ID, holder, input.Force); err != nil {
			return nil, mapDomainErr(err)
		}
		auditLock(ctx, "agent.replacement_lock.release", agent.ID, holder, "force", input.Force)
		return nil, nil
	})
}

// ReplaceOnRestart returns a ProfileService hook that replaces agents with a
// registered VM when a profile change asks for a restart. A change of the
// agent's own profile is rolled back together with the VM. An agent that is
// switched off gets the change when it is switched on.
func ReplaceOnRestart(store domain.Store, svc *replace.Service) RestartHook {
	return func(ctx context.Context, agentID string, prev PrevProfile) error {
		agent, err := store.GetAgent(ctx, agentID)
		if err != nil {
			return err
		}
		if prev.Saved {
			_, err = svc.RequestWithPrevProfile(ctx, agent, callerName(ctx), domain.ReplacementSourceProfile, prev.Spec)
		} else {
			_, err = svc.Request(ctx, agent, callerName(ctx), domain.ReplacementSourceProfile)
		}
		if errors.Is(err, replace.ErrNoVM) || errors.Is(err, replace.ErrDisabled) || errors.Is(err, replace.ErrSwitchedOff) {
			return nil
		}
		return err
	}
}

// RestartThroughFlow returns a ProfileService hook that restarts agents
// through Flow's local agent runtime when a profile change asks for it.
func RestartThroughFlow(svc *replace.Service) FlowRestartHook {
	return func(ctx context.Context, agentID string) (string, error) {
		res, err := svc.RestartThroughFlow(ctx, agentID, callerName(ctx))
		if err != nil {
			return "", err
		}
		switch res.Outcome {
		case replace.RestartHeld:
			return HeldNote(res.Hold), nil
		case replace.RestartUnconfirmed:
			return fmt.Sprintf("the restart of agent %s could not be confirmed: Flow stopped it without reporting was_running, so Hive did not start it again; "+
				"wake the agent if it should run, and update Flow", res.AgentName), nil
		}
		return "", nil
	}
}

// CredentialSourceFromInventory classifies the credential_ref of an unknown
// account kind by the credential inventory: a ref reported by exactly one
// source belongs to it; otherwise the source stays unknown ("").
func CredentialSourceFromInventory(store domain.Store) replace.CredentialSourceFunc {
	return func(ctx context.Context, _, ref string) (string, error) {
		found := ""
		for _, source := range []string{domain.CredentialSourceAuthShare, domain.CredentialSourceSecret} {
			entries, err := store.ListCredentialInventory(ctx, source)
			if err != nil {
				return "", err
			}
			for _, e := range entries {
				if e.Ref != ref {
					continue
				}
				if found != "" {
					return "", nil
				}
				found = source
				break
			}
		}
		return found, nil
	}
}
