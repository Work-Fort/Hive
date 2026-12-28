// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/routing_test.go.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestRoutingCatalogStore(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	acct := &domain.ProviderAccount{Name: "anthropic-key", Kind: domain.AccountKindAnthropicAPI, CredentialRef: "anthropic-key",
		Tier: "api", Routable: false, AllotProvider: "anthropic-api", AllotAccount: "fleet-1"}
	if err := s.CreateProviderAccount(ctx, acct); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetProviderAccount(ctx, acct.Name)
	if err != nil {
		t.Fatal(err)
	}
	if got.Tier != domain.AccountTierOverflow || got.Routable || got.AllotProvider != "anthropic-api" || got.AllotAccount != "fleet-1" {
		t.Fatalf("account = %+v", got)
	}
	got.Tier, got.Routable, got.AllotAccount = domain.AccountTierSubscription, true, ""
	if err := s.UpdateProviderAccount(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetProviderAccount(ctx, acct.Name)
	if err != nil || got.Tier != domain.AccountTierSubscription || !got.Routable || got.AllotAccount != "" || got.EffectiveAllotAccount() != acct.Name {
		t.Fatalf("updated account = %+v, %v", got, err)
	}

	// canonical_model and allot_group survive a refresh that omits them.
	if _, err := s.AddDiscoveredModels(ctx, acct.Name, []domain.DiscoveredModel{
		{ModelID: "native-opus", CanonicalModel: "claude-opus-5-5", AllotGroup: "3p", ContextWindow: 100},
	}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDiscoveredModels(ctx, acct.Name, []domain.DiscoveredModel{{ModelID: "native-opus", ContextWindow: 200}}, 0); err != nil {
		t.Fatal(err)
	}
	models, err := s.ListDiscoveredModels(ctx, acct.Name)
	if err != nil || len(models) != 1 || models[0].CanonicalModel != "claude-opus-5-5" || models[0].AllotGroup != "3p" || models[0].ContextWindow != 200 {
		t.Fatalf("models after refresh = %+v, %v", models, err)
	}
	// An explicit new value replaces the stored one.
	if _, err := s.AddDiscoveredModels(ctx, acct.Name, []domain.DiscoveredModel{{ModelID: "native-opus", CanonicalModel: "claude-opus-6", AllotGroup: "fable"}}, 0); err != nil {
		t.Fatal(err)
	}
	models, err = s.ListDiscoveredModels(ctx, acct.Name)
	if err != nil || models[0].CanonicalModel != "claude-opus-6" || models[0].AllotGroup != "fable" {
		t.Fatalf("models after remap = %+v, %v", models, err)
	}

	// The routing policy of profiles round-trips.
	team := &domain.Team{ID: "tm-route", Name: "route-team"}
	if err := s.CreateTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	agent := &domain.Agent{ID: "flow-dev-route", Name: "flow-dev-route", TeamID: team.ID}
	if err := s.CreateAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}
	yes, no := true, false
	routing := domain.RoutingPolicy{CanonicalModel: "claude-opus-5-5", Strategy: domain.RoutingStrategyBalance,
		AvoidColdStart: &no, AllowedAccounts: []string{"b", "a"}, DeniedAccounts: []string{"c"}, AllowOverflow: &yes}
	if err := s.PutAgentProfile(ctx, &domain.AgentProfile{AgentID: agent.ID, ProfileSpec: domain.ProfileSpec{
		Account: acct.Name, Model: "native-opus", Routing: routing}}); err != nil {
		t.Fatal(err)
	}
	ap, err := s.GetAgentProfile(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := ap.Routing
	if r.CanonicalModel != "claude-opus-5-5" || r.Strategy != domain.RoutingStrategyBalance || r.AvoidColdStart == nil || *r.AvoidColdStart ||
		!slices.Equal(r.AllowedAccounts, []string{"b", "a"}) || !slices.Equal(r.DeniedAccounts, []string{"c"}) || r.AllowOverflow == nil || !*r.AllowOverflow {
		t.Fatalf("routing = %+v", r)
	}
	if err := s.PutTeamProfile(ctx, &domain.TeamProfile{TeamID: team.ID, ProfileSpec: domain.ProfileSpec{
		Account: acct.Name, Model: "native-opus"}}); err != nil {
		t.Fatal(err)
	}
	tp, err := s.GetTeamProfile(ctx, team.ID)
	if err != nil || !tp.Routing.IsZero() {
		t.Fatalf("team routing = %+v, %v", tp, err)
	}
}

func TestRoutingCatalog_MigrationDownUp(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	goose.SetBaseFS(embedMigrations)
	if err := goose.SetDialect(gooseDialect); err != nil {
		t.Fatal(err)
	}
	if err := goose.DownTo(s.pool, "migrations", 25); err != nil {
		t.Fatalf("migrate down to 25: %v", err)
	}
	if _, err := s.db.Exec("SELECT tier FROM provider_accounts"); err == nil {
		t.Error("tier still exists after down migration")
	}
	// A row from before the migration.
	now := profileTS(time.Now())
	if _, err := s.db.Exec(profileQ(
		"INSERT INTO provider_accounts (name, kind, credential_ref, created_at, updated_at) VALUES (?, ?, ?, ?, ?)"),
		"claude-work", domain.AccountKindClaudeACP, "claude-work", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(profileQ(
		"INSERT INTO discovered_models (account, model_id, discovered_at, last_seen_at) VALUES (?, ?, ?, ?)"),
		"claude-work", "claude-opus-5-5", now, now); err != nil {
		t.Fatal(err)
	}
	if err := goose.Up(s.pool, "migrations"); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	a, err := s.GetProviderAccount(ctx, "claude-work")
	if err != nil || a.Tier != domain.AccountTierSubscription || !a.Routable || a.AllotProvider != "" || a.AllotAccount != "" {
		t.Fatalf("account after re-up = %+v, %v", a, err)
	}
	if a.EffectiveAllotProvider() != "claude" || a.EffectiveAllotAccount() != "claude-work" {
		t.Fatalf("effective allot = %s/%s", a.EffectiveAllotProvider(), a.EffectiveAllotAccount())
	}
	models, err := s.ListDiscoveredModels(ctx, "claude-work")
	if err != nil || len(models) != 1 || models[0].CanonicalModel != "" || models[0].AllotGroup != "" ||
		models[0].EffectiveCanonicalModel() != "claude-opus-5-5" {
		t.Fatalf("models after re-up = %+v, %v", models, err)
	}
}

func TestPrevProfileKeepsRouting(t *testing.T) {
	yes := true
	spec := &domain.ProfileSpec{Account: "a", Model: "m", Routing: domain.RoutingPolicy{CanonicalModel: "opus", AllowOverflow: &yes}}
	raw, err := encodePrevProfile(spec)
	if err != nil {
		t.Fatal(err)
	}
	var stored rolloutSpec
	if err := json.Unmarshal([]byte(raw.(string)), &stored); err != nil {
		t.Fatal(err)
	}
	got := stored.toSpec()
	if got.Account != "a" || got.Routing.CanonicalModel != "opus" || !got.Routing.OverflowAllowed() {
		t.Fatalf("prev profile = %+v", got)
	}
	raw, _ = encodePrevProfile(&domain.ProfileSpec{Account: "a", Model: "m"})
	if strings.Contains(raw.(string), "routing") {
		t.Errorf("empty routing stored: %s", raw)
	}
}
