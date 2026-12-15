// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

const defaultBasePromptPriority = 100

func basePromptToResponse(b *domain.BasePrompt) basePromptResponse {
	return basePromptResponse{
		ID: b.ID, Name: b.Name,
		ProviderPattern: b.ProviderPattern, RuntimePattern: b.RuntimePattern, ModelPattern: b.ModelPattern,
		Priority: b.Priority, Enabled: b.Enabled, Content: b.Content, TeamID: b.TeamID,
		CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt,
	}
}

func validateBasePromptPatterns(b *domain.BasePrompt) error {
	for field, p := range map[string]string{
		"provider_pattern": b.ProviderPattern,
		"runtime_pattern":  b.RuntimePattern,
		"model_pattern":    b.ModelPattern,
	} {
		if err := domain.ValidatePromptPattern(p); err != nil {
			return huma.Error422UnprocessableEntity(fmt.Sprintf("invalid %s %q: %v", field, p, err))
		}
	}
	return nil
}

// authorizeBasePromptWrite allows global role:write holders and, for a prompt
// of a team, team:manage holders on that team.
func authorizeBasePromptWrite(ctx context.Context, authz *AuthzService, teamID string) error {
	err := authz.AuthorizeREST(ctx, "role:write", "")
	if teamID != "" && errors.Is(err, domain.ErrPermissionDenied) {
		return authz.AuthorizeREST(ctx, "team:manage", teamID)
	}
	return err
}

// authorizeBasePromptRead allows role:read holders and, for prompts of a team,
// team:manage holders on that team.
func authorizeBasePromptRead(ctx context.Context, authz *AuthzService, teamID string) error {
	err := authz.AuthorizeRESTReadRole(ctx)
	if teamID != "" && errors.Is(err, domain.ErrPermissionDenied) {
		return authz.AuthorizeREST(ctx, "team:manage", teamID)
	}
	return err
}

// validateBasePromptTeam keeps the shutdown handoff prompt system-level: it is
// delivered to every agent, whatever its team.
func validateBasePromptTeam(b *domain.BasePrompt) error {
	if b.TeamID != "" && b.ID == domain.ShutdownHandoffPromptID {
		return huma.Error422UnprocessableEntity("the shutdown handoff prompt cannot belong to a team")
	}
	return nil
}

// registerBasePromptRoutes exposes CRUD for base_prompts profiles. System-level
// ones reuse the global role capabilities (role:read to view, role:write to
// change); team-scoped ones can also be managed with team:manage on the team.
func registerBasePromptRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Base Prompts"}

	// authorized returns prompt id if check passes for its team. Callers
	// without global access cannot tell a missing prompt from a denied one.
	authorized := func(ctx context.Context, id string, check func(context.Context, *AuthzService, string) error) (*domain.BasePrompt, error) {
		b, err := store.GetBasePrompt(ctx, id)
		if err != nil {
			if authErr := check(ctx, authz, ""); authErr != nil {
				return nil, authErr
			}
			return nil, err
		}
		if err := check(ctx, authz, b.TeamID); err != nil {
			return nil, err
		}
		return b, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "list-base-prompts",
		Method:      http.MethodGet,
		Path:        "/v1/base-prompts",
		Summary:     "List base prompt profiles",
		Tags:        tags,
	}, func(ctx context.Context, input *ListBasePromptsInput) (*BasePromptListOutput, error) {
		if err := authorizeBasePromptRead(ctx, authz, input.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		all, err := store.ListBasePrompts(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := []basePromptResponse{}
		for _, b := range all {
			if input.TeamID == "" || b.TeamID == input.TeamID {
				resp = append(resp, basePromptToResponse(b))
			}
		}
		return &BasePromptListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-base-prompt",
		Method:        http.MethodPost,
		Path:          "/v1/base-prompts",
		Summary:       "Create a base prompt profile",
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *CreateBasePromptInput) (*BasePromptOutput, error) {
		if err := authorizeBasePromptWrite(ctx, authz, input.Body.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		b := &domain.BasePrompt{
			ID:              NewID("bp"),
			Name:            input.Body.Name,
			ProviderPattern: input.Body.ProviderPattern,
			RuntimePattern:  input.Body.RuntimePattern,
			ModelPattern:    input.Body.ModelPattern,
			Priority:        defaultBasePromptPriority,
			Enabled:         true,
			Content:         input.Body.Content,
			TeamID:          input.Body.TeamID,
		}
		if input.Body.Priority != nil {
			b.Priority = *input.Body.Priority
		}
		if input.Body.Enabled != nil {
			b.Enabled = *input.Body.Enabled
		}
		if err := validateBasePromptPatterns(b); err != nil {
			return nil, err
		}
		if err := store.CreateBasePrompt(ctx, b); err != nil {
			return nil, mapDomainErr(err)
		}
		created, err := store.GetBasePrompt(ctx, b.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &BasePromptOutput{Body: basePromptToResponse(created)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-base-prompt",
		Method:      http.MethodGet,
		Path:        "/v1/base-prompts/{id}",
		Summary:     "Get a base prompt profile",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*BasePromptOutput, error) {
		b, err := authorized(ctx, input.ID, authorizeBasePromptRead)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &BasePromptOutput{Body: basePromptToResponse(b)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-base-prompt",
		Method:      http.MethodPatch,
		Path:        "/v1/base-prompts/{id}",
		Summary:     "Update a base prompt profile",
		Description: "Partially updates a profile; omitted fields are unchanged. Set enabled=false to disable a profile without deleting it.",
		Tags:        tags,
	}, func(ctx context.Context, input *UpdateBasePromptInput) (*BasePromptOutput, error) {
		b, err := authorized(ctx, input.ID, authorizeBasePromptWrite)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		in := input.Body
		if in.Name != nil {
			b.Name = *in.Name
		}
		if in.ProviderPattern != nil {
			b.ProviderPattern = *in.ProviderPattern
		}
		if in.RuntimePattern != nil {
			b.RuntimePattern = *in.RuntimePattern
		}
		if in.ModelPattern != nil {
			b.ModelPattern = *in.ModelPattern
		}
		if in.Priority != nil {
			b.Priority = *in.Priority
		}
		if in.Enabled != nil {
			b.Enabled = *in.Enabled
		}
		if in.Content != nil {
			b.Content = *in.Content
		}
		if in.TeamID != nil && *in.TeamID != b.TeamID {
			if err := authorizeBasePromptWrite(ctx, authz, *in.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
			b.TeamID = *in.TeamID
			if err := validateBasePromptTeam(b); err != nil {
				return nil, err
			}
		}
		if err := validateBasePromptPatterns(b); err != nil {
			return nil, err
		}
		if err := store.UpdateBasePrompt(ctx, b); err != nil {
			return nil, mapDomainErr(err)
		}
		updated, err := store.GetBasePrompt(ctx, b.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &BasePromptOutput{Body: basePromptToResponse(updated)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-base-prompt",
		Method:        http.MethodDelete,
		Path:          "/v1/base-prompts/{id}",
		Summary:       "Delete a base prompt profile",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		if _, err := authorized(ctx, input.ID, authorizeBasePromptWrite); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.DeleteBasePrompt(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, nil
	})
}
