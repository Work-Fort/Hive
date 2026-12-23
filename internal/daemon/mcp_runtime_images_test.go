// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

func TestMCPRuntimeImages(t *testing.T) {
	env := setupTestEnv(t)
	env.deps.RuntimeImages = replace.NewRuntimeImageCatalog(env.deps.Store)

	res := callTool(t, makeSetRuntimeImage(env.deps), env.ctx, map[string]any{"runtime": "Adjutant-ACP", "tool_set": "dev", "image": "reg/acp-dev:v1"})
	if res.IsError {
		t.Fatalf("set: %s", resultText(t, res))
	}
	res = callTool(t, makeSetRuntimeImage(env.deps), env.ctx, map[string]any{"runtime": "adjutant-openai", "tool_set": "dev", "image": "reg/acp-dev:v1"})
	if !res.IsError || !strings.Contains(resultText(t, res), "listed twice") {
		t.Errorf("duplicate image: %s", resultText(t, res))
	}
	res = callTool(t, makeSetRuntimeImage(env.deps), env.ctx, map[string]any{"runtime": "", "tool_set": "dev", "image": "reg/x:v1"})
	if !res.IsError {
		t.Errorf("empty runtime accepted")
	}
	var list []mcpRuntimeImage
	unmarshalResult(t, callTool(t, makeListRuntimeImages(env.deps), env.ctx, nil), &list)
	if len(list) != 1 || list[0] != (mcpRuntimeImage{Runtime: "adjutant-acp", ToolSet: "dev", Image: "reg/acp-dev:v1"}) {
		t.Errorf("list = %+v", list)
	}

	// An agent without agent:manage may not change the map.
	other := &domain.Agent{ID: uuid.New().String(), Name: "other-agent", TeamID: env.team.ID}
	if err := env.deps.Store.CreateAgent(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	otherCtx := contextWithAgentID(context.Background(), other.ID)
	for _, h := range []struct {
		name string
		res  func() bool
	}{
		{"set", func() bool {
			return callTool(t, makeSetRuntimeImage(env.deps), otherCtx, map[string]any{"runtime": "a", "tool_set": "b", "image": "reg/y:v1"}).IsError
		}},
		{"delete", func() bool {
			return callTool(t, makeDeleteRuntimeImage(env.deps), otherCtx, map[string]any{"runtime": "adjutant-acp", "tool_set": "dev"}).IsError
		}},
	} {
		if !h.res() {
			t.Errorf("%s without agent:manage succeeded", h.name)
		}
	}

	res = callTool(t, makeDeleteRuntimeImage(env.deps), env.ctx, map[string]any{"runtime": "adjutant-acp", "tool_set": "DEV"})
	if res.IsError {
		t.Fatalf("delete: %s", resultText(t, res))
	}
	res = callTool(t, makeDeleteRuntimeImage(env.deps), env.ctx, map[string]any{"runtime": "adjutant-acp", "tool_set": "dev"})
	if !res.IsError {
		t.Errorf("second delete succeeded")
	}
}
