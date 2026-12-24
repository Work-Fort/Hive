// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/sqlite/wake_specs_test.go.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestAgentWakeSpecStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	if _, err := s.GetAgentWakeSpec(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing spec err = %v", err)
	}
	if err := s.DeleteAgentWakeSpec(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete missing spec err = %v", err)
	}
	w := &domain.AgentWakeSpec{
		AgentID: "a1", NodeURL: "https://node-1:8377", NodeID: "node-1", StateDrive: "a1-state", SecretsDrive: "a1-secrets",
		SecretsDriveReadOnly: true, Drives: []domain.WakeDrive{{ID: "a1-workspace"}, {ID: "cache", ReadOnly: true}},
		Shares: []string{"models"}, Cores: 2, MemoryGiB: 4, RootSize: "10G", Tags: []string{"agent", "dev"},
		Env: map[string]string{"LOG_LEVEL": "info"}, RestartPolicy: "always", MaxIdleMinutes: 30, StoppedTTLSec: 600, UpdatedBy: "kim",
		AllowRoot: true, AllowRootReason: "starts as root",
	}
	if err := s.PutAgentWakeSpec(ctx, w); err != nil {
		t.Fatal(err)
	}
	if w.CreatedAt.IsZero() || w.UpdatedAt.IsZero() {
		t.Errorf("timestamps = %v, %v", w.CreatedAt, w.UpdatedAt)
	}
	got, err := s.GetAgentWakeSpec(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if got.NodeURL != w.NodeURL || got.NodeID != "node-1" || got.StateDrive != "a1-state" || got.SecretsDrive != "a1-secrets" ||
		!got.SecretsDriveReadOnly || !slices.Equal(got.Drives, w.Drives) || !slices.Equal(got.Shares, []string{"models"}) || got.Cores != 2 || got.MemoryGiB != 4 ||
		got.RootSize != "10G" || !slices.Equal(got.Tags, []string{"agent", "dev"}) || !maps.Equal(got.Env, w.Env) ||
		got.RestartPolicy != "always" || got.MaxIdleMinutes != 30 || got.StoppedTTLSec != 600 || got.UpdatedBy != "kim" ||
		!got.AllowRoot || got.AllowRootReason != "starts as root" {
		t.Fatalf("spec = %+v", got)
	}

	// Changing the shares keeps everything else.
	if err := s.SetAgentWakeSpecShares(ctx, "a1", []string{"models", "workfort-auth/work"}, "lee"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAgentWakeSpec(ctx, "a1")
	if !slices.Equal(got.Shares, []string{"models", "workfort-auth/work"}) || got.UpdatedBy != "lee" || got.NodeURL != w.NodeURL ||
		!slices.Equal(got.Drives, w.Drives) || !got.AllowRoot || got.AllowRootReason != "starts as root" ||
		!maps.Equal(got.Env, w.Env) || !got.CreatedAt.Equal(w.CreatedAt) {
		t.Fatalf("spec after a share change = %+v", got)
	}
	if err := s.SetAgentWakeSpecShares(ctx, "a2", nil, "lee"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("shares of a missing spec err = %v", err)
	}

	// Replacing keeps the creation time.
	w2 := &domain.AgentWakeSpec{AgentID: "a1", NodeURL: "https://node-2:8377", Cores: 1, MemoryGiB: 1, Tags: []string{"agent"}, StoppedTTLSec: 60}
	if err := s.PutAgentWakeSpec(ctx, w2); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAgentWakeSpec(ctx, "a1")
	if got.NodeURL != "https://node-2:8377" || got.SecretsDriveReadOnly || got.StateDrive != "" || len(got.Shares) != 0 ||
		got.Drives == nil || len(got.Drives) != 0 || got.AllowRoot || got.AllowRootReason != "" ||
		len(got.Env) != 0 || !got.CreatedAt.Equal(w.CreatedAt) {
		t.Fatalf("replaced spec = %+v (created %v, was %v)", got, got.CreatedAt, w.CreatedAt)
	}

	if err := s.PutAgentWakeSpec(ctx, &domain.AgentWakeSpec{AgentID: "nope", NodeURL: "https://n", Cores: 1, MemoryGiB: 1}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("spec of a missing agent err = %v", err)
	}

	// The VM ID follows a recreated VM, and must stay unique.
	if err := s.SetAgentNexusVMID(ctx, "a1", "vm-new"); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.GetAgent(ctx, "a1"); a.NexusVMID != "vm-new" {
		t.Errorf("nexus_vm_id = %q", a.NexusVMID)
	}
	if err := s.SetAgentNexusVMID(ctx, "a2", "vm-new"); !errors.Is(err, domain.ErrAlreadyExists) {
		t.Errorf("duplicate VM err = %v", err)
	}
	if err := s.SetAgentNexusVMID(ctx, "nope", "vm-x"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing agent err = %v", err)
	}
	if err := s.SetAgentNexusVMID(ctx, "a1", ""); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.GetAgent(ctx, "a1"); a.NexusVMID != "" {
		t.Errorf("nexus_vm_id = %q", a.NexusVMID)
	}

	if err := s.DeleteAgentWakeSpec(ctx, "a1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAgentWakeSpec(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("deleted spec err = %v", err)
	}
	// Deleting the agent deletes its spec.
	if err := s.PutAgentWakeSpec(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAgent(ctx, "a1", domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetAgentWakeSpec(ctx, "a1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("spec of a deleted agent err = %v", err)
	}
}
