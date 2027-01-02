// SPDX-License-Identifier: Apache-2.0
package sqlite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// A purged secret must be gone from the database file and its write-ahead log,
// also from the search index, which keeps its own copy of every word.
func TestPurgeRemovesTextFromDatabaseFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hive.db")
	s, err := Open(path)
	mustDo(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()
	seedRevisionOwners(t, s)
	ann := domain.ActorNamed("ann")

	const secret = "zqxjwvkpurgedsecret"
	mustDo(t, s.CreateDocument(ctx, &domain.Document{ID: "doc", Kind: domain.DocumentKindTeamMemory, TeamID: "t2", Title: "T", Content: "key " + secret + " end"}, ann))
	mustDo(t, errOf(s.UpdateTeamMemory(ctx, "t2", "doc", domain.DocumentUpdate{Title: "T", Content: "clean"}, ann)))

	found := func() (in []string) {
		for _, suffix := range []string{"", "-wal"} {
			data, err := os.ReadFile(path + suffix)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			// Without its first letters: the index shares prefixes between words.
			if bytes.Contains(data, []byte(secret[3:])) {
				in = append(in, "hive.db"+suffix)
			}
		}
		return in
	}
	if len(found()) == 0 {
		t.Fatal("the test does not see the text before the purge")
	}
	res, err := s.PurgeDocumentRevisions(ctx, domain.PurgeTarget{Kind: domain.PurgeDocument, ID: "doc"}, domain.PurgeRule{Revisions: []int{1}}, ann, false)
	if err != nil || res.Revisions != 1 {
		t.Fatalf("purge = %+v, %v", res, err)
	}
	if in := found(); len(in) > 0 {
		t.Errorf("purged text is still in %v", in)
	}
}
