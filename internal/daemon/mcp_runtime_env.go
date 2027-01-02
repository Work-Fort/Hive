// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/internal/domain"
)

type mcpRuntimeEnv struct {
	Runtime string            `json:"runtime"`
	Env     map[string]string `json:"env"`
}

type mcpKeeperSettings struct {
	DefaultKeeper      string `json:"default_keeper"`
	DefaultLoginKeeper string `json:"default_login_keeper"`
}

// requireOrgCapability resolves the agent and checks that it holds the
// capability on every team; the tool filter only checks its own team.
func requireOrgCapability(ctx context.Context, deps MCPDeps, capabilities ...string) (context.Context, *mcp.CallToolResult) {
	ctx, agent, errResult := requireAgent(ctx, deps.Store)
	if errResult != nil {
		return ctx, errResult
	}
	if err := deps.Authz.checkAnyPermission(ctx, agent.ID, "", capabilities...); err != nil {
		return ctx, mcp.NewToolResultError(err.Error())
	}
	if err := deps.Authz.AuthorizeRESTAny(ctx, "", capabilities...); err != nil {
		return ctx, mcp.NewToolResultError(err.Error())
	}
	return ctx, nil
}

// registerRuntimeEnvTools adds the tools that read and change the environment
// variables of each runtime.
func registerRuntimeEnvTools(s *server.MCPServer, deps MCPDeps) {
	if deps.RuntimeEnv == nil {
		return
	}
	s.AddTool(
		mcp.NewTool("list_runtime_env",
			mcp.WithDescription("List the non-secret environment variables that the VMs of each runtime get, ordered by runtime. Requires agent:manage on every team."),
		),
		makeListRuntimeEnv(deps),
	)
	s.AddTool(
		mcp.NewTool("set_runtime_env",
			mcp.WithDescription("Replace all environment variables of a runtime; takes effect without a restart of Hive. An empty env keeps an entry without variables. "+
				"Never for secrets: secret-like names are refused. Requires agent:manage on every team."),
			mcp.WithString("runtime", mcp.Required(), mcp.Description("Runtime name, e.g. adjutant-acp")),
			mcp.WithObject("env", mcp.Required(), mcp.Description("Every variable by name, with string values"),
				mcp.AdditionalProperties(map[string]any{"type": "string"})),
		),
		makeSetRuntimeEnv(deps),
	)
	s.AddTool(
		mcp.NewTool("delete_runtime_env",
			mcp.WithDescription("Remove the environment variables of a runtime; takes effect without a restart of Hive. Requires agent:manage on every team."),
			mcp.WithString("runtime", mcp.Required(), mcp.Description("Runtime name")),
		),
		makeDeleteRuntimeEnv(deps),
	)
}

func makeListRuntimeEnv(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, errResult := requireOrgCapability(ctx, deps, "agent:manage")
		if errResult != nil {
			return errResult, nil
		}
		list, err := deps.RuntimeEnv.List(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		out := make([]mcpRuntimeEnv, len(list))
		for i, e := range list {
			out[i] = mcpRuntimeEnv{Runtime: e.Runtime, Env: e.Env}
		}
		return jsonResult(out)
	}
}

func makeSetRuntimeEnv(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, errResult := requireOrgCapability(ctx, deps, "agent:manage")
		if errResult != nil {
			return errResult, nil
		}
		// A missing env must not remove every variable.
		vars, ok := req.GetArguments()["env"].(map[string]any)
		if !ok {
			return mcp.NewToolResultError("env must be an object of string values"), nil
		}
		env := make(map[string]string, len(vars))
		for k, v := range vars {
			if env[k], ok = v.(string); !ok {
				return mcp.NewToolResultError("env must be an object of string values"), nil
			}
		}
		e := &domain.RuntimeEnv{Runtime: req.GetString("runtime", ""), Env: env, UpdatedBy: callerName(ctx)}
		if err := putRuntimeEnv(ctx, deps.RuntimeEnv, e); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(mcpRuntimeEnv{Runtime: e.Runtime, Env: e.Env})
	}
}

func makeDeleteRuntimeEnv(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, errResult := requireOrgCapability(ctx, deps, "agent:manage")
		if errResult != nil {
			return errResult, nil
		}
		if err := deleteRuntimeEnv(ctx, deps.RuntimeEnv, req.GetString("runtime", "")); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("deleted"), nil
	}
}

// registerKeeperSettingsTools adds the tools that read and change the default
// keepers.
func registerKeeperSettingsTools(s *server.MCPServer, deps MCPDeps) {
	s.AddTool(
		mcp.NewTool("get_keeper_settings",
			mcp.WithDescription("Get the default keepers of model accounts. Requires policy:manage or policy:admin."),
		),
		makeGetKeeperSettings(deps),
	)
	s.AddTool(
		mcp.NewTool("set_keeper_settings",
			mcp.WithDescription("Change the default keepers of model accounts; takes effect without a restart of Hive. "+
				"A field that is left out stays, an empty one is cleared. Requires policy:manage or policy:admin."),
			mcp.WithString("default_keeper", mcp.Description("Keeper of new openai-chatgpt accounts that name none")),
			mcp.WithString("default_login_keeper", mcp.Description("Keeper that apps suggest for claude-acp, agy-acp, github-copilot and grok-acp accounts; never filled in")),
		),
		makeSetKeeperSettings(deps),
	)
}

func makeGetKeeperSettings(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, errResult := requireOrgCapability(ctx, deps, "policy:manage", "policy:admin")
		if errResult != nil {
			return errResult, nil
		}
		k, err := deps.Store.GetKeeperSettings(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(mcpKeeperSettings(k))
	}
}

func makeSetKeeperSettings(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, errResult := requireOrgCapability(ctx, deps, "policy:manage", "policy:admin")
		if errResult != nil {
			return errResult, nil
		}
		var u domain.KeeperSettingsUpdate
		for name, dst := range map[string]**string{"default_keeper": &u.DefaultKeeper, "default_login_keeper": &u.DefaultLoginKeeper} {
			switch v := req.GetArguments()[name].(type) {
			case nil:
			case string:
				*dst = &v
			default:
				return mcp.NewToolResultError(name + " must be a string"), nil
			}
		}
		k, err := updateKeeperSettings(ctx, deps.Store, u)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(mcpKeeperSettings(k))
	}
}
