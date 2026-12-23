// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

// A tool account reaches only the agent it is granted to, as a reference to
// its credential, and leaves with the grant.
func TestToolAccounts(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	team, err := h.Client.CreateTeam(ctx, "platform")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"lead", "other"} {
		if _, err := h.Client.CreateAgent(ctx, id, id, team.ID, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	src := client.ToolCredentialSource{Kind: "file", Ref: "brave-search-config"}
	a, err := h.Client.CreateToolAccount(ctx, client.ToolAccountInput{Tool: "web-search.brave", Name: "search", CredentialSource: src})
	if err != nil || len(a.ID) != 20 || a.CredentialSource != src {
		t.Fatalf("create = %+v, %v", a, err)
	}
	if _, err := h.Client.CreateToolAccount(ctx, client.ToolAccountInput{Tool: "web-search.brave", Name: "bad",
		CredentialSource: client.ToolCredentialSource{Kind: "file", Ref: "sk-0123456789"}}); !errors.Is(err, client.ErrUnprocessable) {
		t.Errorf("key as ref err = %v", err)
	}
	if _, err := h.Client.GrantToolAccount(ctx, a.ID, "lead"); err != nil {
		t.Fatal(err)
	}
	if b, err := h.Client.AgentToolBindings(ctx, "lead"); err != nil || len(b) != 1 ||
		b[0] != (client.ToolBinding{Tool: "web-search.brave", ToolAccountID: a.ID, CredentialSource: src}) {
		t.Errorf("lead bindings = %+v, %v", b, err)
	}
	if b, err := h.Client.AgentToolBindings(ctx, "other"); err != nil || len(b) != 0 {
		t.Errorf("other bindings = %+v, %v", b, err)
	}
	if accounts, err := h.Client.ListProviderAccounts(ctx); err != nil || len(accounts) != 0 {
		t.Errorf("model accounts = %+v, %v", accounts, err)
	}
	if err := h.Client.RevokeToolAccount(ctx, a.ID, "lead"); err != nil {
		t.Fatal(err)
	}
	if b, err := h.Client.AgentToolBindings(ctx, "lead"); err != nil || len(b) != 0 {
		t.Errorf("bindings after revoke = %+v, %v", b, err)
	}
}
