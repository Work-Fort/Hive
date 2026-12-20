// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// TestMCP_MemoryLevels checks that the MCP memory tools apply the REST rules of
// each memory level.
func TestMCP_MemoryLevels(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	sharkfinDev := &domain.Agent{ID: "sharkfin-dev", Name: "sharkfin-dev", TeamID: e.teamA.ID, Project: "sharkfin"}
	hiveDev := &domain.Agent{ID: "hive-dev", Name: "hive-dev", TeamID: teamB.ID, Project: "hive"}
	for _, err := range []error{
		e.store.CreateTeam(ctx, teamB),
		e.store.CreateProject(ctx, &domain.Project{ID: "prj_sharkfin", Name: "sharkfin", TeamID: e.teamA.ID}),
		e.store.CreateProject(ctx, &domain.Project{ID: "prj_hive", Name: "hive", TeamID: teamB.ID}),
		e.store.CreateAgent(ctx, sharkfinDev),
		e.store.CreateAgent(ctx, hiveDev),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	// Agents hold memory:read and memory:write on their own team, as usual.
	for _, a := range []string{e.agentA.ID, sharkfinDev.ID, hiveDev.ID} {
		e.grant(a, "self", "memory:read", "memory:write")
	}
	deps := MCPDeps{Store: e.store, Provisioning: NewProvisioningService(e.store, NewHealthService(), 10), Authz: e.authz}
	as := func(agentID string) context.Context {
		c := hiveauth.ContextWithIdentity(ctx, hiveauth.Identity{Subject: agentID, Username: agentID, AuthMethod: "mtls"})
		return contextWithAgentID(c, agentID)
	}
	type doc = memoryDocResponse
	create := func(c context.Context, args map[string]any) (doc, string) {
		t.Helper()
		args["title"], args["content"] = "T", "body"
		res := callTool(t, makeCreateMemory(deps), c, args)
		if res.IsError {
			return doc{}, resultText(t, res)
		}
		var d doc
		unmarshalResult(t, res, &d)
		return d, ""
	}
	mustDeny := func(what, errText string) {
		t.Helper()
		if errText == "" {
			t.Errorf("%s: allowed, want denied", what)
		}
	}

	// Organization memory: agents read it but cannot write it.
	_, errText := create(as(sharkfinDev.ID), map[string]any{"level": "org"})
	mustDeny("agent creates org memory", errText)
	if !strings.Contains(errText, "permission denied") {
		t.Errorf("org create error = %q", errText)
	}
	org := &domain.Document{ID: "orgdoc", Kind: domain.DocumentKindOrgMemory, Title: "Org", Content: "rules"}
	if err := e.store.CreateDocument(ctx, org, domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	if res := callTool(t, makeListMemory(deps), as(sharkfinDev.ID), map[string]any{"level": "org"}); res.IsError || !strings.Contains(resultText(t, res), "orgdoc") {
		t.Errorf("agent lists org memory: %s", resultText(t, res))
	}
	if res := callTool(t, makeGetMemory(deps), as(hiveDev.ID), map[string]any{"id": "orgdoc"}); res.IsError {
		t.Errorf("agent gets org memory: %s", resultText(t, res))
	}
	for _, h := range []func(MCPDeps) server.ToolHandlerFunc{makeUpdateMemory, makeDeleteMemory} {
		res := callTool(t, h(deps), as(sharkfinDev.ID), map[string]any{"id": "orgdoc", "content": "mine"})
		mustDeny("agent changes org memory", errIf(t, res))
	}

	// Project memory: an agent writes its own project's, not another's.
	own, errText := create(as(sharkfinDev.ID), map[string]any{"level": "project"})
	if errText != "" || own.Kind != "project_memory" || own.ProjectID != "prj_sharkfin" || own.AuthorID != sharkfinDev.ID {
		t.Fatalf("own project memory = %+v, %q", own, errText)
	}
	_, errText = create(as(sharkfinDev.ID), map[string]any{"level": "project", "project": "hive"})
	mustDeny("agent creates another project's memory", errText)
	_, errText = create(as(e.agentA.ID), map[string]any{"level": "project", "project": "sharkfin"})
	mustDeny("team member without the project creates its memory", errText)
	_, errText = create(as(e.agentA.ID), map[string]any{"level": "project"})
	mustDeny("agent without a project creates project memory", errText)

	hiveDoc, errText := create(as(hiveDev.ID), map[string]any{"level": "project", "project": "me"})
	if errText != "" {
		t.Fatal(errText)
	}
	for _, h := range []func(MCPDeps) server.ToolHandlerFunc{makeUpdateMemory, makeDeleteMemory} {
		res := callTool(t, h(deps), as(sharkfinDev.ID), map[string]any{"id": hiveDoc.ID, "content": "mine"})
		if text := errIf(t, res); !strings.Contains(text, "not found") {
			t.Errorf("agent changes another team's project memory: %q", text)
		}
	}
	// agentA reads sharkfin's memory (its team's) but cannot change it.
	if res := callTool(t, makeListMemory(deps), as(e.agentA.ID), map[string]any{"level": "project", "project": "sharkfin"}); res.IsError || !strings.Contains(resultText(t, res), own.ID) {
		t.Errorf("team member lists project memory: %s", resultText(t, res))
	}
	res := callTool(t, makeUpdateMemory(deps), as(e.agentA.ID), map[string]any{"id": own.ID, "content": "mine"})
	if text := errIf(t, res); !strings.Contains(text, "permission denied") {
		t.Errorf("team member updates project memory: %q", text)
	}
	if res := callTool(t, makeListMemory(deps), as(sharkfinDev.ID), map[string]any{"level": "project", "project": "hive"}); !res.IsError {
		t.Errorf("agent lists another team's project memory: %s", resultText(t, res))
	}
	if res := callTool(t, makeListMemory(deps), as(sharkfinDev.ID), map[string]any{"level": "project", "project": "ghost"}); !res.IsError {
		t.Errorf("unknown project listed: %s", resultText(t, res))
	}
	time.Sleep(10 * time.Millisecond)
	res = callTool(t, makeUpdateMemory(deps), as(sharkfinDev.ID), map[string]any{"id": own.ID, "content": "v2"})
	var updated doc
	unmarshalResult(t, res, &updated)
	if updated.Content != "v2" || updated.UpdatedBy != sharkfinDev.ID {
		t.Errorf("own project memory update = %+v", updated)
	}

	// Team memory follows the team memory rules.
	if res := callTool(t, makeListMemory(deps), as(sharkfinDev.ID), map[string]any{"level": "team"}); res.IsError {
		t.Errorf("agent lists own team memory: %s", resultText(t, res))
	}
	if res := callTool(t, makeListMemory(deps), as(sharkfinDev.ID), map[string]any{"level": "team", "team": "team-b"}); !res.IsError {
		t.Errorf("agent lists another team's memory: %s", resultText(t, res))
	}
	if res := callTool(t, makeListMemory(deps), as(sharkfinDev.ID), map[string]any{"level": "bogus"}); !res.IsError {
		t.Errorf("bogus level accepted")
	}

	// Agent memory stays the agent's own, by default.
	mine, errText := create(as(sharkfinDev.ID), map[string]any{})
	if errText != "" || mine.Kind != "memory" {
		t.Fatalf("agent memory = %+v, %q", mine, errText)
	}
	if res := callTool(t, makeGetMemory(deps), as(hiveDev.ID), map[string]any{"id": mine.ID}); !res.IsError {
		t.Errorf("another agent reads agent memory")
	}
	if res := callTool(t, makeDeleteMemory(deps), as(sharkfinDev.ID), map[string]any{"id": own.ID}); res.IsError {
		t.Errorf("project agent deletes its project memory: %s", resultText(t, res))
	}
}

// errIf returns the error text of res, or "" when it succeeded.
func errIf(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if !res.IsError {
		return ""
	}
	return resultText(t, res)
}

// TestProvisioning_ProjectMemoryNewestFirst checks that the memory of the
// agent's own project and of its claimed project is sorted together.
func TestProvisioning_ProjectMemoryNewestFirst(t *testing.T) {
	store, err := openTestStore("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	team := &domain.Team{ID: NewID("tm"), Name: "team"}
	agent := &domain.Agent{ID: "sharkfin-dev", Name: "sharkfin-dev", TeamID: team.ID, Project: "sharkfin",
		AssignedRole: "dev", CurrentProject: "hive", CurrentWorkflowID: "wf", LeaseExpiresAt: time.Now().Add(time.Hour)}
	for _, err := range []error{
		store.CreateTeam(ctx, team),
		store.CreateProject(ctx, &domain.Project{ID: "prj_sharkfin", Name: "sharkfin", TeamID: team.ID}),
		store.CreateProject(ctx, &domain.Project{ID: "prj_hive", Name: "hive", TeamID: team.ID}),
		store.CreateAgent(ctx, agent),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := store.UpdateAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}
	// Oldest first: sharkfin, hive, sharkfin.
	for _, d := range []struct{ id, project string }{{"old", "prj_sharkfin"}, {"mid", "prj_hive"}, {"new", "prj_sharkfin"}} {
		if err := store.CreateDocument(ctx, &domain.Document{ID: d.id, Kind: domain.DocumentKindProjectMemory, Title: d.id, ProjectID: d.project}, domain.ActorNamed("test")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	resp, err := NewProvisioningService(store, NewHealthService(), 10).Resolve(ctx, agent.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range resp.ProjectMemory {
		got = append(got, d.ID)
	}
	if strings.Join(got, ",") != "new,mid,old" {
		t.Errorf("project memory order = %v, want new,mid,old", got)
	}
}
