// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

// stoppingSource ends the provider's context while it reads a new revision, as
// a shutdown does.
type stoppingSource struct {
	stop  context.CancelFunc
	reads int
}

func (s *stoppingSource) GetPolicyRevision(context.Context) (int64, error) { return 2, nil }

func (s *stoppingSource) GetPolicySnapshot(ctx context.Context) (*domain.PolicySnapshot, error) {
	s.reads++
	if s.reads == 1 {
		return &domain.PolicySnapshot{Revision: 1}, nil
	}
	s.stop()
	return nil, ctx.Err()
}

func TestDBProviderShutdownIsNoFailure(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Default()
	log.SetDefault(log.New(&logs))
	t.Cleanup(func() { log.SetDefault(previous) })

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	src := &stoppingSource{stop: stop}
	d, err := NewDBProvider(ctx, src, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	<-d.doneCh
	// A tick that is due together with the shutdown may read once more.
	if src.reads < 2 {
		t.Error("the shutdown interrupted no refresh")
	}
	if logs.Len() != 0 {
		t.Errorf("log: %s", logs.String())
	}
}
