// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestToolAccountClient(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.EscapedPath() + " " + string(b)
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/agents/me/tool-bindings":
			_, _ = w.Write([]byte(`{"bindings":[{"tool":"web-search.brave","tool_account_id":"tac_1","credential_source":{"kind":"file","ref":"brave"}}]}`))
		case r.Method == http.MethodPut:
			_, _ = w.Write([]byte(`{"tool_account_id":"tac_1","agent_id":"a 1","granted_by":"kaz"}`))
		default:
			_, _ = w.Write([]byte(`{"id":"tac_1","tool":"web-search.brave","name":"search","credential_source":{"kind":"file","ref":"brave"}}`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()

	a, err := c.CreateToolAccount(ctx, ToolAccountInput{Tool: "web-search.brave", Name: "search", CredentialSource: ToolCredentialSource{Kind: "file", Ref: "brave"}})
	if err != nil || a.ID != "tac_1" || a.CredentialSource.Ref != "brave" {
		t.Fatalf("create = %+v, %v", a, err)
	}
	if want := `POST /v1/tool-accounts {"tool":"web-search.brave","name":"search","credential_source":{"kind":"file","ref":"brave"}}`; got != want {
		t.Errorf("request = %s", got)
	}
	ref := "brave-2"
	if _, err := c.UpdateToolAccount(ctx, "tac_1", ToolAccountUpdate{CredentialSource: &ToolCredentialSource{Kind: "file", Ref: ref}}); err != nil ||
		got != `PATCH /v1/tool-accounts/tac_1 {"credential_source":{"kind":"file","ref":"brave-2"}}` {
		t.Errorf("update = %s, %v", got, err)
	}
	if g, err := c.GrantToolAccount(ctx, "tac_1", "a 1"); err != nil || g.GrantedBy != "kaz" || got != "PUT /v1/tool-accounts/tac_1/grants/a%201 " {
		t.Errorf("grant = %+v, %s, %v", g, got, err)
	}
	if err := c.RevokeToolAccount(ctx, "tac_1", "a1"); err != nil || got != "DELETE /v1/tool-accounts/tac_1/grants/a1 " {
		t.Errorf("revoke = %s, %v", got, err)
	}
	b, err := c.MyToolBindings(ctx)
	if err != nil || len(b) != 1 || b[0].ToolAccountID != "tac_1" || b[0].CredentialSource.Kind != "file" {
		t.Errorf("bindings = %+v, %v", b, err)
	}
}
