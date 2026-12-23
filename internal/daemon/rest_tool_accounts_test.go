// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/charmbracelet/log"
	"google.golang.org/protobuf/proto"

	"github.com/Work-Fort/Hive/internal/domain"
)

// decodeProto decodes a ProtoJSON body into a new T.
func decodeProto[T any, P interface {
	*T
	proto.Message
}](t *testing.T, raw []byte) P {
	t.Helper()
	m := P(new(T))
	if err := wire.Unmarshal(raw, m); err != nil {
		t.Fatalf("decode %T: %v (%s)", m, err, raw)
	}
	return m
}

// decodeProtoList decodes a JSON array of ProtoJSON objects.
func decodeProtoList[T any, P interface {
	*T
	proto.Message
}](t *testing.T, raw []byte) []P {
	t.Helper()
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("decode list: %v (%s)", err, raw)
	}
	out := make([]P, len(items))
	for i, it := range items {
		out[i] = decodeProto[T, P](t, it)
	}
	return out
}

func bindings(t *testing.T, raw []byte) []*hivev1.ToolBinding {
	t.Helper()
	return decodeProto[hivev1.ListToolBindingsResponse](t, raw).GetBindings()
}

func TestREST_ToolAccounts(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		e.grant("rita", "*", "agent:read")
		e.grant("carol", e.teamA.Name, "agent:manage")
		// Agents read their own provisioning with role:read on their team.
		e.grant(e.agentA.ID, e.teamA.Name, "role:read")
		e.grant(e.opsName, e.teamA.Name, "role:read")
		ctx := context.Background()

		// Capture the log: no credential reference, nor anything that looks
		// like a secret, may be written there.
		var logs bytes.Buffer
		prev := log.Default()
		logger := log.New(&logs)
		logger.SetLevel(log.DebugLevel)
		log.SetDefault(logger)
		t.Cleanup(func() { log.SetDefault(prev) })

		body := map[string]any{
			"tool": "web-search.brave", "name": "search-main", "description": "Shared search account",
			"credential_source": map[string]any{"kind": "file", "ref": "brave-search-config"},
		}
		// Only org-wide agent:manage may manage tool accounts.
		for _, tok := range []string{"agent-tok", "reader-tok", "carol-tok", "ops-tok"} {
			e.expect(http.StatusForbidden, http.MethodPost, "/v1/tool-accounts", tok, body)
			e.expect(http.StatusForbidden, http.MethodGet, "/v1/tool-accounts", tok, nil)
		}
		acct := decodeProto[hivev1.ToolAccount](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/tool-accounts", "root-tok", body))
		if !domain.ValidToolAccountID(acct.GetId()) || acct.GetTool() != "web-search.brave" || acct.GetCredentialSource().GetRef() != "brave-search-config" ||
			acct.GetCreatedAt().AsTime().IsZero() || acct.GetDescription() != "Shared search account" {
			t.Fatalf("created = %v", acct)
		}
		e.expect(http.StatusConflict, http.MethodPost, "/v1/tool-accounts", "root-tok", body)
		// Hive sets the ID, whatever the request says.
		if other := decodeProto[hivev1.ToolAccount](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/tool-accounts", "root-tok", map[string]any{
			"id": acct.GetId(), "tool": "web-search.brave", "name": "search-own-id", "credential_source": map[string]any{"kind": "file", "ref": "x"},
		})); other.GetId() == acct.GetId() || !domain.ValidToolAccountID(other.GetId()) {
			t.Errorf("created with a given id = %v", other)
		} else {
			e.expect(http.StatusNoContent, http.MethodDelete, "/v1/tool-accounts/"+other.GetId(), "root-tok", nil)
		}
		// GET and the list return the same ProtoJSON object.
		if got := decodeProto[hivev1.ToolAccount](t, e.expect(http.StatusOK, http.MethodGet, "/v1/tool-accounts/"+acct.GetId(), "root-tok", nil)); !proto.Equal(got, acct) {
			t.Errorf("get = %v, want %v", got, acct)
		}
		if got := decodeProtoList[hivev1.ToolAccount](t, e.expect(http.StatusOK, http.MethodGet, "/v1/tool-accounts", "root-tok", nil)); len(got) != 1 || !proto.Equal(got[0], acct) {
			t.Errorf("list = %v", got)
		}
		base := "/v1/tool-accounts/" + acct.GetId()

		// Refused: other kinds, paths, URLs and anything that looks like a key.
		// The error never repeats the value.
		for name, src := range map[string]map[string]any{
			"env kind":   {"kind": "env", "ref": "brave"},
			"path":       {"kind": "file", "ref": "/home/agent/.config/brave-search/config.json"},
			"url":        {"kind": "file", "ref": "https://vault/brave"},
			"raw key":    {"kind": "file", "ref": "BSAk3yV4lu3s3cr3t"},
			"lower key":  {"kind": "file", "ref": "sk-proj-abcdef0123456789"},
			"empty ref":  {"kind": "file", "ref": ""},
			"empty kind": {"ref": "brave"},
		} {
			b := map[string]any{"tool": "web-search.brave", "name": "other", "credential_source": src}
			raw := string(e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/tool-accounts", "root-tok", b))
			if ref, _ := src["ref"].(string); ref != "" && strings.Contains(raw, ref) {
				t.Errorf("%s: error repeats the ref: %s", name, raw)
			}
		}
		e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/tool-accounts", "root-tok",
			map[string]any{"tool": "Web Search", "name": "x", "credential_source": map[string]any{"kind": "file", "ref": "x"}})

		// Legacy agents and agents without a grant get no binding.
		agentProv := "/v1/agents/" + e.agentA.ID + "/provisioning"
		if raw := string(e.expect(http.StatusOK, http.MethodGet, agentProv, "root-tok", nil)); strings.Contains(raw, "tool_bindings") {
			t.Errorf("provisioning without a grant = %s", raw)
		}
		if raw := strings.TrimSpace(string(e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/tool-bindings", "agent-tok", nil))); raw != "{}" {
			t.Errorf("bindings without a grant = %s", raw)
		}

		// Granting needs org-wide agent:manage; agents cannot grant themselves.
		grant := base + "/grants/" + e.agentA.ID
		for _, tok := range []string{"agent-tok", "reader-tok", "carol-tok"} {
			e.expect(http.StatusForbidden, http.MethodPut, grant, tok, nil)
		}
		e.expect(http.StatusNotFound, http.MethodPut, base+"/grants/nope", "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodPut, "/v1/tool-accounts/tac_0000000000000000/grants/"+e.agentA.ID, "root-tok", nil)
		g := decodeProto[hivev1.ToolGrant](t, e.expect(http.StatusOK, http.MethodPut, grant, "root-tok", nil))
		if g.GetToolAccountId() != acct.GetId() || g.GetAgentId() != e.agentA.ID || g.GetGrantedBy() != "root-admin" || g.GetGrantedAt().AsTime().IsZero() {
			t.Errorf("grant = %v", g)
		}
		again := decodeProto[hivev1.ToolGrant](t, e.expect(http.StatusOK, http.MethodPut, grant, "root-tok", nil))
		if !again.GetGrantedAt().AsTime().Equal(g.GetGrantedAt().AsTime()) {
			t.Errorf("grant again = %v, first %v", again, g)
		}

		want := &hivev1.ToolBinding{Tool: "web-search.brave", ToolAccountId: acct.GetId(),
			CredentialSource: &hivev1.ToolCredentialSource{Kind: "file", Ref: "brave-search-config"}}
		check := func(what string, got []*hivev1.ToolBinding, n int) {
			t.Helper()
			if len(got) != n || (n == 1 && !proto.Equal(got[0], want)) {
				t.Errorf("%s = %v, want %d of %v", what, got, n, want)
			}
		}
		check("own bindings", bindings(t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/tool-bindings", "agent-tok", nil)), 1)
		check("bindings by ID", bindings(t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/tool-bindings", "agent-tok", nil)), 1)
		check("team manager", bindings(t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/tool-bindings", "carol-tok", nil)), 1)
		// Provisioning carries the same ToolBinding messages in tool_bindings.
		var prov struct {
			ToolBindings []json.RawMessage `json:"tool_bindings"`
		}
		if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, agentProv, "root-tok", nil), &prov); err != nil {
			t.Fatal(err)
		}
		provBindings := make([]*hivev1.ToolBinding, len(prov.ToolBindings))
		for i, raw := range prov.ToolBindings {
			provBindings[i] = decodeProto[hivev1.ToolBinding](t, raw)
		}
		check("provisioning", provBindings, 1)
		// Another agent, and a reader, see nothing of it.
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/tool-bindings", "ops-tok", nil)
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/tool-bindings", "reader-tok", nil)
		check("other agent", bindings(t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/tool-bindings", "ops-tok", nil)), 0)
		if got := decodeProtoList[hivev1.ToolGrant](t, e.expect(http.StatusOK, http.MethodGet, base+"/grants", "root-tok", nil)); len(got) != 1 || !proto.Equal(got[0], g) {
			t.Errorf("grants = %v", got)
		}

		// The credential source moves with the account, the ID never does.
		upd := decodeProto[hivev1.ToolAccount](t, e.expect(http.StatusOK, http.MethodPatch, base, "root-tok",
			map[string]any{"credential_source": map[string]any{"kind": "file", "ref": "brave-search-config-2"}}))
		if upd.GetId() != acct.GetId() || upd.GetName() != "search-main" || upd.GetDescription() != "Shared search account" ||
			upd.GetCredentialSource().GetRef() != "brave-search-config-2" {
			t.Errorf("updated = %v", upd)
		}
		want.CredentialSource.Ref = "brave-search-config-2"
		check("after update", bindings(t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/tool-bindings", "agent-tok", nil)), 1)
		// A field set to its empty value is a change; a field left out is not.
		if upd := decodeProto[hivev1.ToolAccount](t, e.expect(http.StatusOK, http.MethodPatch, base, "root-tok",
			map[string]any{"description": ""})); upd.GetDescription() != "" || upd.GetName() != "search-main" {
			t.Errorf("cleared description = %v", upd)
		}
		// The ID and tool never change; repeating them is fine.
		e.expect(http.StatusUnprocessableEntity, http.MethodPatch, base, "root-tok", map[string]any{"tool": "web-search.other"})
		e.expect(http.StatusUnprocessableEntity, http.MethodPatch, base, "root-tok", map[string]any{"id": "tac_0000000000000000"})
		e.expect(http.StatusOK, http.MethodPatch, base, "root-tok", map[string]any{"id": acct.GetId(), "tool": acct.GetTool(), "name": "search-main"})
		e.expect(http.StatusUnprocessableEntity, http.MethodPatch, base, "root-tok",
			map[string]any{"credential_source": map[string]any{"kind": "file", "ref": "ghp_secretvalue"}})

		// Revoked: no binding at the next provisioning.
		e.expect(http.StatusForbidden, http.MethodDelete, grant, "agent-tok", nil)
		e.expect(http.StatusNoContent, http.MethodDelete, grant, "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodDelete, grant, "root-tok", nil)
		check("revoked", bindings(t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/tool-bindings", "agent-tok", nil)), 0)
		if raw := string(e.expect(http.StatusOK, http.MethodGet, agentProv, "root-tok", nil)); strings.Contains(raw, "tool_bindings") {
			t.Errorf("provisioning after revoke = %s", raw)
		}

		// Deleting the account deletes its grants.
		e.expect(http.StatusOK, http.MethodPut, grant, "root-tok", nil)
		e.expect(http.StatusNoContent, http.MethodDelete, base, "root-tok", nil)
		if grants, err := e.store.ListToolGrants(ctx, "", e.agentA.ID); err != nil || len(grants) != 0 {
			t.Errorf("grants after delete = %v, %v", grants, err)
		}
		e.expect(http.StatusNotFound, http.MethodGet, base, "root-tok", nil)

		if strings.Contains(logs.String(), "brave-search-config") || strings.Contains(logs.String(), "BSAk3y") || strings.Contains(logs.String(), "ghp_") {
			t.Errorf("log has a credential reference or key:\n%s", logs.String())
		}
	})
}

// Tool accounts are a namespace of their own: model accounts, profiles and
// auto-switch never see them, and they never change a model selection.
func TestREST_ToolAccountsIsolatedFromModels(t *testing.T) {
	e, _ := newPreflightEnv(t)
	ctx := context.Background()
	if _, err := e.store.AddDiscoveredModels(ctx, "agy", []domain.DiscoveredModel{{ModelID: "gemini-pro"}}, 100); err != nil {
		t.Fatal(err)
	}
	own := "/v1/agents/" + e.agentA.ID + "/profile"
	e.expect(http.StatusOK, http.MethodPut, own, "root-tok", map[string]any{"account": "agy", "model": "gemini-pro"})
	before := decodeJSON[domain.ProvisioningResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/provisioning", "root-tok", nil))

	// A tool account may even share a model account's name.
	acct := decodeProto[hivev1.ToolAccount](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/tool-accounts", "root-tok", map[string]any{
		"tool": "web-search.brave", "name": "search-only", "credential_source": map[string]any{"kind": "file", "ref": "brave-search-config"},
	}))
	e.expect(http.StatusCreated, http.MethodPost, "/v1/tool-accounts", "root-tok", map[string]any{
		"tool": "web-search.brave", "name": "agy", "credential_source": map[string]any{"kind": "file", "ref": "brave-2"},
	})
	e.expect(http.StatusOK, http.MethodPut, "/v1/tool-accounts/"+acct.GetId()+"/grants/"+e.agentA.ID, "root-tok", nil)

	raw := string(e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts", "root-tok", nil))
	if strings.Contains(raw, "search-only") || strings.Contains(raw, "brave") {
		t.Errorf("model accounts list tool accounts: %s", raw)
	}
	// Neither a profile nor auto-switch can use a tool account.
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, own, "root-tok", map[string]any{"account": "search-only", "model": "m"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, own, "root-tok", map[string]any{
		"account": "agy", "model": "gemini-pro",
		"auto_switch": map[string]any{"enabled": true, "accounts": []map[string]any{{"account": "search-only"}}},
	})

	after := decodeJSON[domain.ProvisioningResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/provisioning", "root-tok", nil))
	if after.Profile == nil || before.Profile == nil || after.Profile.Account != "agy" || after.Profile.Model != before.Profile.Model ||
		after.Model != before.Model {
		t.Errorf("model selection changed: before %+v, after %+v", before.Profile, after.Profile)
	}
	if len(after.ToolBindings) != 1 || after.ToolBindings[0].GetToolAccountId() != acct.GetId() {
		t.Errorf("tool bindings = %+v", after.ToolBindings)
	}
}
