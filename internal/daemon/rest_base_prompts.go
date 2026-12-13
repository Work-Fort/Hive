// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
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
		Priority: b.Priority, Enabled: b.Enabled, Content: b.Content,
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

// registerBasePromptRoutes exposes CRUD for base_prompts profiles. They are
// global (not team-scoped) prompt material, so they reuse the role
// capabilities: role:read to view and role:write to change.
func registerBasePromptRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Base Prompts"}

	huma.Register(api, huma.Operation{
		OperationID: "list-base-prompts",
		Method:      http.MethodGet,
		Path:        "/v1/base-prompts",
		Summary:     "List base prompt profiles",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*BasePromptListOutput, error) {
		if err := authz.AuthorizeRESTReadRole(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		all, err := store.ListBasePrompts(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]basePromptResponse, len(all))
		for i, b := range all {
			resp[i] = basePromptToResponse(b)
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
		if err := authz.AuthorizeREST(ctx, "role:write", ""); err != nil {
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
		if err := authz.AuthorizeRESTReadRole(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		b, err := store.GetBasePrompt(ctx, input.ID)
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
		if err := authz.AuthorizeREST(ctx, "role:write", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		b, err := store.GetBasePrompt(ctx, input.ID)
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
		if err := authz.AuthorizeREST(ctx, "role:write", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.DeleteBasePrompt(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, nil
	})
}
