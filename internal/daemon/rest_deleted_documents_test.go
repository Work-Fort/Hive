// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestREST_ListDeletedDocuments(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		ctx := context.Background()
		for _, err := range []error{
			store.CreateRole(ctx, &domain.Role{ID: "r1", Name: "dev"}),
			store.CreateTeam(ctx, &domain.Team{ID: "t2", Name: "team-b"}),
			store.CreateAgent(ctx, &domain.Agent{ID: "temp", Name: "temp", TeamID: e.teamA.ID}),
		} {
			if err != nil {
				t.Fatal(err)
			}
		}
		e.grant("carol", "team-a", "memory:read", "team:read")
		list := func(tok, query string) deletedListResponse {
			t.Helper()
			return decode[deletedListResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/documents/deleted"+query, tok, nil))
		}
		ids := func(r deletedListResponse) []string {
			var out []string
			for _, d := range r.Documents {
				out = append(out, d.DocumentID)
			}
			return out
		}
		made := func(path string) string {
			d := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, path, "root-tok", map[string]any{"title": "T", "content": "v1"}))
			return d.ID
		}
		del := func(id string) {
			e.expect(http.StatusNoContent, http.MethodDelete, "/v1/documents/"+id, "root-tok", nil)
		}

		live := made("/v1/teams/" + e.teamA.ID + "/memory")
		if got := list("root-tok", ""); len(got.Documents) != 0 {
			t.Fatalf("nothing deleted yet: %+v", got)
		}
		teamDoc, agentDoc, orgDoc, roleDoc := made("/v1/teams/"+e.teamA.ID+"/memory"), made("/v1/agents/temp/memory"), made("/v1/org/memory"), made("/v1/roles/r1/documents")
		goneDoc := made("/v1/teams/t2/memory")
		for _, id := range []string{teamDoc, agentDoc, orgDoc, roleDoc, goneDoc} {
			del(id)
		}
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/teams/t2", "root-tok", nil)

		all := list("root-tok", "")
		if len(all.Documents) != 5 || slices.Contains(ids(all), live) || all.NextCursor != 0 {
			t.Errorf("root sees %v (live %s)", ids(all), live)
		}
		for _, d := range all.Documents {
			wantOwner := d.DocumentID != goneDoc
			if d.OwnerExists != wantOwner || d.Title != "T" || d.DeletedBy != "root-admin" || d.Number != 2 || d.DeletedAt.IsZero() {
				t.Errorf("entry = %+v", d)
			}
		}
		// Filters.
		if got := ids(list("root-tok", "?level=team&owner="+e.teamA.ID)); !slices.Equal(got, []string{teamDoc}) {
			t.Errorf("team filter = %v", got)
		}
		if got := ids(list("root-tok", "?level=agent")); !slices.Equal(got, []string{agentDoc}) {
			t.Errorf("agent filter = %v", got)
		}
		// Paging: two per page reaches all five exactly once.
		var paged []string
		cursor := 0
		for i := 0; i < 5; i++ {
			p := list("root-tok", fmt.Sprintf("?limit=2&cursor=%d", cursor))
			paged = append(paged, ids(p)...)
			if p.NextCursor == 0 {
				break
			}
			cursor = p.NextCursor
		}
		slices.Sort(paged)
		want := ids(all)
		slices.Sort(want)
		if !slices.Equal(paged, want) {
			t.Errorf("paged = %v, want %v", paged, want)
		}
		// carol reads the memory of team A and its agents; the document whose owner is gone needs policy:manage.
		if got := ids(list("carol-tok", "")); len(got) != 2 || !slices.Contains(got, teamDoc) || !slices.Contains(got, agentDoc) {
			t.Errorf("carol sees %v", got)
		}
		// A reader without any grant sees none, and is not refused.
		if got := list("reader-tok", ""); len(got.Documents) != 0 {
			t.Errorf("reader sees %v", ids(got))
		}
		e.grant("rita", "*", "policy:manage")
		if got := ids(list("reader-tok", "")); len(got) != 1 || slices.Contains(got, teamDoc) || slices.Contains(got, agentDoc) {
			t.Errorf("a policy:manage caller sees %v, want only the document whose owner is gone", got)
		}
		// Restoring brings it out of the list.
		e.expect(http.StatusOK, http.MethodPost, "/v1/documents/"+teamDoc+"/revisions/1/restore", "root-tok", nil)
		if got := ids(list("root-tok", "")); slices.Contains(got, teamDoc) || len(got) != 4 {
			t.Errorf("after restore = %v", got)
		}
	})
}
