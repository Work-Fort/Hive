// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

type blockedStore struct {
	Store
	blocked bool
}

func (s *blockedStore) ReactivationBlocked(context.Context, string) (bool, error) {
	return s.blocked, nil
}

// An agent whose old certificate may still be accepted isn't brought back.
func TestOldCredentialBlocks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	store := &blockedStore{e.svc.Store, true}
	e.svc.Store = store
	off := *e.agent
	off.Switch = domain.AgentSwitch{Enabled: false, Step: domain.SwitchOff}
	if err := store.UpdateAgentSwitch(ctx, off.ID, &off.Switch); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetSwitch(ctx, &off, true, false, "admin"); !errors.Is(err, domain.ErrHasDependencies) {
		t.Errorf("switching on: %v", err)
	}
	if _, err := e.svc.Request(ctx, e.agent, "admin", "test"); !errors.Is(err, domain.ErrHasDependencies) {
		t.Errorf("replacement: %v", err)
	}
	store.blocked = false
	if _, err := e.svc.SetSwitch(ctx, &off, true, false, "admin"); err != nil {
		t.Errorf("switching on afterwards: %v", err)
	}
}
