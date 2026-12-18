// SPDX-License-Identifier: Apache-2.0
package rollout

import (
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestTargetSpecKeepsRouting(t *testing.T) {
	yes := true
	own := &domain.ProfileSpec{Account: "old", Model: "m", Routing: domain.RoutingPolicy{
		CanonicalModel: "opus", AllowedAccounts: []string{"new", "old"}, AllowOverflow: &yes}}
	acct := &domain.ProviderAccount{Name: "new", Kind: domain.AccountKindClaudeACP}
	spec := targetSpec(own, acct, "m2", "", nil)
	if spec.Account != "new" || spec.Model != "m2" || spec.Routing.CanonicalModel != "opus" || !spec.Routing.OverflowAllowed() {
		t.Fatalf("target spec = %+v", spec)
	}
	spec.Routing.AllowedAccounts[0] = "mutated"
	if own.Routing.AllowedAccounts[0] != "new" {
		t.Error("targetSpec must not alias the own profile's routing")
	}
}
