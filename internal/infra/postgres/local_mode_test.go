// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func testSeed(id string) *domain.LocalSeed {
	team := &domain.Team{ID: "tm_" + id, Name: "local-workers"}
	return &domain.LocalSeed{
		LocalMode: domain.LocalMode{
			Issuer: "http://issuer", JWKSURL: "http://keys/jwks", Audience: "aud",
			HumanSub: "sub-" + id, WorkerPrefix: "local-worker-", WorkerTeamID: team.ID,
		},
		Team:   team,
		Agents: []*domain.Agent{{ID: "helper", Name: "helper", TeamID: team.ID}},
		Rules:  []domain.PolicyRule{{ID: "pr_" + id, Team: "*", Principals: []string{"sub-" + id}, Capabilities: []string{"*"}}},
		Keys:   []*domain.APIKey{{ID: "ak_" + id, Name: "k", Principal: "flow", KeyPrefix: "hvk_", KeyHash: "hash", Scopes: []string{"agent:manage"}}},
	}
}

func TestImportLocalSeed(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()

	if _, err := s.GetLocalMode(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("GetLocalMode before import: %v", err)
	}
	if done, err := s.PolicyInitialized(ctx); err != nil || done {
		t.Fatalf("PolicyInitialized before import = %v, %v", done, err)
	}

	// The key is written last but one, so its conflict must undo the rest.
	broken := testSeed("1")
	broken.Keys = append(broken.Keys, &domain.APIKey{ID: "ak_other", KeyHash: "hash"})
	if err := s.ImportLocalSeed(ctx, broken); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Fatalf("broken import: %v", err)
	}
	snap, err := s.GetPolicySnapshot(ctx)
	if err != nil || len(snap.Rules) != 0 || snap.Revision != 1 {
		t.Errorf("policy after failed import = %+v, %v", snap, err)
	}
	teams, _ := s.ListTeams(ctx)
	agents, _ := s.ListAgents(ctx, "")
	keys, _ := s.ListAPIKeys(ctx, "")
	if len(teams)+len(agents)+len(keys) != 0 {
		t.Errorf("failed import left %d teams, %d agents, %d keys", len(teams), len(agents), len(keys))
	}
	if done, err := s.PolicyInitialized(ctx); err != nil || done {
		t.Errorf("PolicyInitialized after failed import = %v, %v", done, err)
	}

	seed := testSeed("1")
	if err := s.ImportLocalSeed(ctx, seed); err != nil {
		t.Fatalf("import: %v", err)
	}
	if got, err := s.GetLocalMode(ctx); err != nil || *got != seed.LocalMode {
		t.Errorf("GetLocalMode = %+v, %v", got, err)
	}
	if k, err := s.LookupAPIKeyByHash(ctx, "hash"); err != nil || k.Principal != "flow" || len(k.Scopes) != 1 {
		t.Errorf("seeded key = %+v, %v", k, err)
	}

	// An emptied policy stays initialized.
	if _, err := s.ReplacePolicy(ctx, &domain.PolicySnapshot{}); err != nil {
		t.Fatal(err)
	}
	if done, err := s.PolicyInitialized(ctx); err != nil || !done {
		t.Errorf("PolicyInitialized with an emptied policy = %v, %v", done, err)
	}
	if err := s.ImportLocalSeed(ctx, testSeed("2")); !errors.Is(err, domain.ErrAlreadyInitialized) {
		t.Errorf("second import: %v", err)
	}
}

// TestPolicyInitialized_WithoutSeed covers databases that got their policy by
// other means and then lost it.
func TestPolicyInitialized_WithoutSeed(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if _, err := s.ReplacePolicy(ctx, &domain.PolicySnapshot{}); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportLocalSeed(ctx, testSeed("1")); !errors.Is(err, domain.ErrAlreadyInitialized) {
		t.Errorf("import: %v", err)
	}
}

func TestImportLocalSeed_Concurrent(t *testing.T) {
	s := openPolicyTestStore(t)
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = s.ImportLocalSeed(context.Background(), testSeed("1")) })
	}
	wg.Wait()
	imported := 0
	for _, err := range errs {
		if err == nil {
			imported++
		} else if !errors.Is(err, domain.ErrAlreadyInitialized) {
			t.Errorf("concurrent import: %v", err)
		}
	}
	if imported != 1 {
		t.Errorf("%d imports succeeded, want 1", imported)
	}
}

func TestCreateAPIKeyWithAgent(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	team := &domain.Team{ID: "tm_1", Name: "local-workers"}
	if err := s.CreateTeam(ctx, team); err != nil {
		t.Fatal(err)
	}
	mint := func(agent, hash string) error {
		return s.CreateAPIKeyWithAgent(ctx,
			&domain.APIKey{ID: "ak_" + hash, Name: agent, Principal: agent, KeyHash: hash},
			&domain.Agent{ID: agent, Name: agent, TeamID: team.ID})
	}
	if err := mint("w-1", "a"); err != nil {
		t.Fatalf("new agent: %v", err)
	}
	if err := mint("w-1", "b"); err != nil {
		t.Errorf("existing agent: %v", err)
	}
	if keys, err := s.ListAPIKeys(ctx, "w-1"); err != nil || len(keys) != 2 {
		t.Errorf("keys = %d, %v", len(keys), err)
	}
	// A failed key must not leave its agent behind.
	if err := mint("w-2", "a"); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("duplicate key: %v", err)
	}
	if _, err := s.GetAgent(ctx, "w-2"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("agent of the failed key: %v", err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		wg.Go(func() { errs[i] = mint("w-3", "c"+string(rune('0'+i))) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Errorf("concurrent mints: %v", err)
	}
}
