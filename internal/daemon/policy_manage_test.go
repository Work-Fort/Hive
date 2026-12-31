// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"net/http"
	"testing"
)

// The MCP tools for the default keepers are offered to policy:manage, and to
// policy:admin alone as well.
func TestPolicyManage_KeeperTools(t *testing.T) {
	for capability, want := range map[string]bool{"policy:manage": true, "policy:admin": true, "agent:manage": false, "policy:read": false} {
		t.Run(capability, func(t *testing.T) {
			e := newDBPolicyEnv(t, []string{"root-admin"})
			e.grant(e.agentA.ID, "*", capability)
			tools := e.mcpTools("agent-tok")
			for _, name := range []string{"get_keeper_settings", "set_keeper_settings"} {
				if tools[name] != want {
					t.Errorf("%s offered = %v, want %v", name, tools[name], want)
				}
			}
			code := http.StatusForbidden
			if want {
				code = http.StatusOK
			}
			e.expect(code, http.MethodPut, keeperSettingsPath, "agent-tok", map[string]any{"default_keeper": "k1"})
			e.expect(code, http.MethodGet, keeperSettingsPath, "agent-tok", nil)
		})
	}
}
