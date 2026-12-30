// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// checkTeamHistory checks that the history of s has exactly the teams ids, in
// that order, with valid digests, and that its end matches the directory.
func checkTeamHistory(t *testing.T, s *Store, ids []string) {
	t.Helper()
	ctx := context.Background()
	dir, err := s.GetTeamDirectory(ctx)
	mustDo(t, err)
	digest := domain.TeamHistoryGenesis(dir.Epoch)
	for i := range len(ids) + 1 {
		if i > 0 {
			digest = domain.NextTeamHistoryDigest(digest, int64(i), ids[i-1])
		}
		c, err := s.GetTeamCreationCheckpoint(ctx, int64(i))
		mustDo(t, err)
		if want := (domain.TeamCreationCheckpoint{
			Epoch: dir.Epoch, Watermark: int64(len(ids)), WatermarkDigest: dir.CreationDigest, Seq: int64(i), Digest: digest,
		}); *c != want {
			t.Errorf("checkpoint %d = %+v, want %+v", i, *c, want)
		}
	}
	if dir.CreationWatermark != int64(len(ids)) || dir.CreationDigest != digest {
		t.Errorf("directory ends at %d %s, want %d %s", dir.CreationWatermark, dir.CreationDigest, len(ids), digest)
	}
	if _, err := s.GetTeamCreationCheckpoint(ctx, int64(len(ids))+1); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("checkpoint after the end: err = %v, want ErrNotFound", err)
	}
}

func TestTeamCreationHashChainConcurrent(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	const n = 24
	teams := make([]*domain.Team, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		// Every third create fails on the name: that must not leave a gap.
		name := fmt.Sprintf("team-%d", i)
		if i%3 == 2 {
			name = "taken"
		}
		teams[i] = &domain.Team{ID: fmt.Sprintf("tm_%d", i), Name: name}
	}
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_first", Name: "taken"}))
	for i := range n {
		wg.Go(func() { errs[i] = s.CreateTeam(ctx, teams[i]) })
	}
	wg.Wait()

	ids := make([]string, 1+n-n/3)
	ids[0] = "tm_first"
	for i, team := range teams {
		if i%3 == 2 {
			if !errors.Is(errs[i], domain.ErrAlreadyExists) {
				t.Errorf("create %s: err = %v, want ErrAlreadyExists", team.ID, errs[i])
			}
			continue
		}
		mustDo(t, errs[i])
		if team.CreatedSeq < 2 || team.CreatedSeq > int64(len(ids)) || ids[team.CreatedSeq-1] != "" {
			t.Fatalf("team %s has number %d: not contiguous", team.ID, team.CreatedSeq)
		}
		ids[team.CreatedSeq-1] = team.ID
		got, err := s.GetTeam(ctx, team.ID)
		mustDo(t, err)
		if got.CreatedSeq != team.CreatedSeq || got.CreationHistoryDigest != team.CreationHistoryDigest {
			t.Errorf("stored %d %s, want %d %s", got.CreatedSeq, got.CreationHistoryDigest, team.CreatedSeq, team.CreationHistoryDigest)
		}
	}
	checkTeamHistory(t, s, ids)
}

// Migration 071 numbers the teams that exist, deleted ones included, by
// created_at and then ID, and new teams go on from there.
func TestTeamCreationHistoryBackfill(t *testing.T) {
	s := openPolicyTestStore(t)
	ctx := context.Background()
	mustDo(t, migrateDownTo(s, 70))
	for _, row := range []struct{ id, created string }{
		{"tm_c", "2026-01-02 00:00:00"}, {"tm_b", "2026-01-02 00:00:00"}, {"tm_a", "2026-01-03 00:00:00"}, {"tm_z", "2026-01-01 00:00:00"},
	} {
		_, err := s.pool.Exec(policySQL("INSERT INTO teams (id, name, slug, display_name, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)"),
			row.id, row.id, "slug-"+row.id[3:], row.id, row.created, row.created)
		mustDo(t, err)
	}
	_, err := s.pool.Exec("UPDATE teams SET deleted_at = created_at WHERE id = 'tm_b'")
	mustDo(t, err)
	// Rows that refer to a team must not get in the way of the migration.
	_, err = s.pool.Exec("INSERT INTO agents (id, name, team_id) VALUES ('a1', 'a1', 'tm_c')")
	mustDo(t, err)
	var before, after int64
	mustDo(t, s.pool.QueryRow("SELECT revision FROM directory_meta").Scan(&before))

	mustDo(t, migrateUp(s))
	mustDo(t, s.pool.QueryRow("SELECT revision FROM directory_meta").Scan(&after))
	if after <= before {
		t.Errorf("revision %d after the migration, %d before: an old ETag would still match", after, before)
	}
	ids := []string{"tm_z", "tm_b", "tm_c", "tm_a"}
	checkTeamHistory(t, s, ids)
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_new", Name: "new"}))
	checkTeamHistory(t, s, append(ids, "tm_new"))
}

func TestTeamCreationHistoryBackfillEmpty(t *testing.T) {
	s := openPolicyTestStore(t)
	mustDo(t, migrateDownTo(s, 70), migrateUp(s))
	checkTeamHistory(t, s, nil)
}
