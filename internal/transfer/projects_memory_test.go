// SPDX-License-Identifier: Apache-2.0
package transfer_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
	"github.com/Work-Fort/Hive/internal/transfer"
)

type tokenValidator map[string]hiveauth.Identity

func (m tokenValidator) Validate(_ context.Context, token string) (hiveauth.Identity, error) {
	id, ok := m[token]
	if !ok {
		return hiveauth.Identity{}, hiveauth.ErrInvalidToken
	}
	return id, nil
}

// restSource serves store over the Hive REST API, as a bootstrap admin.
func restSource(t *testing.T, store domain.Store) transfer.DataSource {
	t.Helper()
	ctx := context.Background()
	prov, err := policy.NewDBProvider(ctx, store, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(prov.Close)
	health := daemon.NewHealthService()
	srv := daemon.NewServer(daemon.ServerConfig{
		OIDCValidator:   tokenValidator{"root-tok": {Subject: "sub-root", Username: "root-admin", AuthMethod: "oidc"}},
		Policy:          prov,
		BootstrapAdmins: []string{"root-admin"},
		Health:          health,
		Store:           store,
		Provisioning:    daemon.NewProvisioningService(store, health, 10),
	})
	ts := httptest.NewServer(srv.Handler)
	t.Cleanup(ts.Close)
	return transfer.NewRESTDataSource(client.New(ts.URL, "root-tok"))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// seedProjectsMemory stores two teams with a project each, agents with and
// without a project, and every kind of shared memory.
func seedProjectsMemory(t *testing.T, s domain.Store) {
	t.Helper()
	ctx := context.Background()
	must(t, s.CreateTeam(ctx, &domain.Team{ID: "t_a", Name: "alpha"}))
	must(t, s.CreateTeam(ctx, &domain.Team{ID: "t_b", Name: "beta"}))
	must(t, s.CreateProject(ctx, &domain.Project{ID: "p_hive", Name: "hive", TeamID: "t_a"}))
	must(t, s.CreateProject(ctx, &domain.Project{ID: "p_nexus", Name: "nexus", TeamID: "t_b"}))
	must(t, s.CreateAgent(ctx, &domain.Agent{ID: "ag_dev", Name: "hive-dev", TeamID: "t_a", Project: "hive"}))
	must(t, s.CreateAgent(ctx, &domain.Agent{ID: "ag_loner", Name: "loner", TeamID: "t_b"}))
	for _, d := range []*domain.Document{
		{ID: "d_org", Kind: domain.DocumentKindOrgMemory, Title: "Rules", Content: "be kind", AuthorID: "kaz", UpdatedBy: "kaz"},
		{ID: "d_team", Kind: domain.DocumentKindTeamMemory, Title: "Conventions", Content: "tabs", TeamID: "t_a", AuthorID: "alice", UpdatedBy: "bob"},
		{ID: "d_proj", Kind: domain.DocumentKindProjectMemory, Title: "Architecture", Content: "hexagonal", ProjectID: "p_hive", AuthorID: "hive-dev", UpdatedBy: "hive-dev"},
		{ID: "d_mem", Kind: domain.DocumentKindMemory, Title: "Notes", Content: "mine", AgentID: "ag_dev"},
	} {
		must(t, s.CreateDocument(ctx, d, domain.ActorNamed("test")))
	}
}

// docsByTitle lists every shared memory document of dst and the agent memory
// of hive-dev, by title.
func docsByTitle(t *testing.T, s domain.Store) map[string]*domain.Document {
	t.Helper()
	ctx := context.Background()
	out := map[string]*domain.Document{}
	add := func(docs []*domain.Document, err error) {
		t.Helper()
		must(t, err)
		for _, d := range docs {
			if _, dup := out[d.Title]; dup {
				t.Errorf("duplicate document %q", d.Title)
			}
			out[d.Title] = d
		}
	}
	add(s.ListOrgMemory(ctx))
	teams, err := s.ListTeams(ctx)
	must(t, err)
	for _, tm := range teams {
		add(s.ListTeamMemory(ctx, tm.ID))
	}
	projects, err := s.ListProjects(ctx, "")
	must(t, err)
	for _, p := range projects {
		add(s.ListProjectMemory(ctx, p.ID))
	}
	agents, err := s.ListAgents(ctx, "")
	must(t, err)
	for _, a := range agents {
		add(s.ListAgentMemory(ctx, a.ID))
	}
	return out
}

func TestProjectsMemory_RoundTrip(t *testing.T) {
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

			dir := t.TempDir()
			exp, err := transfer.Export(ctx, dataSource(src), dir)
			must(t, err)
			if exp.Projects != 2 || exp.Agents != 2 || exp.Documents != 4 {
				t.Fatalf("export = %+v", exp)
			}
			for _, f := range []string{
				"projects/hive.yaml", "projects/nexus.yaml",
				"documents/org--rules.md", "documents/team-alpha--conventions.md",
				"documents/project-hive--architecture.md", "documents/agent-hive-dev--notes.md",
			} {
				assertFileExists(t, filepath.Join(dir, f))
			}
			b, err := os.ReadFile(filepath.Join(dir, "agents", "hive-dev.yaml"))
			must(t, err)
			if !strings.Contains(string(b), "project: hive") {
				t.Errorf("agent file lacks its project:\n%s", b)
			}
			b, err = os.ReadFile(filepath.Join(dir, "projects", "nexus.yaml"))
			must(t, err)
			if !strings.Contains(string(b), "team: beta") {
				t.Errorf("project file lacks its team:\n%s", b)
			}

			// Dry run into an empty target: counts, but writes nothing.
			dst := openMem(t)
			ds := dataSource(dst)
			res, err := transfer.Import(ctx, ds, dir, transfer.ImportOptions{DryRun: true})
			must(t, err)
			if res.Teams != 2 || res.Projects != 2 || res.Agents != 2 || res.Documents != 4 || res.Updated != 0 {
				t.Fatalf("dry run = %+v", res)
			}
			if ps, _ := dst.ListProjects(ctx, ""); len(ps) != 0 {
				t.Fatalf("dry run created projects: %+v", ps)
			}

			// Fresh import.
			res, err = transfer.Import(ctx, ds, dir, transfer.ImportOptions{})
			must(t, err)
			if res.Projects != 2 || res.Agents != 2 || res.Documents != 4 || res.Updated != 0 {
				t.Fatalf("import = %+v", res)
			}
			hive, err := dst.LookupProjectByName(ctx, "hive")
			must(t, err)
			alpha, err := dst.LookupTeamByName(ctx, "alpha")
			must(t, err)
			if hive.TeamID != alpha.ID {
				t.Errorf("project hive in team %q, want %q", hive.TeamID, alpha.ID)
			}
			dev, err := dst.LookupAgentByName(ctx, "hive-dev")
			must(t, err)
			if dev.Project != "hive" {
				t.Errorf("hive-dev project = %q", dev.Project)
			}
			docs := docsByTitle(t, dst)
			for title, want := range map[string]struct {
				kind    domain.DocumentKind
				content string
			}{
				"Rules":        {domain.DocumentKindOrgMemory, "be kind"},
				"Conventions":  {domain.DocumentKindTeamMemory, "tabs"},
				"Architecture": {domain.DocumentKindProjectMemory, "hexagonal"},
				"Notes":        {domain.DocumentKindMemory, "mine"},
			} {
				d := docs[title]
				if d == nil || d.Kind != want.kind || d.Content != want.content {
					t.Errorf("document %q = %+v, want %v %q", title, d, want.kind, want.content)
				}
			}
			if d := docs["Conventions"]; d != nil && d.TeamID != alpha.ID {
				t.Errorf("team memory owned by %q", d.TeamID)
			}
			if d := docs["Architecture"]; d != nil && d.ProjectID != hive.ID {
				t.Errorf("project memory owned by %q", d.ProjectID)
			}
			if d := docs["Conventions"]; mode == "db" && d != nil && (d.AuthorID != "alice" || d.UpdatedBy != "bob") {
				t.Errorf("team memory author/editor = %q/%q", d.AuthorID, d.UpdatedBy)
			}

			// Without --upsert, a second import conflicts.
			if _, err := transfer.Import(ctx, ds, dir, transfer.ImportOptions{}); err == nil {
				t.Fatal("second import without upsert succeeded")
			}

			// Upsert: changed memory and a cleared agent project, no duplicates.
			writeFile(t, filepath.Join(dir, "documents", "team-alpha--conventions.md"),
				"---\ntitle: Conventions\nkind: team_memory\nteam: alpha\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\nspaces")
			writeFile(t, filepath.Join(dir, "documents", "org--rules.md"),
				"---\ntitle: Rules\nkind: org_memory\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\nbe kinder")
			writeFile(t, filepath.Join(dir, "documents", "project-hive--architecture.md"),
				"---\ntitle: Architecture\nkind: project_memory\nproject: hive\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n---\nlayered")
			writeFile(t, filepath.Join(dir, "agents", "hive-dev.yaml"), "name: hive-dev\nteam: alpha\n")
			writeFile(t, filepath.Join(dir, "agents", "loner.yaml"), "name: loner\nteam: beta\nproject: nexus\n")

			// Upsert dry run changes nothing.
			res, err = transfer.Import(ctx, ds, dir, transfer.ImportOptions{Upsert: true, DryRun: true})
			must(t, err)
			if res.Projects != 0 || res.Documents != 0 || res.Updated != 10 {
				t.Fatalf("upsert dry run = %+v", res)
			}
			if d := docsByTitle(t, dst)["Conventions"]; d.Content != "tabs" {
				t.Errorf("upsert dry run changed team memory to %q", d.Content)
			}

			res, err = transfer.Import(ctx, ds, dir, transfer.ImportOptions{Upsert: true})
			must(t, err)
			if res.Projects != 0 || res.Documents != 0 || res.Updated != 10 {
				t.Fatalf("upsert = %+v", res)
			}
			docs = docsByTitle(t, dst)
			if len(docs) != 4 {
				t.Errorf("documents after upsert = %d, want 4", len(docs))
			}
			for title, want := range map[string]string{"Conventions": "spaces", "Rules": "be kinder", "Architecture": "layered"} {
				if d := docs[title]; d == nil || d.Content != want {
					t.Errorf("after upsert %q = %+v, want %q", title, d, want)
				}
			}
			dev, err = dst.LookupAgentByName(ctx, "hive-dev")
			must(t, err)
			loner, err := dst.LookupAgentByName(ctx, "loner")
			must(t, err)
			if dev.Project != "" || loner.Project != "nexus" {
				t.Errorf("after upsert projects = %q, %q; want \"\", nexus", dev.Project, loner.Project)
			}
		})
	}
}

func TestProjectsMemory_UpsertRefusesProjectOfAnotherTeam(t *testing.T) {
	ctx := context.Background()
	dst := openMem(t)
	must(t, dst.CreateTeam(ctx, &domain.Team{ID: "t_a", Name: "alpha"}))
	must(t, dst.CreateTeam(ctx, &domain.Team{ID: "t_b", Name: "beta"}))
	must(t, dst.CreateProject(ctx, &domain.Project{ID: "p_hive", Name: "hive", TeamID: "t_b"}))
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "projects", "hive.yaml"), "name: hive\nteam: alpha\n")

	_, err := transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{Upsert: true})
	if err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("err = %v, want a project team error", err)
	}

	// Same team: a no-op.
	writeFile(t, filepath.Join(dir, "projects", "hive.yaml"), "name: hive\nteam: beta\n")
	res, err := transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{Upsert: true})
	must(t, err)
	if res.Projects != 0 || res.Updated != 1 {
		t.Errorf("same-team upsert = %+v", res)
	}
}

func TestProjectsMemory_ValidatesReferences(t *testing.T) {
	ctx := context.Background()
	for name, files := range map[string]map[string]string{
		"unknown agent project": {
			"teams/alpha.yaml": "name: alpha\n",
			"agents/dev.yaml":  "name: dev\nteam: alpha\nproject: ghost\n",
		},
		"unknown memory project": {
			"documents/p.md": "---\ntitle: X\nkind: project_memory\nproject: ghost\n---\nx",
		},
		"unknown memory team": {
			"documents/t.md": "---\ntitle: X\nkind: team_memory\nteam: ghost\n---\nx",
		},
		"team memory without team": {
			"documents/t.md": "---\ntitle: X\nkind: team_memory\n---\nx",
		},
		"org memory with owner": {
			"documents/o.md": "---\ntitle: X\nkind: org_memory\nteam: alpha\n---\nx",
		},
		"project of unknown team": {
			"projects/p.yaml": "name: hive\nteam: ghost\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, content := range files {
				writeFile(t, filepath.Join(dir, f), content)
			}
			_, err := transfer.Import(ctx, transfer.NewDBDataSource(openMem(t)), dir, transfer.ImportOptions{DryRun: true})
			if err == nil {
				t.Fatal("import succeeded")
			}
		})
	}
	// The unknown project is reported as not found.
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "teams", "alpha.yaml"), "name: alpha\n")
	writeFile(t, filepath.Join(dir, "agents", "dev.yaml"), "name: dev\nteam: alpha\nproject: ghost\n")
	_, err := transfer.Import(ctx, transfer.NewDBDataSource(openMem(t)), dir, transfer.ImportOptions{DryRun: true})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

// TestProjectsMemory_OlderExport imports an export made before projects and
// shared memory were exported.
func TestProjectsMemory_OlderExport(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "teams", "alpha.yaml"), "name: alpha\ncreated_at: 2026-01-01T00:00:00Z\nupdated_at: 2026-01-01T00:00:00Z\n")
	writeFile(t, filepath.Join(dir, "roles", "dev.yaml"), "name: dev\n")
	writeFile(t, filepath.Join(dir, "agents", "a.yaml"), "name: a\nteam: alpha\nroles:\n  - role: dev\n    priority: 1\n")
	writeFile(t, filepath.Join(dir, "documents", "role-dev--guide.md"), "---\ntitle: Guide\nkind: role\nrole: dev\n---\nguide")
	writeFile(t, filepath.Join(dir, "documents", "agent-a--notes.md"), "---\ntitle: Notes\nkind: memory\nagent: a\n---\nnotes")

	dst := openMem(t)
	res, err := transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{})
	must(t, err)
	if res.Projects != 0 || res.Agents != 1 || res.Documents != 2 {
		t.Fatalf("import = %+v", res)
	}
	a, err := dst.LookupAgentByName(ctx, "a")
	must(t, err)
	if a.Project != "" {
		t.Errorf("project = %q", a.Project)
	}
	res, err = transfer.Import(ctx, transfer.NewDBDataSource(dst), dir, transfer.ImportOptions{Upsert: true})
	must(t, err)
	if res.Updated != 5 {
		t.Errorf("upsert = %+v", res)
	}
}
