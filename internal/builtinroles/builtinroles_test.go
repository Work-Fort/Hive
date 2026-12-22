// SPDX-License-Identifier: Apache-2.0
package builtinroles_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/builtinroles"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
)

func newStore(t *testing.T) domain.Store {
	t.Helper()
	store, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func roleDocs(t *testing.T, store domain.Store, roleID string) map[string]*domain.Document {
	t.Helper()
	docs, err := store.ListRoleDocuments(context.Background(), roleID)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]*domain.Document, len(docs))
	for _, d := range docs {
		out[d.Title] = d
	}
	return out
}

func TestAll_OnboardingBundle(t *testing.T) {
	roles := builtinroles.All()
	if len(roles) != 1 || roles[0].Name != builtinroles.OnboardingRole || roles[0].Version < 1 {
		t.Fatalf("All() = %+v", roles)
	}
	content := roles[0].Documents[0].Content
	for _, want := range []string{"#general", "sharkfin ask", "skills list", "Fort Guide", "Retire", "no Docker socket"} {
		if !strings.Contains(content, want) {
			t.Errorf("onboarding bundle lacks %q", want)
		}
	}
}

func TestEnsure_CreatesOnStartAndIsIdempotent(t *testing.T) {
	store, ctx := newStore(t), context.Background()
	for range 2 {
		if err := builtinroles.Ensure(ctx, store, builtinroles.All()); err != nil {
			t.Fatalf("ensure: %v", err)
		}
	}
	r, err := store.LookupRoleByName(ctx, builtinroles.OnboardingRole)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Builtin || r.BuiltinVersion != builtinroles.All()[0].Version {
		t.Errorf("role = %+v", r)
	}
	if docs := roleDocs(t, store, r.ID); len(docs) != 1 || docs["Onboarding instructions"] == nil {
		t.Errorf("docs = %+v", docs)
	}
}

func TestEnsure_UpgradesInPlace(t *testing.T) {
	store, ctx := newStore(t), context.Background()
	v1 := []builtinroles.Role{{Name: "guide", Version: 1, Documents: []builtinroles.Document{
		{Title: "Main", Content: "old"}, {Title: "Dropped", Content: "gone in v2"},
	}}}
	if err := builtinroles.Ensure(ctx, store, v1); err != nil {
		t.Fatal(err)
	}
	r1, _ := store.LookupRoleByName(ctx, "guide")
	v1Docs := roleDocs(t, store, r1.ID)
	main1 := v1Docs["Main"]

	// A child role survives the upgrade.
	child := &domain.Role{ID: "rl_child", Name: "my-guide", ParentID: r1.ID}
	if err := store.CreateRole(ctx, child); err != nil {
		t.Fatal(err)
	}

	v2 := []builtinroles.Role{{Name: "guide", Version: 2, Documents: []builtinroles.Document{
		{Title: "Main", Content: "new"}, {Title: "Added", Content: "fresh"},
	}}}
	if err := builtinroles.Ensure(ctx, store, v2); err != nil {
		t.Fatal(err)
	}
	r2, _ := store.LookupRoleByName(ctx, "guide")
	if r2.ID != r1.ID || r2.BuiltinVersion != 2 || !r2.Builtin {
		t.Errorf("upgraded role = %+v, want same ID %s at v2", r2, r1.ID)
	}
	docs := roleDocs(t, store, r2.ID)
	if len(docs) != 2 || docs["Main"].Content != "new" || docs["Main"].ID != main1.ID || docs["Added"].Content != "fresh" {
		t.Errorf("docs after upgrade = %+v", docs)
	}

	// Every change is in the history, made by Hive itself.
	dropped := v1Docs["Dropped"]
	for id, want := range map[string]string{main1.ID: "update create", dropped.ID: "delete create", docs["Added"].ID: "create"} {
		revs, err := store.ListDocumentRevisions(ctx, id, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range revs {
			got = append(got, string(r.Action))
			if r.Actor != "system" {
				t.Errorf("revision by %s: %+v", r.Actor, r)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("revisions of %s = %v, want %s", id, got, want)
		}
	}

	// An older binary (downgrade) leaves the newer role alone.
	if err := builtinroles.Ensure(ctx, store, v1); err != nil {
		t.Fatal(err)
	}
	if docs := roleDocs(t, store, r2.ID); docs["Main"].Content != "new" {
		t.Errorf("downgrade changed docs: %+v", docs)
	}

	// The child still inherits from the built-in role.
	chain, err := store.GetRoleChain(ctx, child.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(chain) != 2 || chain[1].ID != r1.ID || !chain[1].Builtin {
		t.Errorf("chain = %+v", chain)
	}
}

func TestEnsure_LeavesOperatorRoleWithSameName(t *testing.T) {
	store, ctx := newStore(t), context.Background()
	if err := store.CreateRole(ctx, &domain.Role{ID: "rl_op", Name: builtinroles.OnboardingRole}); err != nil {
		t.Fatal(err)
	}
	if err := builtinroles.Ensure(ctx, store, builtinroles.All()); err != nil {
		t.Fatal(err)
	}
	r, _ := store.GetRole(ctx, "rl_op")
	if r.Builtin {
		t.Errorf("operator role was taken over: %+v", r)
	}
	if docs := roleDocs(t, store, "rl_op"); len(docs) != 0 {
		t.Errorf("operator role got docs: %+v", docs)
	}
}

// failDocs fails CreateDocument while fail is set.
type failDocs struct {
	domain.Store
	fail bool
}

func (f *failDocs) CreateDocument(ctx context.Context, d *domain.Document, actor domain.Actor) error {
	if f.fail {
		return errors.New("disk full")
	}
	return f.Store.CreateDocument(ctx, d, actor)
}

func TestEnsure_RetriesAFailedFirstSync(t *testing.T) {
	ctx := context.Background()
	store := &failDocs{Store: newStore(t), fail: true}
	if err := builtinroles.Ensure(ctx, store, builtinroles.All()); err == nil {
		t.Fatal("ensure succeeded although documents could not be created")
	}
	r, err := store.LookupRoleByName(ctx, builtinroles.OnboardingRole)
	if err != nil {
		t.Fatal(err)
	}
	if r.BuiltinVersion != 0 {
		t.Fatalf("version recorded before the documents were in: %+v", r)
	}
	store.fail = false
	if err := builtinroles.Ensure(ctx, store, builtinroles.All()); err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if docs := roleDocs(t, store, r.ID); docs["Onboarding instructions"] == nil {
		t.Errorf("documents not synced on retry: %+v", docs)
	}
}

// raceStore reports the role missing once, as if another daemon created it
// between the lookup and the create.
type raceStore struct {
	domain.Store
	missed bool
}

func (r *raceStore) LookupRoleByName(ctx context.Context, name string) (*domain.Role, error) {
	if !r.missed {
		r.missed = true
		return nil, domain.ErrNotFound
	}
	return r.Store.LookupRoleByName(ctx, name)
}

func TestEnsure_ToleratesConcurrentCreate(t *testing.T) {
	ctx := context.Background()
	base := newStore(t)
	if err := builtinroles.Ensure(ctx, base, builtinroles.All()); err != nil {
		t.Fatal(err)
	}
	if err := builtinroles.Ensure(ctx, &raceStore{Store: base}, builtinroles.All()); err != nil {
		t.Fatalf("ensure after a concurrent create: %v", err)
	}
}
