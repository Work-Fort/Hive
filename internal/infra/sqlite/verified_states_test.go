// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/verified_states_test.go.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestAgentVerifiedStateStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	if _, err := s.GetAgentVerifiedState(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing state err = %v", err)
	}
	// Without a baseline, Hive's image and recovery attempts are not tracked.
	if err := s.RecordAgentManagedImage(ctx, "a1", "img:x"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAgentRecoveryAttempt(ctx, "a1", "k", "rp_1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAgentVerifiedState(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("state created by a side update: %v", err)
	}

	spec := &domain.ProfileSpec{Account: "acct", Model: "m1", Settings: map[string]any{"effort": "high"}, UpdatedBy: "kim"}
	st := &domain.AgentVerifiedState{
		AgentID: "a1", VerifiedImage: "img:v1", LastManagedImage: "img:v1", VerifiedProfile: spec, VerifiedProfileSaved: true,
		VerifiedProfileRevision: 4, VerifiedProfileHash: domain.OwnProfileHash(spec), VerifiedActor: "kim",
		VerifiedSource: domain.VerifiedSourceReplacement,
	}
	if err := s.UpsertAgentVerifiedState(ctx, st); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAgentVerifiedState(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if got.VerifiedImage != "img:v1" || got.LastManagedImage != "img:v1" || !got.VerifiedProfileSaved || got.VerifiedProfileRevision != 4 ||
		got.VerifiedProfile == nil || got.VerifiedProfile.Account != "acct" || got.VerifiedProfile.Settings["effort"] != "high" ||
		got.VerifiedProfileHash != domain.OwnProfileHash(got.VerifiedProfile) || got.VerifiedActor != "kim" ||
		got.VerifiedSource != "replacement" || got.VerifiedAt.IsZero() || !got.LastRecoveryAt.IsZero() {
		t.Fatalf("state = %+v", got)
	}

	if err := s.RecordAgentManagedImage(ctx, "a1", "img:v2"); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Truncate(time.Second)
	if err := s.RecordAgentRecoveryAttempt(ctx, "a1", "img=img:v2|prof=|rev=5", "rp_9", at); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAgentVerifiedState(ctx, "a1")
	if got.VerifiedImage != "img:v1" || got.LastManagedImage != "img:v2" || got.LastRecoveryKey != "img=img:v2|prof=|rev=5" ||
		got.LastRecoveryReplacementID != "rp_9" || !got.LastRecoveryAt.Equal(at) {
		t.Fatalf("after updates = %+v", got)
	}

	// A new baseline without an own profile clears the recovery key.
	if err := s.UpsertAgentVerifiedState(ctx, &domain.AgentVerifiedState{
		AgentID: "a1", VerifiedImage: "img:v3", LastManagedImage: "img:v3", VerifiedProfileSaved: true, VerifiedSource: "external",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAgentVerifiedState(ctx, "a1")
	if got.VerifiedImage != "img:v3" || got.VerifiedProfile != nil || got.VerifiedProfileHash != "" || got.LastRecoveryKey != "" ||
		got.LastRecoveryReplacementID != "rp_9" || got.VerifiedSource != "external" {
		t.Fatalf("new baseline = %+v", got)
	}

	if err := s.UpsertAgentVerifiedState(ctx, &domain.AgentVerifiedState{AgentID: "nope"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown agent err = %v", err)
	}
	if err := s.DeleteAgent(ctx, "a1", domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAgentVerifiedState(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("state survived the agent: %v", err)
	}
}
