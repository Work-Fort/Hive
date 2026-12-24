// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func TestMemoryLevelFlags(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/agents/me":
			_, _ = io.WriteString(w, `{"ID":"self","TeamID":"tm_own","Project":"sharkfin"}`)
			return
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/memory"):
			_, _ = io.WriteString(w, `[]`)
		default:
			_, _ = io.WriteString(w, `{"ID":"doc_1"}`)
		}
		got = r.Method + " " + r.URL.Path
	}))
	defer srv.Close()
	run := func(args string) error {
		got = ""
		cmd := newMemoryCmd()
		cmd.SetArgs(append(strings.Fields(args), "--url", srv.URL))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		return cmd.Execute()
	}

	for args, want := range map[string]string{
		"list --org":                          "GET /v1/org/memory",
		"create --org --title a":              "POST /v1/org/memory",
		"update doc_1 --org --title a":        "PUT /v1/org/memory/doc_1",
		"delete doc_1 --org":                  "DELETE /v1/org/memory/doc_1",
		"list --project hive":                 "GET /v1/projects/hive/memory",
		"list --project me":                   "GET /v1/projects/sharkfin/memory",
		"create --project hive --title a":     "POST /v1/projects/hive/memory",
		"update doc_1 --project me --title a": "PUT /v1/projects/sharkfin/memory/doc_1",
		"delete doc_1 --project hive":         "DELETE /v1/projects/hive/memory/doc_1",
	} {
		if err := run(args); err != nil || got != want {
			t.Errorf("memory %s: %q, %v; want %q", args, got, err, want)
		}
	}
	for _, args := range []string{
		"list --org --team", "list --org --project hive", "list --project hive --agent a", "create --org --team tm_x --title a",
		"delete doc_1 --org --project hive",
	} {
		if err := run(args); err == nil || got != "" {
			t.Errorf("memory %s: err %v, request %q; want an error and no request", args, err, got)
		}
	}
}

func TestSuggestProjects(t *testing.T) {
	agents := []client.Agent{
		{ID: "a1", Name: "sharkfin-lead", TeamID: "tm_wf"},
		{ID: "a2", Name: "sharkfin-dev", TeamID: "tm_wf"},
		{ID: "a3", Name: "agent-nexus-antigravity", TeamID: "tm_wf"},
		{ID: "a4", Name: "hive-lead", TeamID: "tm_wf", Project: "hive"},
		{ID: "a5", Name: "loner", TeamID: "tm_wf"},
		{ID: "a6", Name: "nexus-dev", TeamID: "tm_other"},
	}
	got := suggestProjects(agents, []client.Project{{Name: "sharkfin"}})
	if len(got) != 2 || got[0].Project != "nexus" || got[1].Project != "sharkfin" {
		t.Fatalf("suggestions = %+v", got)
	}
	if n := got[0]; n.Exists || len(n.Agents) != 2 || n.Agents[0].Name != "agent-nexus-antigravity" || len(n.TeamIDs) != 2 {
		t.Errorf("nexus = %+v", n)
	}
	if s := got[1]; !s.Exists || len(s.Agents) != 2 || s.Agents[0].ID != "a2" {
		t.Errorf("sharkfin = %+v", s)
	}

	var buf bytes.Buffer
	printProjectSuggestions(&buf, got, "")
	out := buf.String()
	for _, want := range []string{
		"Preview only",
		"hive project create nexus --team <team-id>\n",
		"hive agents update a3 --project nexus\n",
		"hive agents update a1 --project sharkfin\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "project create sharkfin") || strings.Contains(out, "a4") || strings.Contains(out, "loner") {
		t.Errorf("unexpected suggestion:\n%s", out)
	}
}

func TestProjectSuggestCommand(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path+"?"+r.URL.RawQuery)
		team := r.URL.Query().Get("team_id")
		switch {
		case r.URL.Path == "/v1/agents/me":
			_, _ = io.WriteString(w, `{"ID":"self","TeamID":"tm_own"}`)
		case r.URL.Path == "/v1/agents" && team == "":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"detail":"permission denied: agent:read"}`)
		case r.URL.Path == "/v1/agents":
			_, _ = io.WriteString(w, `[{"ID":"a1","Name":"nexus-lead","TeamID":"`+team+`"},{"ID":"a2","Name":"nexus-dev","TeamID":"tm_elsewhere"}]`)
		case r.URL.Path == "/v1/projects":
			_, _ = io.WriteString(w, `[]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	run := func(args ...string) (string, error) {
		requests = nil
		var out bytes.Buffer
		cmd := newProjectsCmd()
		cmd.SetArgs(append(append([]string{"suggest"}, args...), "--url", srv.URL))
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		return out.String(), err
	}

	_, err := run()
	if err == nil || !strings.Contains(err.Error(), "--team <team-id>") || !strings.Contains(err.Error(), "permission denied: agent:read") || !errors.Is(err, client.ErrForbidden) {
		t.Errorf("global suggest error = %v; want the API error and a --team hint", err)
	}

	for team, want := range map[string]string{"tm_wf": "tm_wf", "me": "tm_own"} {
		out, err := run("--team", team)
		if err != nil {
			t.Fatalf("suggest --team %s: %v", team, err)
		}
		for _, q := range []string{"/v1/agents?team_id=" + want, "/v1/projects?team_id=" + want} {
			if !slices.Contains(requests, q) {
				t.Errorf("suggest --team %s: requests %v, missing %s", team, requests, q)
			}
		}
		if !strings.Contains(out, "hive project create nexus --team "+want+"\n") {
			t.Errorf("suggest --team %s output:\n%s", team, out)
		}
	}
}

func TestPrintProvisioningMarkdown_MemoryLevels(t *testing.T) {
	doc := func(id string) []client.Document { return []client.Document{{ID: id, Title: id, Content: id}} }
	p := &client.ProvisioningResponse{
		Agent:     client.AgentIdentity{ID: "a", Name: "a", Project: "sharkfin"},
		OrgMemory: doc("o"), TeamMemory: doc("t"), ProjectMemory: doc("p"), Memory: doc("m"),
	}
	var buf bytes.Buffer
	printProvisioningMarkdown(&buf, p)
	out := buf.String()
	last := -1
	for _, h := range []string{"- Project: sharkfin", "## Organization Memory (1)", "## Team Memory (1)", "## Project Memory (1)", "## Agent Memory (1)"} {
		at := strings.Index(out, h)
		if at <= last {
			t.Errorf("%q at %d, after %d:\n%s", h, at, last, out)
		}
		last = at
	}
}

func TestProjectUpdateCommand(t *testing.T) {
	var method, path string
	var body map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/agents/me":
			_, _ = io.WriteString(w, `{"ID":"self","TeamID":"tm_own"}`)
		case "/v1/projects/tangled":
			method, path = r.Method, r.URL.Path
			body = nil
			_ = json.NewDecoder(r.Body).Decode(&body)
			name, team := body["name"], body["team_id"]
			if name == "" {
				name = "tangled"
			}
			if team == "" {
				team = "tm_old"
			}
			_, _ = io.WriteString(w, `{"ID":"prj_1","Name":"`+name+`","TeamID":"`+team+`","memory":"`+body["memory"]+`"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := newProjectsCmd()
		cmd.SetArgs(append(append([]string{"update"}, args...), "--url", srv.URL))
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		return out.String(), err
	}

	if _, err := run("tangled"); err == nil || !strings.Contains(err.Error(), "--name, --team or --memory") {
		t.Errorf("update without flags error = %v; want a hint", err)
	}

	out, err := run("tangled", "--team", "tm_moose")
	if err != nil {
		t.Fatalf("update --team: %v", err)
	}
	if method != http.MethodPatch || path != "/v1/projects/tangled" || len(body) != 1 || body["team_id"] != "tm_moose" {
		t.Errorf("update --team sent %s %s %v", method, path, body)
	}
	if out != "prj_1\ttangled\tteam=tm_moose\n" {
		t.Errorf("update --team output %q", out)
	}

	if _, err := run("tangled", "--team", "me", "--name", "tangled3"); err != nil {
		t.Fatalf("update --team me --name: %v", err)
	}
	if len(body) != 2 || body["team_id"] != "tm_own" || body["name"] != "tangled3" {
		t.Errorf("update --team me --name sent %v", body)
	}

	out, err = run("tangled", "--memory", "disabled")
	if err != nil {
		t.Fatalf("update --memory: %v", err)
	}
	if len(body) != 1 || body["memory"] != "disabled" {
		t.Errorf("update --memory sent %v", body)
	}
	if out != "prj_1\ttangled\tteam=tm_old\tmemory disabled\n" {
		t.Errorf("update --memory output %q", out)
	}
}
