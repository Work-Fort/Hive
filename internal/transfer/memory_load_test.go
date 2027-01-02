// SPDX-License-Identifier: Apache-2.0
package transfer_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/transfer"
)

// setLoad changes only the load of document id.
func setLoad(t *testing.T, s domain.Store, id string, load domain.DocumentLoad) {
	t.Helper()
	d, err := s.GetDocument(context.Background(), id)
	must(t, err)
	must(t, errOf(s.UpdateDocument(context.Background(), id, domain.DocumentUpdate{Title: d.Title, Content: d.Content, Load: load}, domain.ActorNamed("test"))))
}

// TestMemoryLoad_RoundTrip checks that export and import keep the load of
// memory documents, and that upserts apply it.
func TestMemoryLoad_RoundTrip(t *testing.T) {
	for _, mode := range []string{"db", "rest"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			dataSource := func(s domain.Store) transfer.DataSource {
				if mode == "rest" {
					return restSource(t, s)
				}
				return transfer.NewDBDataSource(s)
			}
			src := openMem(t)
			seedProjectsMemory(t, src)
			setLoad(t, src, "d_proj", domain.DocumentLoadReference)
			setLoad(t, src, "d_mem", domain.DocumentLoadReference)

			dir := t.TempDir()
			_, err := transfer.Export(ctx, dataSource(src), dir)
			must(t, err)
			b, err := os.ReadFile(filepath.Join(dir, "documents", "project-hive--architecture.md"))
			must(t, err)
			if !strings.Contains(string(b), "load: reference") {
				t.Errorf("reference document file lacks its load:\n%s", b)
			}
			b, err = os.ReadFile(filepath.Join(dir, "documents", "org--rules.md"))
			must(t, err)
			if strings.Contains(string(b), "load:") {
				t.Errorf("always document file names a load:\n%s", b)
			}

			wantLoads := func(dst domain.Store, want map[string]domain.DocumentLoad) {
				t.Helper()
				docs := docsByTitle(t, dst)
				for title, load := range want {
					if d := docs[title]; d == nil || d.Load != load {
						t.Errorf("%s = %+v, want load %s", title, d, load)
					}
				}
			}
			dst := openMem(t)
			ds := dataSource(dst)
			_, err = transfer.Import(ctx, ds, dir, transfer.ImportOptions{})
			must(t, err)
			want := map[string]domain.DocumentLoad{
				"Rules": domain.DocumentLoadAlways, "Conventions": domain.DocumentLoadAlways,
				"Architecture": domain.DocumentLoadReference, "Notes": domain.DocumentLoadReference,
			}
			wantLoads(dst, want)

			// Upserts apply the file's load, also back to always.
			docs := docsByTitle(t, dst)
			setLoad(t, dst, docs["Architecture"].ID, domain.DocumentLoadAlways)
			setLoad(t, dst, docs["Rules"].ID, domain.DocumentLoadReference)
			_, err = transfer.Import(ctx, ds, dir, transfer.ImportOptions{Upsert: true})
			must(t, err)
			wantLoads(dst, want)

			// Each import recorded one version per document it changed. Through
			// the API the history names the caller, not the import.
			action, by := "import", "import"
			if mode == "rest" {
				action, by = "", "root-admin"
			}
			for title, versions := range map[string]int{"Rules": 3, "Conventions": 1, "Architecture": 3, "Notes": 1} {
				revs, err := dst.ListDocumentRevisions(ctx, docs[title].ID, 0, 10)
				must(t, err)
				if len(revs) != versions {
					t.Errorf("%s has %d versions, want %d", title, len(revs), versions)
					continue
				}
				first, last := revs[len(revs)-1], revs[0]
				if first.Actor != by || last.Actor != by || (action != "" && (string(first.Action) != action || string(last.Action) != action)) {
					t.Errorf("%s: first %+v, last %+v", title, first, last)
				}
			}
		})
	}
}
