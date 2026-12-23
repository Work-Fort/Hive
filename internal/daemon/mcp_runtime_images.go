// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/Work-Fort/Hive/internal/domain"
)

type mcpRuntimeImage struct {
	Runtime string `json:"runtime"`
	ToolSet string `json:"tool_set"`
	Image   string `json:"image"`
}

// registerRuntimeImageTools adds the tools that read and change the runtime
// → tool set → image map. Like the REST API they need agent:manage on every
// team; the tool filter only checks the caller's own team.
func registerRuntimeImageTools(s *server.MCPServer, deps MCPDeps) {
	if deps.RuntimeImages == nil {
		return
	}
	s.AddTool(
		mcp.NewTool("list_runtime_images",
			mcp.WithDescription("List the image of every runtime and tool set, ordered by runtime and tool set. Requires agent:manage on every team."),
		),
		makeListRuntimeImages(deps),
	)
	s.AddTool(
		mcp.NewTool("set_runtime_image",
			mcp.WithDescription("Set the image of a runtime with a tool set (create or replace); takes effect without a restart. "+
				"Names are case-insensitive. An image may belong to one runtime and tool set only. Requires agent:manage on every team."),
			mcp.WithString("runtime", mcp.Required(), mcp.Description("Runtime name, e.g. adjutant-acp")),
			mcp.WithString("tool_set", mcp.Required(), mcp.Description("Tool set (variant) name")),
			mcp.WithString("image", mcp.Required(), mcp.Description("Image reference, including its tag")),
		),
		makeSetRuntimeImage(deps),
	)
	s.AddTool(
		mcp.NewTool("delete_runtime_image",
			mcp.WithDescription("Remove the image of a runtime with a tool set; takes effect without a restart. Requires agent:manage on every team."),
			mcp.WithString("runtime", mcp.Required(), mcp.Description("Runtime name")),
			mcp.WithString("tool_set", mcp.Required(), mcp.Description("Tool set (variant) name")),
		),
		makeDeleteRuntimeImage(deps),
	)
}

// requireRuntimeImageAdmin resolves the agent and checks org-wide agent:manage.
func requireRuntimeImageAdmin(ctx context.Context, deps MCPDeps) (context.Context, *mcp.CallToolResult) {
	ctx, agent, errResult := requireAgent(ctx, deps.Store)
	if errResult != nil {
		return ctx, errResult
	}
	if err := deps.Authz.CheckPermission(ctx, agent.ID, "agent:manage", ""); err != nil {
		return ctx, mcp.NewToolResultError(err.Error())
	}
	if err := deps.Authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
		return ctx, mcp.NewToolResultError(err.Error())
	}
	return ctx, nil
}

func makeListRuntimeImages(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, errResult := requireRuntimeImageAdmin(ctx, deps)
		if errResult != nil {
			return errResult, nil
		}
		list, err := deps.RuntimeImages.List(ctx)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("list runtime images: %v", err)), nil
		}
		out := make([]mcpRuntimeImage, len(list))
		for i, img := range list {
			out[i] = mcpRuntimeImage{Runtime: img.Runtime, ToolSet: img.ToolSet, Image: img.Image}
		}
		return jsonResult(out)
	}
}

func makeSetRuntimeImage(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, errResult := requireRuntimeImageAdmin(ctx, deps)
		if errResult != nil {
			return errResult, nil
		}
		img := &domain.RuntimeImage{
			Runtime: req.GetString("runtime", ""), ToolSet: req.GetString("tool_set", ""),
			Image: req.GetString("image", ""), UpdatedBy: callerName(ctx),
		}
		if err := deps.RuntimeImages.Put(ctx, img); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		auditTeam(ctx, "runtime_image.put", "", "", "runtime", img.Runtime, "tool_set", img.ToolSet, "image", img.Image)
		return jsonResult(mcpRuntimeImage{Runtime: img.Runtime, ToolSet: img.ToolSet, Image: img.Image})
	}
}

func makeDeleteRuntimeImage(deps MCPDeps) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, errResult := requireRuntimeImageAdmin(ctx, deps)
		if errResult != nil {
			return errResult, nil
		}
		runtime, toolSet := req.GetString("runtime", ""), req.GetString("tool_set", "")
		if err := deps.RuntimeImages.Delete(ctx, runtime, toolSet); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		auditTeam(ctx, "runtime_image.delete", "", "", "runtime", strings.ToLower(runtime), "tool_set", strings.ToLower(toolSet))
		return mcp.NewToolResultText("deleted"), nil
	}
}
