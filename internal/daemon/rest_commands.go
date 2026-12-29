// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// commandsManifestVersion is the locked v1 slash-command manifest schema
// version advertised through /ui/health commands_path.
const commandsManifestVersion = 1

// rosterMaxRows caps the rendered roster table so the response stays well
// under Scope's 32 KiB markdown action limit.
const rosterMaxRows = 50

// rosterTitleMax is the longest title Scope accepts.
const rosterTitleMax = 120

type commandAction struct {
	Kind       string `json:"kind" enum:"markdown,navigate"`
	Endpoint   string `json:"endpoint,omitempty"`
	Route      string `json:"route,omitempty"`
	EmptyRoute string `json:"empty_route,omitempty" doc:"Opened instead of route when the user gives no argument"`
}

type commandDef struct {
	Name           string        `json:"name"`
	Aliases        []string      `json:"aliases,omitempty"`
	Description    string        `json:"description"`
	Usage          string        `json:"usage"`
	ArgPlaceholder string        `json:"arg_placeholder,omitempty"`
	RequiresArg    bool          `json:"requires_arg"`
	Shareable      bool          `json:"shareable"`
	Action         commandAction `json:"action"`

	CompletionsEndpoint string `json:"completions_endpoint,omitempty" doc:"Path that completes the argument"`
}

type commandsManifest struct {
	Version  int          `json:"version"`
	Commands []commandDef `json:"commands"`
}

type CommandsManifestOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         commandsManifest
}

type RosterCommandInput struct {
	Q string `query:"q" doc:"Optional case-insensitive filter on agent id, name or project, or team id, name, display name or slug"`
}

type markdownCommandResponse struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	Shareable bool   `json:"shareable"`
}

type RosterCommandOutput struct {
	Body markdownCommandResponse
}

// hiveCommands is Hive's static v1 command catalog. It must never declare a
// name that belongs to another service (/job, /vm, /workitem, /milestone,
// /repo, /pr): it would shadow that service's command (#workfort#1476).
func hiveCommands() []commandDef {
	return []commandDef{
		{
			Name:           "roster",
			Description:    "Show Hive agent roster summary",
			Usage:          "/roster [team or agent]",
			ArgPlaceholder: "team or agent",
			RequiresArg:    false,
			Shareable:      true,
			Action:         commandAction{Kind: "markdown", Endpoint: "/v1/commands/roster?q={arg}"},
		},
		{
			Name:        "teams",
			Description: "Open Hive Teams view",
			Usage:       "/teams",
			RequiresArg: false,
			Shareable:   false,
			Action:      commandAction{Kind: "navigate", Route: "/teams"},
		},
		{
			Name:                "doc",
			Aliases:             []string{"memory"},
			Description:         "Open a Hive document",
			Usage:               "/doc [title or id]",
			ArgPlaceholder:      "title or id",
			Action:              commandAction{Kind: "navigate", Route: "/documents/{arg}", EmptyRoute: "/memory"},
			CompletionsEndpoint: docCompletionsPath,
		},
		{
			Name:                "agent",
			Description:         "Open a Hive agent",
			Usage:               "/agent [name or id]",
			ArgPlaceholder:      "name or id",
			Action:              commandAction{Kind: "navigate", Route: "/agents/{arg}", EmptyRoute: "/agents"},
			CompletionsEndpoint: agentCompletionsPath,
		},
	}
}

func registerCommandRoutes(api huma.API, store domain.Store, profiles *ProfileService, authz *AuthzService) {
	tags := []string{"Commands"}
	registerCompletionRoutes(api, store, authz)

	huma.Register(api, huma.Operation{
		OperationID: "list-commands",
		Method:      http.MethodGet,
		Path:        "/v1/commands",
		Summary:     "Slash-command discovery manifest (v1)",
		Description: "Hive's declarative slash-command catalog, advertised through /ui/health commands_path. Readable by any authenticated caller.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*CommandsManifestOutput, error) {
		return &CommandsManifestOutput{
			CacheControl: "no-cache",
			Body:         commandsManifest{Version: commandsManifestVersion, Commands: hiveCommands()},
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "command-roster",
		Method:      http.MethodGet,
		Path:        "/v1/commands/roster",
		Summary:     "Render the /roster slash command",
		Description: "Markdown summary of the agents the caller may read (agent:manage, agent:configure or agent:read on their team). 403 when the caller can read no team's agents; 404 when q matches none.",
		Tags:        tags,
	}, func(ctx context.Context, input *RosterCommandInput) (*RosterCommandOutput, error) {
		q := strings.TrimSpace(input.Q)
		teams, err := store.ListTeams(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		teamByID := make(map[string]*domain.Team, len(teams))
		for _, tm := range teams {
			teamByID[tm.ID] = tm
		}
		canRead := agentTeamReader(ctx, authz)
		anyReadable := authorizeAnyTeam(ctx, store, authz, agentReadCaps...) == nil
		for _, tm := range teams {
			if anyReadable {
				break
			}
			anyReadable = canRead(tm.ID)
		}
		if !anyReadable {
			return nil, huma.Error403Forbidden("cannot read any team's agents")
		}

		agents, err := store.ListAgents(ctx, "")
		if err != nil {
			return nil, mapDomainErr(err)
		}
		needle := strings.ToLower(q)
		rows := make([]rosterRow, 0, len(agents))
		for _, a := range agents {
			if !canRead(a.TeamID) {
				continue
			}
			tm := teamByID[a.TeamID]
			if needle != "" && !rosterMatches(needle, a, tm) {
				continue
			}
			runtime, model := a.Runtime, a.Model
			if profiles != nil {
				if rp, err := profiles.Resolve(ctx, a); err == nil && rp != nil {
					runtime = cmp.Or(rp.Runtime, runtime)
					model = cmp.Or(rp.Model, model)
				}
			}
			rows = append(rows, rosterRow{
				agent:   cmp.Or(a.Name, a.ID),
				team:    teamLabel(tm, a.TeamID),
				enabled: a.Switch.Enabled,
				runtime: runtime,
				model:   model,
			})
		}

		title := "Hive Agent Roster"
		if q != "" {
			if len(rows) == 0 {
				return nil, huma.Error404NotFound(fmt.Sprintf("no readable agents match %q", truncateRunes(q, 80)))
			}
			title = truncateRunes(title+" — "+q, rosterTitleMax)
		}
		return &RosterCommandOutput{Body: markdownCommandResponse{
			Title:     title,
			Body:      renderRoster(rows),
			Shareable: true,
		}}, nil
	})
}

// agentReadCaps are the capabilities that each let a caller see the agents of
// a team in slash commands.
var agentReadCaps = []string{"agent:manage", "agent:configure", "agent:read"}

// agentTeamReader reports whether the caller may read the agents of a team
// ("" for agents without one), asking once per team.
func agentTeamReader(ctx context.Context, authz *AuthzService) func(teamID string) bool {
	readable := map[string]bool{}
	return func(teamID string) bool {
		ok, seen := readable[teamID]
		if !seen {
			ok = authz.AuthorizeRESTAny(ctx, teamID, agentReadCaps...) == nil
			readable[teamID] = ok
		}
		return ok
	}
}

type rosterRow struct {
	agent, team, runtime, model string
	enabled                     bool
}

func teamLabel(tm *domain.Team, teamID string) string {
	if tm == nil {
		return teamID
	}
	return cmp.Or(tm.DisplayName, tm.Name, tm.Slug, tm.ID)
}

func rosterMatches(needle string, a *domain.Agent, tm *domain.Team) bool {
	fields := []string{a.ID, a.Name, a.Project, a.TeamID}
	if tm != nil {
		fields = append(fields, tm.Name, tm.DisplayName, tm.Slug)
	}
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), needle) {
			return true
		}
	}
	return false
}

func renderRoster(rows []rosterRow) string {
	if len(rows) == 0 {
		return "No agents registered."
	}
	slices.SortFunc(rows, func(x, y rosterRow) int {
		return cmp.Or(
			cmp.Compare(strings.ToLower(x.team), strings.ToLower(y.team)),
			cmp.Compare(strings.ToLower(x.agent), strings.ToLower(y.agent)),
		)
	})
	enabled := 0
	for _, r := range rows {
		if r.enabled {
			enabled++
		}
	}
	noun := "agents"
	if len(rows) == 1 {
		noun = "agent"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%d %s** · %d enabled · %d disabled\n\n", len(rows), noun, enabled, len(rows)-enabled)
	b.WriteString("| Agent | Team | Status | Runtime | Model |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for i, r := range rows {
		if i == rosterMaxRows {
			break
		}
		status := "disabled"
		if r.enabled {
			status = "enabled"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
			mdCell(r.agent), mdCell(r.team), status, mdCell(r.runtime), mdCell(r.model))
	}
	out := strings.TrimSuffix(b.String(), "\n")
	if extra := len(rows) - rosterMaxRows; extra > 0 {
		out += fmt.Sprintf("\n\n_...and %d more agents._", extra)
	}
	return out
}

// mdCell makes s safe inside a GFM table cell: pipes and backslashes are
// escaped, line breaks flattened, and overly long values truncated.
func mdCell(s string) string {
	if s == "" {
		return "—"
	}
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(truncateRunes(s, 80))
	return strings.NewReplacer("\\", "\\\\", "|", "\\|").Replace(s)
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
