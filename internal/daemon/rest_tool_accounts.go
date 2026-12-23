// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

type toolAccountResponse struct {
	ID               string                      `json:"id" doc:"Stable tool account ID (tac_ + 16 hex); usage is recorded against it"`
	Tool             string                      `json:"tool" doc:"Tool ID"`
	Name             string                      `json:"name"`
	Description      string                      `json:"description"`
	CredentialSource domain.ToolCredentialSource `json:"credential_source"`
	CreatedAt        time.Time                   `json:"created_at"`
	UpdatedAt        time.Time                   `json:"updated_at"`
}

type toolGrantResponse struct {
	ToolAccountID string    `json:"tool_account_id"`
	AgentID       string    `json:"agent_id"`
	GrantedBy     string    `json:"granted_by,omitempty"`
	GrantedAt     time.Time `json:"granted_at"`
}

type ToolAccountOutput struct {
	Body toolAccountResponse
}

type ToolAccountListOutput struct {
	Body []toolAccountResponse
}

type ToolAccountPathInput struct {
	ID string `path:"id" doc:"Tool account ID"`
}

type CreateToolAccountInput struct {
	Body struct {
		Tool             string                      `json:"tool" doc:"Tool ID: lower-case letters, digits, dot, dash and underscore"`
		Name             string                      `json:"name" doc:"Unique name: lower-case letters, digits, dot, dash and underscore"`
		Description      string                      `json:"description,omitempty"`
		CredentialSource domain.ToolCredentialSource `json:"credential_source"`
	}
}

type UpdateToolAccountInput struct {
	ID   string `path:"id" doc:"Tool account ID"`
	Body struct {
		Name             *string                      `json:"name,omitempty"`
		Description      *string                      `json:"description,omitempty"`
		CredentialSource *domain.ToolCredentialSource `json:"credential_source,omitempty"`
	}
}

type ToolGrantPathInput struct {
	ID      string `path:"id" doc:"Tool account ID"`
	AgentID string `path:"agent_id" doc:"Agent ID"`
}

type ToolGrantOutput struct {
	Body toolGrantResponse
}

type ToolGrantListOutput struct {
	Body []toolGrantResponse
}

type ToolBindingsInput struct {
	ID string `path:"id" doc:"Agent ID"`
}

type ToolBindingsOutput struct {
	Body struct {
		Bindings []domain.ToolBinding `json:"bindings" doc:"One per tool account granted to the agent; empty without a grant"`
	}
}

func toolAccountToResponse(a *domain.ToolAccount) toolAccountResponse {
	return toolAccountResponse{
		ID: a.ID, Tool: a.Tool, Name: a.Name, Description: a.Description, CredentialSource: a.Credential,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

func toolGrantToResponse(g *domain.ToolGrant) toolGrantResponse {
	return toolGrantResponse{ToolAccountID: g.ToolAccountID, AgentID: g.AgentID, GrantedBy: g.GrantedBy, GrantedAt: g.GrantedAt}
}

func toolBindingsOutput(ctx context.Context, store domain.Store, agentID string) (*ToolBindingsOutput, error) {
	b, err := store.ListToolBindings(ctx, agentID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := &ToolBindingsOutput{}
	out.Body.Bindings = append([]domain.ToolBinding{}, b...)
	return out, nil
}

// registerToolAccountRoutes exposes tool accounts: credentials for tools
// (not models), the grants that give them to single agents, and the bindings
// an agent resolves from its grants. Hive stores only an opaque reference to
// each credential; the runtime mounts the credential itself. Tool accounts
// are never model accounts: profiles, model selection and auto-switch do not
// see them. Managing accounts and grants needs org-wide agent:manage.
func registerToolAccountRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Tool accounts"}
	manage := func(ctx context.Context) error {
		return mapDomainErr(authz.AuthorizeREST(ctx, "agent:manage", ""))
	}

	huma.Register(api, huma.Operation{
		OperationID: "list-tool-accounts",
		Method:      http.MethodGet,
		Path:        "/v1/tool-accounts",
		Summary:     "List tool accounts",
		Description: "Requires org-wide agent:manage. Never lists model accounts, and /v1/accounts never lists tool accounts.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*ToolAccountListOutput, error) {
		if err := manage(ctx); err != nil {
			return nil, err
		}
		accounts, err := store.ListToolAccounts(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &ToolAccountListOutput{Body: make([]toolAccountResponse, len(accounts))}
		for i, a := range accounts {
			out.Body[i] = toolAccountToResponse(a)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-tool-account",
		Method:      http.MethodGet,
		Path:        "/v1/tool-accounts/{id}",
		Summary:     "Get a tool account",
		Tags:        tags,
	}, func(ctx context.Context, input *ToolAccountPathInput) (*ToolAccountOutput, error) {
		if err := manage(ctx); err != nil {
			return nil, err
		}
		a, err := store.GetToolAccount(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ToolAccountOutput{Body: toolAccountToResponse(a)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-tool-account",
		Method:        http.MethodPost,
		Path:          "/v1/tool-accounts",
		Summary:       "Create a tool account",
		Description:   "Stores a keyless tool account: credential_source names where the runtime finds the credential (kind \"file\": a file mounted read-only); Hive never stores or returns the secret. Hive assigns the stable ID. 409 when the name is taken.",
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *CreateToolAccountInput) (*ToolAccountOutput, error) {
		if err := manage(ctx); err != nil {
			return nil, err
		}
		a := &domain.ToolAccount{
			ID: NewID("tac"), Tool: input.Body.Tool, Name: input.Body.Name, Description: input.Body.Description,
			Credential: input.Body.CredentialSource,
		}
		if err := store.CreateToolAccount(ctx, a); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_account.create", "", "", "tool_account", a.ID, "tool", a.Tool)
		return &ToolAccountOutput{Body: toolAccountToResponse(a)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-tool-account",
		Method:      http.MethodPatch,
		Path:        "/v1/tool-accounts/{id}",
		Summary:     "Update a tool account",
		Description: "Changes the name, description or credential source. The ID and tool never change; granted agents see a new credential source at their next provisioning.",
		Tags:        tags,
	}, func(ctx context.Context, input *UpdateToolAccountInput) (*ToolAccountOutput, error) {
		if err := manage(ctx); err != nil {
			return nil, err
		}
		a, err := store.GetToolAccount(ctx, input.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if input.Body.Name != nil {
			a.Name = *input.Body.Name
		}
		if input.Body.Description != nil {
			a.Description = *input.Body.Description
		}
		if input.Body.CredentialSource != nil {
			a.Credential = *input.Body.CredentialSource
		}
		if err := store.UpdateToolAccount(ctx, a); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_account.update", "", "", "tool_account", a.ID, "tool", a.Tool,
			"credential_source_changed", input.Body.CredentialSource != nil)
		return &ToolAccountOutput{Body: toolAccountToResponse(a)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-tool-account",
		Method:        http.MethodDelete,
		Path:          "/v1/tool-accounts/{id}",
		Summary:       "Delete a tool account and its grants",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *ToolAccountPathInput) (*struct{}, error) {
		if err := manage(ctx); err != nil {
			return nil, err
		}
		if err := store.DeleteToolAccount(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_account.delete", "", "", "tool_account", input.ID)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-tool-account-grants",
		Method:      http.MethodGet,
		Path:        "/v1/tool-accounts/{id}/grants",
		Summary:     "List the agents granted a tool account",
		Tags:        tags,
	}, func(ctx context.Context, input *ToolAccountPathInput) (*ToolGrantListOutput, error) {
		if err := manage(ctx); err != nil {
			return nil, err
		}
		if _, err := store.GetToolAccount(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		grants, err := store.ListToolGrants(ctx, input.ID, "")
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &ToolGrantListOutput{Body: make([]toolGrantResponse, len(grants))}
		for i, g := range grants {
			out.Body[i] = toolGrantToResponse(g)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "grant-tool-account",
		Method:      http.MethodPut,
		Path:        "/v1/tool-accounts/{id}/grants/{agent_id}",
		Summary:     "Grant a tool account to an agent",
		Description: "Only agents granted explicitly get a tool binding. Granting again keeps the first grant. 404 without the account or agent.",
		Tags:        tags,
	}, func(ctx context.Context, input *ToolGrantPathInput) (*ToolGrantOutput, error) {
		if err := manage(ctx); err != nil {
			return nil, err
		}
		g := &domain.ToolGrant{ToolAccountID: input.ID, AgentID: input.AgentID, GrantedBy: callerName(ctx)}
		if err := store.PutToolGrant(ctx, g); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_account.grant", "", "", "tool_account", g.ToolAccountID, "agent_id", g.AgentID)
		return &ToolGrantOutput{Body: toolGrantToResponse(g)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "revoke-tool-account",
		Method:        http.MethodDelete,
		Path:          "/v1/tool-accounts/{id}/grants/{agent_id}",
		Summary:       "Revoke a tool account from an agent",
		Description:   "The agent gets no binding for the account from its next provisioning on.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *ToolGrantPathInput) (*struct{}, error) {
		if err := manage(ctx); err != nil {
			return nil, err
		}
		if err := store.DeleteToolGrant(ctx, input.ID, input.AgentID); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_account.revoke", "", "", "tool_account", input.ID, "agent_id", input.AgentID)
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-my-tool-bindings",
		Method:      http.MethodGet,
		Path:        "/v1/agents/me/tool-bindings",
		Summary:     "Get the caller's tool bindings",
		Description: "One binding per tool account granted to the calling agent: tool, tool account ID and credential source, never the secret. Empty without a grant.",
		Tags:        []string{"Agents"},
	}, func(ctx context.Context, _ *struct{}) (*ToolBindingsOutput, error) {
		id, ok := hiveauth.IdentityFromContext(ctx)
		if !ok || id.CanonicalName() == "" {
			return nil, huma.Error401Unauthorized("no authenticated identity")
		}
		if id.AgentID() == "" {
			return nil, huma.Error404NotFound("the caller is a person, not an agent")
		}
		agent, err := store.GetAgent(ctx, id.AgentID())
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, "role:read", "agent:read", "agent:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		return toolBindingsOutput(ctx, store, agent.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-tool-bindings",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/tool-bindings",
		Summary:     "Get an agent's tool bindings",
		Description: "For the agent itself (role:read, agent:read or agent:manage on its team) or an agent:manage holder of its team.",
		Tags:        []string{"Agents"},
	}, func(ctx context.Context, input *ToolBindingsInput) (*ToolBindingsOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if id, ok := hiveauth.IdentityFromContext(ctx); ok && id.AgentID() == agent.ID {
			if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, "role:read", "agent:read", "agent:manage"); err != nil {
				return nil, mapDomainErr(err)
			}
		} else if err := authz.AuthorizeREST(ctx, "agent:manage", agent.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		return toolBindingsOutput(ctx, store, agent.ID)
	})
}
