// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// toolAccountBody encodes a workfort.hive.v1 ToolAccount as ProtoJSON.
type toolAccountBody struct {
	*hivev1.ToolAccount
}

func (b toolAccountBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.ToolAccount) }

func toolCredentialSourceSchema() *huma.Schema {
	return &huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.hive.v1 ToolCredentialSource: where the runtime finds the credential, never the secret itself",
		Properties: map[string]*huma.Schema{
			"kind": {Type: huma.TypeString, Description: "How the runtime resolves ref: \"file\", a read-only mounted file; a missing file fails the tool closed"},
			"ref":  {Type: huma.TypeString, Description: "Bare credential name the runtime resolves (never a raw key, path or URL)"},
		},
	}
}

func (toolAccountBody) Schema(huma.Registry) *huma.Schema {
	return tagProto(&huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.hive.v1 ToolAccount (snake_case ProtoJSON); empty fields are left out",
		Properties: map[string]*huma.Schema{
			"id":                {Type: huma.TypeString, Description: "Stable tool account ID (tac_ + 16 hex); usage is recorded against it"},
			"tool":              {Type: huma.TypeString, Description: "Tool ID: lower-case letters, digits, dot, dash and underscore"},
			"name":              {Type: huma.TypeString, Description: "Unique name: lower-case letters, digits, dot, dash and underscore"},
			"description":       {Type: huma.TypeString},
			"credential_source": toolCredentialSourceSchema(),
			"created_at":        {Type: huma.TypeString, Format: "date-time"},
			"updated_at":        {Type: huma.TypeString, Format: "date-time"},
		},
	}, &hivev1.ToolAccount{})
}

// toolAccountInputBody decodes a workfort.hive.v1 ToolAccount from ProtoJSON
// and remembers which fields the request set, so that PATCH changes only
// those.
type toolAccountInputBody struct {
	*hivev1.ToolAccount
	set map[string]bool
}

func (b *toolAccountInputBody) UnmarshalJSON(data []byte) error {
	b.ToolAccount = &hivev1.ToolAccount{}
	if err := wire.Unmarshal(data, b.ToolAccount); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	b.set = map[string]bool{}
	fields := b.ToolAccount.ProtoReflect().Descriptor().Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		_, proto := keys[string(fd.Name())]
		_, camel := keys[fd.JSONName()]
		if proto || camel {
			b.set[string(fd.Name())] = true
		}
	}
	return nil
}

func (b *toolAccountInputBody) has(field string) bool { return b.set[field] }

type ToolAccountOutput struct {
	Body toolAccountBody
}

type ToolAccountListOutput struct {
	Body []toolAccountBody
}

type ToolAccountPathInput struct {
	ID string `path:"id" doc:"Tool account ID"`
}

// createToolAccountBody is a ToolAccount with tool, name and
// credential_source; Hive sets id and the timestamps.
type createToolAccountBody struct{ toolAccountInputBody }

func (createToolAccountBody) Schema(r huma.Registry) *huma.Schema {
	s := toolAccountBody{}.Schema(r)
	s.Description = "workfort.hive.v1 ToolAccount (snake_case ProtoJSON); id and the timestamps are set by Hive"
	s.Required = []string{"tool", "name"}
	return s
}

type CreateToolAccountInput struct {
	Body createToolAccountBody
}

// updateToolAccountBody is a partial ToolAccount: only name, description
// and credential_source may change; id and tool, when set, must match.
type updateToolAccountBody struct{ toolAccountInputBody }

func (updateToolAccountBody) Schema(r huma.Registry) *huma.Schema {
	s := toolAccountBody{}.Schema(r)
	s.Description = "Partial workfort.hive.v1 ToolAccount (snake_case ProtoJSON): fields left out stay as they are; id and tool never change"
	return s
}

type UpdateToolAccountInput struct {
	ID   string `path:"id" doc:"Tool account ID"`
	Body updateToolAccountBody
}

type ToolGrantPathInput struct {
	ID      string `path:"id" doc:"Tool account ID"`
	AgentID string `path:"agent_id" doc:"Agent ID"`
}

// toolGrantBody encodes a workfort.hive.v1 ToolGrant as ProtoJSON.
type toolGrantBody struct {
	*hivev1.ToolGrant
}

func (b toolGrantBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.ToolGrant) }

func (toolGrantBody) Schema(huma.Registry) *huma.Schema {
	return tagProto(&huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.hive.v1 ToolGrant (snake_case ProtoJSON)",
		Properties: map[string]*huma.Schema{
			"tool_account_id": {Type: huma.TypeString},
			"agent_id":        {Type: huma.TypeString},
			"granted_by":      {Type: huma.TypeString, Description: "Who granted it"},
			"granted_at":      {Type: huma.TypeString, Format: "date-time"},
		},
	}, &hivev1.ToolGrant{})
}

type ToolGrantOutput struct {
	Body toolGrantBody
}

type ToolGrantListOutput struct {
	Body []toolGrantBody
}

type ToolBindingsInput struct {
	ID string `path:"id" doc:"Agent ID"`
}

// toolBindingsBody encodes a workfort.hive.v1 ListToolBindingsResponse as
// ProtoJSON.
type toolBindingsBody struct {
	*hivev1.ListToolBindingsResponse
}

func (b toolBindingsBody) MarshalJSON() ([]byte, error) {
	return wire.Marshal(b.ListToolBindingsResponse)
}

func (toolBindingsBody) Schema(huma.Registry) *huma.Schema {
	return tagProto(&huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.hive.v1 ListToolBindingsResponse (snake_case ProtoJSON); bindings is left out without a grant",
		Properties: map[string]*huma.Schema{
			"bindings": {Type: huma.TypeArray, Description: "One per tool account granted to the agent", Items: &huma.Schema{
				Type:        huma.TypeObject,
				Description: "workfort.hive.v1 ToolBinding",
				Properties: map[string]*huma.Schema{
					"tool":              {Type: huma.TypeString, Description: "Tool ID"},
					"tool_account_id":   {Type: huma.TypeString, Description: "Stable tool account ID; usage is recorded against it"},
					"credential_source": toolCredentialSourceSchema(),
				},
			}},
		},
	}, &hivev1.ListToolBindingsResponse{})
}

type ToolBindingsOutput struct {
	Body toolBindingsBody
}

func toolBindingsOutput(ctx context.Context, store domain.Store, agentID string) (*ToolBindingsOutput, error) {
	b, err := store.ListToolBindings(ctx, agentID)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	return &ToolBindingsOutput{Body: toolBindingsBody{&hivev1.ListToolBindingsResponse{Bindings: toolBindingsProto(b)}}}, nil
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
		out := &ToolAccountListOutput{Body: make([]toolAccountBody, len(accounts))}
		for i, a := range accounts {
			out.Body[i] = toolAccountBody{toolAccountProto(a)}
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
		return &ToolAccountOutput{Body: toolAccountBody{toolAccountProto(a)}}, nil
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
		in := input.Body.ToolAccount
		a := &domain.ToolAccount{
			ID: NewID("tac"), Tool: in.GetTool(), Name: in.GetName(), Description: in.GetDescription(),
			Credential: toolCredentialSourceFromProto(in.GetCredentialSource()),
		}
		if err := store.CreateToolAccount(ctx, a); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_account.create", "", "", "tool_account", a.ID, "tool", a.Tool)
		return &ToolAccountOutput{Body: toolAccountBody{toolAccountProto(a)}}, nil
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
		in := input.Body
		if in.has("id") && in.GetId() != a.ID {
			return nil, huma.Error422UnprocessableEntity("id never changes")
		}
		if in.has("tool") && in.GetTool() != a.Tool {
			return nil, huma.Error422UnprocessableEntity("tool never changes; create another tool account")
		}
		if in.has("name") {
			a.Name = in.GetName()
		}
		if in.has("description") {
			a.Description = in.GetDescription()
		}
		credentialChanged := in.has("credential_source")
		if credentialChanged {
			a.Credential = toolCredentialSourceFromProto(in.GetCredentialSource())
		}
		if err := store.UpdateToolAccount(ctx, a); err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "tool_account.update", "", "", "tool_account", a.ID, "tool", a.Tool,
			"credential_source_changed", credentialChanged)
		return &ToolAccountOutput{Body: toolAccountBody{toolAccountProto(a)}}, nil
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
		out := &ToolGrantListOutput{Body: make([]toolGrantBody, len(grants))}
		for i, g := range grants {
			out.Body[i] = toolGrantBody{toolGrantProto(g)}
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
		return &ToolGrantOutput{Body: toolGrantBody{toolGrantProto(g)}}, nil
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
