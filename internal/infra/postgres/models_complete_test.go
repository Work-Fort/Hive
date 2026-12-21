// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/models_complete_test.go.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestCompleteModelReport(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	for _, name := range []string{"claude-work", "claude-other"} {
		if err := s.CreateProviderAccount(ctx, &domain.ProviderAccount{Name: name, Kind: domain.AccountKindClaudeACP, CredentialRef: name}); err != nil {
			t.Fatal(err)
		}
	}
	report := func(acct string, complete bool, ids ...string) error {
		ms := make([]domain.DiscoveredModel, len(ids))
		for i, id := range ids {
			ms[i] = domain.DiscoveredModel{ModelID: id, DisplayName: id}
		}
		_, err := s.ReportDiscoveredModels(ctx, acct, ms, 100, complete)
		return err
	}
	state := func(acct string) map[string]bool {
		t.Helper()
		ms, err := s.ListDiscoveredModels(ctx, acct)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, m := range ms {
			out[m.ModelID] = m.Unavailable()
		}
		return out
	}

	// Additive stays additive.
	if err := report("claude-work", false, "old", "keep"); err != nil {
		t.Fatal(err)
	}
	if err := report("claude-work", false, "keep", "new"); err != nil {
		t.Fatal(err)
	}
	if got := state("claude-work"); len(got) != 3 || got["old"] || got["keep"] || got["new"] {
		t.Fatalf("additive = %v", got)
	}
	if err := report("claude-other", false, "other"); err != nil {
		t.Fatal(err)
	}

	// Complete retires what it leaves out, in this account only.
	if err := report("claude-work", true, "keep", "new"); err != nil {
		t.Fatal(err)
	}
	if got := state("claude-work"); len(got) != 3 || !got["old"] || got["keep"] || got["new"] {
		t.Fatalf("complete = %v", got)
	}
	if got := state("claude-other"); got["other"] {
		t.Fatalf("other account changed: %v", got)
	}
	ms, _ := s.ListDiscoveredModels(ctx, "claude-work")
	var since = ms[0].UnavailableSince
	if ms[0].ModelID != "keep" && ms[0].ModelID != "new" && since == nil {
		t.Fatal("unavailable_since not set")
	}

	// A model that comes back is available again, also through an additive report.
	if err := report("claude-work", false, "old"); err != nil {
		t.Fatal(err)
	}
	if got := state("claude-work"); got["old"] {
		t.Fatalf("old not back: %v", got)
	}

	// Empty complete is refused and changes nothing.
	if err := report("claude-work", true); !errors.Is(err, domain.ErrInvalidProfile) {
		t.Fatalf("empty complete err = %v", err)
	}
	if got := state("claude-work"); got["old"] || got["keep"] || got["new"] {
		t.Fatalf("after refused = %v", got)
	}

	// Two reports at the same time leave one consistent list.
	var wg sync.WaitGroup
	for _, ids := range [][]string{{"a1", "keep"}, {"b1", "keep"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := report("claude-work", true, ids...); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got := state("claude-work")
	available := 0
	for _, gone := range got {
		if !gone {
			available++
		}
	}
	if got["keep"] || available != 2 || len(got) != 5 || (got["a1"] == got["b1"]) {
		t.Fatalf("concurrent = %v", got)
	}
}

func TestCompleteReportKeepsMetadataAndHiddenPresetRoundTrips(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	if err := s.CreateProviderAccount(ctx, &domain.ProviderAccount{Name: "claude-work", Kind: domain.AccountKindClaudeACP, CredentialRef: "claude-work"}); err != nil {
		t.Fatal(err)
	}
	full := domain.DiscoveredModel{ModelID: "m", DisplayName: "M", ContextWindow: 500000,
		MaxContextWindow: new(int64(872000)), AutoCompactTokenLimit: new(int64(320000)), EffectiveContextWindowPercent: new(int32(95)),
		DefaultSettings: map[string]any{"temperature": 0.5}, Features: []string{"vision"}}
	if _, err := s.ReportDiscoveredModels(ctx, "claude-work", []domain.DiscoveredModel{full}, 100, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReportDiscoveredModels(ctx, "claude-work", []domain.DiscoveredModel{{ModelID: "m"}}, 100, true); err != nil {
		t.Fatal(err)
	}
	ms, err := s.ListDiscoveredModels(ctx, "claude-work")
	if err != nil || len(ms) != 1 {
		t.Fatalf("list = %v, %v", ms, err)
	}
	if m := ms[0]; m.DisplayName != "M" || m.ModelContext().GetContextWindow() != 500000 || m.ModelContext().GetMaxContextWindow() != 872000 || m.ModelContext().GetAutoCompactTokenLimit() != 320000 || m.ModelContext().GetEffectiveContextWindowPercent() != 95 || m.DefaultSettings["temperature"] != 0.5 || len(m.Features) != 1 {
		t.Fatalf("complete wiped metadata: %+v", m)
	}
	if _, err := s.ReportDiscoveredModels(ctx, "claude-work", []domain.DiscoveredModel{{ModelID: "m"}}, 100, false); err != nil {
		t.Fatal(err)
	}
	if ms, _ = s.ListDiscoveredModels(ctx, "claude-work"); ms[0].DisplayName != "" || ms[0].ModelContext() != nil {
		t.Fatalf("additive kept metadata: %+v", ms[0])
	}

	p := &domain.ModelPreset{Name: "hide", ModelPattern: "m", Priority: 100, Hidden: true}
	if err := s.CreateModelPreset(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetModelPreset(ctx, "hide")
	if err != nil || !got.Hidden {
		t.Fatalf("created = %+v, %v", got, err)
	}
	got.Hidden = false
	if err := s.UpdateModelPreset(ctx, got); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetModelPreset(ctx, "hide"); got.Hidden {
		t.Fatal("still hidden after update")
	}
}

func TestPresetHiddenSince(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	p := &domain.ModelPreset{Name: "hide", ProviderPattern: "*", ModelPattern: "m-*", Priority: 1, Settings: map[string]any{}}
	if err := s.CreateModelPreset(ctx, p); err != nil {
		t.Fatal(err)
	}
	get := func() *domain.ModelPreset {
		t.Helper()
		got, err := s.GetModelPreset(ctx, "hide")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := get(); got.Hidden || got.HiddenSince != nil {
		t.Fatalf("new = %+v", got)
	}
	// Switching hidden on sets it; other edits keep it.
	p = get()
	p.Hidden = true
	if err := s.UpdateModelPreset(ctx, p); err != nil {
		t.Fatal(err)
	}
	first := get()
	if first.HiddenSince == nil {
		t.Fatal("hidden_since not set")
	}
	time.Sleep(5 * time.Millisecond)
	p = get()
	p.Description = "edited"
	if err := s.UpdateModelPreset(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.HiddenSince == nil || !got.HiddenSince.Equal(*first.HiddenSince) {
		t.Fatalf("edit moved hidden_since: %v vs %v", got.HiddenSince, first.HiddenSince)
	}
	// Switching it off clears; on again sets a new one.
	p = get()
	p.Hidden = false
	if err := s.UpdateModelPreset(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.HiddenSince != nil {
		t.Fatalf("not cleared: %v", got.HiddenSince)
	}
	time.Sleep(5 * time.Millisecond)
	p = get()
	p.Hidden = true
	if err := s.UpdateModelPreset(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.HiddenSince == nil || !got.HiddenSince.After(*first.HiddenSince) {
		t.Fatalf("not renewed: %v", got.HiddenSince)
	}
	// Created hidden.
	h := &domain.ModelPreset{Name: "born", ProviderPattern: "*", ModelPattern: "x", Priority: 1, Hidden: true, Settings: map[string]any{}}
	if err := s.CreateModelPreset(ctx, h); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetModelPreset(ctx, "born"); got == nil || got.HiddenSince == nil {
		t.Fatalf("born hidden = %+v", got)
	}
}
