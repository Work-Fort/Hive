// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"
	"unicode"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

const maxImageRefLen = 512

// verifiedProfileResponse is the keyless own profile of a verified state.
type verifiedProfileResponse struct {
	Account string `json:"account,omitempty"`
	Preset  string `json:"preset,omitempty"`
	Model   string `json:"model,omitempty"`
}

// verifiedStateResponse never includes secrets or VM environment values.
type verifiedStateResponse struct {
	AgentID          string `json:"agent_id"`
	VerifiedImage    string `json:"verified_image" doc:"VM image the agent was last verified to run"`
	LastManagedImage string `json:"last_managed_image" doc:"Last image Hive placed on the VM or accepted as verified. A VM on another image was changed from outside, and recovery leaves its image alone"`
	// VerifiedProfile is nil when the agent had no own profile.
	VerifiedProfile         *verifiedProfileResponse `json:"verified_profile,omitempty" doc:"The agent's own profile then; absent when it had none"`
	VerifiedProfileSaved    bool                     `json:"verified_profile_saved" doc:"Whether the own profile was recorded; recovery restores it only then"`
	VerifiedProfileRevision int64                    `json:"verified_profile_revision"`
	VerifiedProfileHash     string                   `json:"verified_profile_hash,omitempty"`
	VerifiedAt              time.Time                `json:"verified_at"`
	VerifiedActor           string                   `json:"verified_actor,omitempty"`
	VerifiedSource          string                   `json:"verified_source" doc:"replacement, switch_on, recovery, external or another label sent with PUT"`
	LastRecoveryKey         string                   `json:"last_recovery_key,omitempty" doc:"Image and profile the last recovery was queued for; each change is recovered from at most once"`
	LastRecoveryAt          *time.Time               `json:"last_recovery_at,omitempty"`
	LastRecoveryReplacement string                   `json:"last_recovery_replacement_id,omitempty"`
	UpdatedAt               time.Time                `json:"updated_at"`
}

func verifiedStateToResponse(st *domain.AgentVerifiedState) verifiedStateResponse {
	out := verifiedStateResponse{
		AgentID: st.AgentID, VerifiedImage: st.VerifiedImage, LastManagedImage: st.LastManagedImage,
		VerifiedProfileSaved: st.VerifiedProfileSaved, VerifiedProfileRevision: st.VerifiedProfileRevision,
		VerifiedProfileHash: st.VerifiedProfileHash, VerifiedAt: st.VerifiedAt, VerifiedActor: st.VerifiedActor,
		VerifiedSource: st.VerifiedSource, LastRecoveryKey: st.LastRecoveryKey, LastRecoveryAt: timePtr(st.LastRecoveryAt),
		LastRecoveryReplacement: st.LastRecoveryReplacementID, UpdatedAt: st.UpdatedAt,
	}
	if p := st.VerifiedProfile; p != nil {
		out.VerifiedProfile = &verifiedProfileResponse{Account: p.Account, Preset: p.Preset, Model: p.Model}
	}
	return out
}

type VerifiedStateOutput struct {
	Body verifiedStateResponse
}

type PutVerifiedStateInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body struct {
		Image  string `json:"image,omitempty" maxLength:"512" doc:"Image the agent was verified to run; omitted: the image Nexus reports for its VM"`
		Source string `json:"source,omitempty" maxLength:"64" pattern:"^[a-z0-9][a-z0-9_.-]*$" doc:"Label of who verified it (default external)"`
	}
}

type recoveryResponse struct {
	Action                    string               `json:"action" enum:"queued,skipped,noop"`
	Reason                    string               `json:"reason,omitempty" doc:"Why nothing was queued: disabled, locked, replacement_in_progress, no_verified_state, not_gave_up, ineligible_reason, unmanaged_image, already_on_verified_state, already_attempted or image_missing"`
	LockHolder                string               `json:"lock_holder,omitempty"`
	UnhealthyReason           string               `json:"unhealthy_reason,omitempty" doc:"What the agent's Adjutant reported"`
	LastRecoveryReplacementID string               `json:"last_recovery_replacement_id,omitempty"`
	RevertImage               bool                 `json:"revert_image,omitempty"`
	RevertProfile             bool                 `json:"revert_profile,omitempty"`
	TargetImage               string               `json:"target_image,omitempty"`
	Replacement               *replacementResponse `json:"replacement,omitempty" doc:"The queued recovery, or the open replacement that made it skip"`
}

type RecoveryOutput struct {
	Status int
	Body   recoveryResponse
}

// validImageRef checks an image reference sent by a caller.
func validImageRef(ref string) bool {
	if ref == "" || len(ref) > maxImageRefLen {
		return false
	}
	for _, r := range ref {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// registerRecoveryRoutes exposes automatic recovery and the verified state it
// returns an agent to.
func registerRecoveryRoutes(api huma.API, store domain.Store, svc *replace.Service, profiles *ProfileService, authz *AuthzService,
	target func(ctx context.Context, id string) (*domain.Agent, error)) {
	tags := []string{"Replacements"}

	huma.Register(api, huma.Operation{
		OperationID: "recover-agent",
		Method:      http.MethodPost,
		Path:        "/v1/agents/{id}/recover",
		Summary:     "Recover a broken agent to its last verified image and profile",
		Description: "For monitors that see an agent fail to start. Hive asks Nexus and the agent itself and queues a recovery only when Nexus gave up restarting the VM (health.gave_up) " +
			"and Adjutant reports unhealthy_reason start_failed; never for sign_in, provider_limit, prompt_failed or starting. The recovery returns the VM image and the agent's own profile " +
			"to the last verified state, never rolls back, and runs at most once per change of image and profile. Returns 202 when queued, otherwise 200 with the reason.",
		Tags: tags,
	}, func(ctx context.Context, input *IDPathInput) (*RecoveryOutput, error) {
		agent, err := target(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		res, err := svc.Recover(ctx, agent, callerName(ctx))
		if err != nil {
			return nil, replaceErr(err)
		}
		out := &RecoveryOutput{Status: http.StatusOK, Body: recoveryResponse{
			Action: res.Action, Reason: res.Reason, LockHolder: res.LockHolder, UnhealthyReason: res.UnhealthyReason,
			LastRecoveryReplacementID: res.LastRecoveryReplacementID, RevertImage: res.RevertImage,
			RevertProfile: res.RevertProfile, TargetImage: res.TargetImage,
		}}
		if res.Replacement != nil {
			r := replacementToResponse(res.Replacement)
			out.Body.Replacement = &r
		}
		if res.Action == replace.RecoveryQueued {
			out.Status = http.StatusAccepted
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-agent-verified-state",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/verified-state",
		Summary:     "Record that an agent runs fine on an image",
		Description: "For rollout tools that change an agent's image themselves: after verifying the agent, they report the image here, together with the agent's current own profile, " +
			"as the state automatic recovery returns it to. Without this, recovery leaves an image changed from outside alone. Needs the same rights as the replacement lock.",
		Tags: tags,
	}, func(ctx context.Context, input *PutVerifiedStateInput) (*VerifiedStateOutput, error) {
		agent, err := target(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		image := input.Body.Image
		if image == "" {
			if svc == nil || agent.NexusVMID == "" {
				return nil, huma.Error422UnprocessableEntity("image is required: Hive cannot read the agent's VM image without Nexus and a nexus_vm_id")
			}
			if image, err = svc.CurrentImage(ctx, agent); err != nil {
				return nil, replaceErr(err)
			}
		}
		if !validImageRef(image) {
			return nil, huma.Error422UnprocessableEntity("image must be a non-empty reference of at most 512 characters without whitespace or control characters")
		}
		source := input.Body.Source
		if source == "" {
			source = domain.VerifiedSourceExternal
		}
		own, err := profiles.ownProfile(ctx, agent.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		prof, err := profiles.Resolve(ctx, agent)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		st := replace.SnapshotVerifiedState(agent.ID, image, own, prof, source, callerName(ctx))
		if err := store.UpsertAgentVerifiedState(ctx, st); err != nil {
			return nil, mapDomainErr(err)
		}
		got, err := store.GetAgentVerifiedState(ctx, agent.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		log.Info("audit", "actor", callerName(ctx), "action", "agent.verified_state.put", "agent_id", agent.ID,
			"image", image, "source", source, "profile_revision", got.VerifiedProfileRevision,
			"timestamp", time.Now().UTC().Format(time.RFC3339Nano))
		return &VerifiedStateOutput{Body: verifiedStateToResponse(got)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-verified-state",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/verified-state",
		Summary:     "Get the last state an agent was verified to run in",
		Description: "Returns 404 while none was recorded.",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*VerifiedStateOutput, error) {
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
		st, err := store.GetAgentVerifiedState(ctx, agent.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &VerifiedStateOutput{Body: verifiedStateToResponse(st)}, nil
	})
}
