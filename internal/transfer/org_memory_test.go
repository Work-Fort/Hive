// SPDX-License-Identifier: Apache-2.0
package transfer_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/transfer"
)

// An export and import must not give a tester team organization memory.
func TestTeamOrgMemory_ExportImport(t *testing.T) {
	ctx := context.Background()
	src := openMem(t)
	must(t, src.CreateTeam(ctx, &domain.Team{ID: "t_a", Name: "testers", OrgMemory: domain.OrgMemoryNone}))
	must(t, src.CreateTeam(ctx, &domain.Team{ID: "t_b", Name: "dev"}))
	dir := t.TempDir()
	_, err := transfer.Export(ctx, transfer.NewDBDataSource(src), dir)
	must(t, err)

	dst := openMem(t)
	check := func(when string, testers, dev domain.OrgMemoryMode) {
		t.Helper()
		for name, want := range map[string]domain.OrgMemoryMode{"testers": testers, "dev": dev} {
			team, err := dst.LookupTeamByName(ctx, name)
			must(t, err)
			if team.OrgMemory != want {
				t.Errorf("%s: org_memory of %s = %q, want %q", when, name, team.OrgMemory, want)
			}
		}
	}
	_, err = transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{})
	must(t, err)
	check("import", domain.OrgMemoryNone, domain.OrgMemoryFull)

	// A file of an older export says nothing about it.
	old := t.TempDir()
	for _, name := range []string{"testers", "dev"} {
		writeFile(t, filepath.Join(old, "teams", name+".yaml"), "name: "+name+"\n")
	}
	_, err = transfer.Import(ctx, transfer.NewDBDataSource(dst), old, transfer.ImportOptions{Upsert: true})
	must(t, err)
	check("older export", domain.OrgMemoryNone, domain.OrgMemoryFull)

	full := domain.OrgMemoryFull
	team, err := dst.LookupTeamByName(ctx, "testers")
	must(t, err)
	must(t, dst.UpdateTeam(ctx, team.ID, domain.TeamUpdate{OrgMemory: &full}))
	_, err = transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{Upsert: true})
	must(t, err)
	check("upsert", domain.OrgMemoryNone, domain.OrgMemoryFull)
}

// A server that ignores org_memory stops the import.
func TestTeamOrgMemory_OlderServer(t *testing.T) {
	for _, answer := range []string{"", `,"org_memory":"full"`, `,"org_memory":"none"`} {
		var asked map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method != http.MethodGet {
				_ = json.NewDecoder(r.Body).Decode(&asked)
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusCreated)
				}
			}
			_, _ = io.WriteString(w, `{"ID":"tm_1","Name":"testers"`+answer+`}`)
		}))
		t.Cleanup(srv.Close)
		dst := transfer.NewRESTDataSource(client.New(srv.URL, ""))
		mode := domain.OrgMemoryNone
		for what, err := range map[string]error{
			"create": dst.CreateTeam(context.Background(), &domain.Team{Name: "testers", OrgMemory: mode}),
			"update": dst.UpdateTeam(context.Background(), "tm_1", domain.TeamUpdate{OrgMemory: &mode}),
		} {
			if ok := strings.Contains(answer, "none"); (err == nil) != ok {
				t.Errorf("%s answered %q: %v", what, answer, err)
			}
		}
		if asked["org_memory"] != "none" {
			t.Errorf("sent %v", asked)
		}
	}
}
