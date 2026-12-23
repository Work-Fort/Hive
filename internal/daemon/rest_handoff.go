// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// handoffBody reads a workfort.hive.v1 PutHandoffRequest.
type handoffBody struct {
	protoBody[hivev1.PutHandoffRequest, *hivev1.PutHandoffRequest]
	// Content is the trimmed content, set by normalize.
	Content string `json:"-"`
}

func (handoffBody) Schema(huma.Registry) *huma.Schema {
	s := requireProps(protoSchema(&hivev1.PutHandoffRequest{}), "content")
	s.Properties["content"].Description = "Markdown handoff; trimmed, must not be empty, at most 32768 bytes"
	return s
}

// normalize trims the content and checks it.
func (b *handoffBody) normalize(prefix *huma.PathBuffer) []error {
	b.Content = strings.TrimSpace(b.Message().GetContent())
	var msg string
	switch {
	case b.Content == "":
		msg = "content must not be empty"
	case len(b.Content) > domain.MaxHandoffBytes:
		msg = fmt.Sprintf("content is %d bytes, the maximum is %d", len(b.Content), domain.MaxHandoffBytes)
	case strings.ContainsRune(b.Content, 0):
		msg = "content must not contain NUL characters"
	default:
		return nil
	}
	return []error{&huma.ErrorDetail{Location: prefix.With("body.content"), Message: msg}}
}

type PutMyHandoffInput struct {
	Body handoffBody
}

// Resolve normalizes and validates the content before the handler runs.
func (i *PutMyHandoffInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.normalize(prefix)
}

type PutAgentHandoffInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body handoffBody
}

// Resolve normalizes and validates the content before the handler runs.
func (i *PutAgentHandoffInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.normalize(prefix)
}

type handoffResponse struct {
	AgentID   string    `json:"agent_id" doc:"Agent ID"`
	Content   string    `json:"content" doc:"Markdown handoff"`
	UpdatedAt time.Time `json:"updated_at" doc:"When the handoff was saved"`
}

type HandoffOutput struct {
	Body handoffResponse
}

// registerHandoffRoutes exposes the single-slot agent handoff. It follows the
// authorization rules of /v1/agents/{id}/memory: memory:read to view and
// memory:write to change, on the target agent's team. Reading never clears the
// handoff; the runtime deletes it once the agent has resumed.
func registerHandoffRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Handoff"}

	// authorize resolves agentID and checks capability on its team.
	authorize := func(ctx context.Context, agentID, capability string) error {
		agent, err := store.GetAgent(ctx, agentID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, capability, ""); authErr != nil {
					return mapDomainErr(authErr)
				}
			}
			return mapDomainErr(err)
		}
		return mapDomainErr(authz.AuthorizeREST(ctx, capability, agent.TeamID))
	}
	callerID := func(ctx context.Context) (string, error) {
		id, ok := hiveauth.IdentityFromContext(ctx)
		if !ok || id.CanonicalName() == "" {
			return "", huma.Error401Unauthorized("no authenticated identity")
		}
		if id.AgentID() == "" {
			return "", huma.Error404NotFound("the caller is a person, not an agent")
		}
		return id.AgentID(), nil
	}

	put := func(ctx context.Context, agentID, content string) (*HandoffOutput, error) {
		if err := authorize(ctx, agentID, "memory:write"); err != nil {
			return nil, err
		}
		h, err := store.PutAgentHandoff(ctx, agentID, content)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &HandoffOutput{Body: handoffResponse(*h)}, nil
	}
	get := func(ctx context.Context, agentID string) (*HandoffOutput, error) {
		if err := authorize(ctx, agentID, "memory:read"); err != nil {
			return nil, err
		}
		h, err := store.GetAgentHandoff(ctx, agentID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &HandoffOutput{Body: handoffResponse(*h)}, nil
	}
	del := func(ctx context.Context, agentID string) (*struct{}, error) {
		if err := authorize(ctx, agentID, "memory:write"); err != nil {
			return nil, err
		}
		return nil, mapDomainErr(store.DeleteAgentHandoff(ctx, agentID))
	}

	huma.Register(api, huma.Operation{
		OperationID: "put-my-handoff",
		Method:      http.MethodPut,
		Path:        "/v1/agents/me/handoff",
		Summary:     "Save the caller's handoff",
		Description: "Creates or replaces the single handoff the caller leaves for its next session.",
		Tags:        tags,
	}, func(ctx context.Context, input *PutMyHandoffInput) (*HandoffOutput, error) {
		id, err := callerID(ctx)
		if err != nil {
			return nil, err
		}
		return put(ctx, id, input.Body.Content)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-agent-handoff",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/handoff",
		Summary:     "Save an agent's handoff",
		Tags:        tags,
	}, func(ctx context.Context, input *PutAgentHandoffInput) (*HandoffOutput, error) {
		return put(ctx, input.ID, input.Body.Content)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-my-handoff",
		Method:      http.MethodGet,
		Path:        "/v1/agents/me/handoff",
		Summary:     "Get the caller's handoff",
		Description: "Returns 404 when there is none. Reading does not clear it.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*HandoffOutput, error) {
		id, err := callerID(ctx)
		if err != nil {
			return nil, err
		}
		return get(ctx, id)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-handoff",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/handoff",
		Summary:     "Get an agent's handoff",
		Description: "Returns 404 when there is none. Reading does not clear it.",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*HandoffOutput, error) {
		return get(ctx, input.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-my-handoff",
		Method:        http.MethodDelete,
		Path:          "/v1/agents/me/handoff",
		Summary:       "Clear the caller's handoff",
		Description:   "Succeeds when there is none.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		id, err := callerID(ctx)
		if err != nil {
			return nil, err
		}
		return del(ctx, id)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-agent-handoff",
		Method:        http.MethodDelete,
		Path:          "/v1/agents/{id}/handoff",
		Summary:       "Clear an agent's handoff",
		Description:   "Succeeds when there is none.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		return del(ctx, input.ID)
	})
}
