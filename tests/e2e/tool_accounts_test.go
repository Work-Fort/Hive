// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"context"
	"errors"
	"testing"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"google.golang.org/protobuf/proto"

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
	src := &hivev1.ToolCredentialSource{Kind: "file", Ref: "brave-search-config"}
	a, err := h.Client.CreateToolAccount(ctx, &hivev1.ToolAccount{Tool: "web-search.brave", Name: "search", CredentialSource: src})
	if err != nil || len(a.GetId()) != 20 || !proto.Equal(a.GetCredentialSource(), src) || a.GetCreatedAt().AsTime().IsZero() {
		t.Fatalf("create = %v, %v", a, err)
	}
	if _, err := h.Client.CreateToolAccount(ctx, &hivev1.ToolAccount{Tool: "web-search.brave", Name: "bad",
		CredentialSource: &hivev1.ToolCredentialSource{Kind: "file", Ref: "sk-0123456789"}}); !errors.Is(err, client.ErrUnprocessable) {
		t.Errorf("key as ref err = %v", err)
	}
	if _, err := h.Client.GrantToolAccount(ctx, a.GetId(), "lead"); err != nil {
		t.Fatal(err)
	}
	want := &hivev1.ListToolBindingsResponse{Bindings: []*hivev1.ToolBinding{{Tool: "web-search.brave", ToolAccountId: a.GetId(), CredentialSource: src}}}
	if b, err := h.Client.AgentToolBindings(ctx, "lead"); err != nil || !proto.Equal(b, want) {
		t.Errorf("lead bindings = %v, %v", b, err)
	}
	if b, err := h.Client.AgentToolBindings(ctx, "other"); err != nil || len(b.GetBindings()) != 0 {
		t.Errorf("other bindings = %+v, %v", b, err)
	}
	if accounts, err := h.Client.ListProviderAccounts(ctx); err != nil || len(accounts) != 0 {
		t.Errorf("model accounts = %+v, %v", accounts, err)
	}
	if err := h.Client.RevokeToolAccount(ctx, a.GetId(), "lead"); err != nil {
		t.Fatal(err)
	}
	if b, err := h.Client.AgentToolBindings(ctx, "lead"); err != nil || len(b.GetBindings()) != 0 {
		t.Errorf("bindings after revoke = %+v, %v", b, err)
	}
}
