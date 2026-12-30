// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
	"github.com/Work-Fort/Hive/internal/domain"
)

func newProjectsCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "project",
		Aliases: []string{"projects"},
		Short:   "Manage projects, whose agents share project memory",
		Long: "A project is an application or service, such as sharkfin, that some agents of a\n" +
			"team work on. Its agents (set with hive agents update --project) share its memory\n" +
			"(hive memory --project). Creating and deleting projects needs agent:manage on the\n" +
			"project's team; moving a project (hive project update --team) also needs it on the\n" +
			"new team.",
		Example: "  hive project create sharkfin --team tm_abc123\n" +
			"  hive agents update sharkfin-lead --project sharkfin\n" +
			"  hive project suggest",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var createTeam string
	createCmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if createTeam == "" {
				return fmt.Errorf("--team is required")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			teamID, err := resolveTeam(cmd.Context(), c, createTeam)
			if err != nil {
				return err
			}
			p, err := c.CreateProject(cmd.Context(), args[0], teamID)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), p)
			}
			printProject(cmd.OutOrStdout(), *p)
			return nil
		},
	}
	createCmd.Flags().StringVar(&createTeam, "team", "", "Team the project belongs to (\"me\" = your own team; required)")

	var listTeam string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List the projects you can read",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			teamID := listTeam
			if teamID != "" {
				if teamID, err = resolveTeam(cmd.Context(), c, teamID); err != nil {
					return err
				}
			}
			projects, err := c.ListProjects(cmd.Context(), teamID)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), projects)
			}
			for _, p := range projects {
				printProject(cmd.OutOrStdout(), p)
			}
			return nil
		},
	}
	listCmd.Flags().StringVar(&listTeam, "team", "", "Only projects of this team (\"me\" = your own team)")

	getCmd := &cobra.Command{
		Use:   "get <name-or-id>",
		Short: "Get a project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			p, err := c.GetProject(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), p)
			}
			printProject(cmd.OutOrStdout(), *p)
			return nil
		},
	}

	var updateName, updateTeam, updateMemory string
	updateCmd := &cobra.Command{
		Use:   "update <name-or-id>",
		Short: "Rename a project or move it to another team",
		Long: "Renames a project (--name) or moves it to another team (--team). Its memory\n" +
			"moves with it. Its agents keep their own team: move them with\n" +
			"hive agents update <agent> --team <id>. Needs agent:manage on the project's team,\n" +
			"and on the new team when moving it. A rename is refused while agents belong to\n" +
			"the project.",
		Example: "  hive project update sharkfin --team tm_abc123\n" +
			"  hive project update old-name --name new-name",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if updateName == "" && updateTeam == "" && updateMemory == "" {
				return fmt.Errorf("nothing to update: set --name, --team or --memory")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			teamID := updateTeam
			if teamID != "" {
				if teamID, err = resolveTeam(cmd.Context(), c, teamID); err != nil {
					return err
				}
			}
			var p *client.Project
			if updateName != "" || teamID != "" {
				if p, err = c.UpdateProject(cmd.Context(), args[0], updateName, teamID); err != nil {
					return err
				}
				if updateName != "" {
					args[0] = p.ID
				}
			}
			if updateMemory != "" {
				if p, err = c.SetProjectMemory(cmd.Context(), args[0], updateMemory); err != nil {
					return err
				}
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), p)
			}
			printProject(cmd.OutOrStdout(), *p)
			return nil
		},
	}
	updateCmd.Flags().StringVar(&updateName, "name", "", "New project name")
	updateCmd.Flags().StringVar(&updateTeam, "team", "", "Team to move the project to (\"me\" = your own team)")
	updateCmd.Flags().StringVar(&updateMemory, "memory", "", "Memory switch: enabled, or disabled to give the project's agents no memory and refuse memory writes; needs team:manage on the project's team")

	deleteCmd := &cobra.Command{
		Use:   "delete <name-or-id>",
		Short: "Delete a project and its memory (refused while agents belong to it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteProject(cmd.Context(), args[0]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted project %s\n", args[0])
			return nil
		},
	}

	var suggestTeam string
	suggestCmd := &cobra.Command{
		Use:   "suggest",
		Short: "Preview projects suggested by <project>-<role> agent names; changes nothing",
		Long: "Groups the agents that have no project by the first part of their name\n" +
			"(<project>-<role>, ignoring a legacy agent- prefix) and prints the commands that\n" +
			"would assign them. Hive never assigns projects by itself: check each group (agents\n" +
			"that work across projects, such as workfort-lead or infrastructure-*, should stay\n" +
			"without one) and run only the commands you confirm.\n\n" +
			"Without --team it covers the agents of every team on which you hold agent:read or\n" +
			"agent:manage (across all teams: every agent). With --team <team-id> it reads only\n" +
			"that team's agents and projects.",
		Example: "  hive project suggest\n" +
			"  hive project suggest --team tm_abc123",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			teamID := ""
			if suggestTeam != "" {
				if teamID, err = resolveTeam(cmd.Context(), c, suggestTeam); err != nil {
					return err
				}
			}
			agents, err := c.ListAgents(cmd.Context(), teamID)
			if err != nil {
				if teamID == "" && errors.Is(err, client.ErrForbidden) {
					return fmt.Errorf("%w (listing the agents of all teams needs agent:read across all teams; retry with --team <team-id> to preview one team)", err)
				}
				return err
			}
			projects, err := c.ListProjects(cmd.Context(), teamID)
			if err != nil {
				return err
			}
			suggestions := suggestProjects(agents, projects)
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), suggestions)
			}
			printProjectSuggestions(cmd.OutOrStdout(), suggestions, teamID)
			return nil
		},
	}
	suggestCmd.Flags().StringVar(&suggestTeam, "team", "", "Only this team's agents and projects (team ID, or \"me\" for your own team)")

	cmd.AddCommand(createCmd, listCmd, getCmd, updateCmd, deleteCmd, suggestCmd, newProjectLeadsCmd(&opts, &jsonOut))
	return cmd
}

func printProject(w io.Writer, p client.Project) {
	memory := ""
	if p.Memory == "disabled" {
		memory = "\tmemory disabled"
	}
	fmt.Fprintf(w, "%s\t%s\tteam=%s%s\n", p.ID, p.Name, p.TeamID, memory)
}

// projectSuggestion is a group of agents without a project whose names start
// with the same project name.
type projectSuggestion struct {
	Project string `json:"project"`
	// Exists tells whether a project of that name exists already.
	Exists bool `json:"exists"`
	// TeamIDs are the primary teams of the agents, sorted.
	TeamIDs []string           `json:"team_ids"`
	Agents  []suggestedAgentID `json:"agents"`
}

type suggestedAgentID struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// suggestProjects groups the agents without a project by the prefix of their
// names (see domain.ProjectPrefix), sorted by project.
func suggestProjects(agents []client.Agent, projects []client.Project) []projectSuggestion {
	byName := map[string]*projectSuggestion{}
	for _, a := range agents {
		prefix := domain.ProjectPrefix(a.Name)
		if a.Project != "" || prefix == "" {
			continue
		}
		s := byName[prefix]
		if s == nil {
			s = &projectSuggestion{Project: prefix, Exists: slices.ContainsFunc(projects, func(p client.Project) bool { return p.Name == prefix })}
			byName[prefix] = s
		}
		if !slices.Contains(s.TeamIDs, a.TeamID) {
			s.TeamIDs = append(s.TeamIDs, a.TeamID)
		}
		s.Agents = append(s.Agents, suggestedAgentID{ID: a.ID, Name: a.Name})
	}
	out := make([]projectSuggestion, 0, len(byName))
	for _, s := range byName {
		slices.Sort(s.TeamIDs)
		slices.SortFunc(s.Agents, func(a, b suggestedAgentID) int { return strings.Compare(a.Name, b.Name) })
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b projectSuggestion) int { return strings.Compare(a.Project, b.Project) })
	return out
}

// printProjectSuggestions prints the suggestions as commands. teamID, when set,
// is the team the suggestions were limited to and goes into hive project create.
func printProjectSuggestions(w io.Writer, suggestions []projectSuggestion, teamID string) {
	if len(suggestions) == 0 {
		fmt.Fprintln(w, "Every agent with a <project>-<role> name has a project.")
		return
	}
	fmt.Fprintln(w, "# Preview only: nothing was changed. Run the commands you confirm.")
	for _, s := range suggestions {
		names := make([]string, len(s.Agents))
		for i, a := range s.Agents {
			names[i] = a.Name
		}
		fmt.Fprintf(w, "\n# %s: %s (teams: %s)\n", s.Project, strings.Join(names, ", "), strings.Join(s.TeamIDs, ", "))
		if !s.Exists {
			team := "<team-id>"
			if teamID != "" {
				team = teamID
			} else if len(s.TeamIDs) == 1 {
				team = s.TeamIDs[0]
			}
			fmt.Fprintf(w, "hive project create %s --team %s\n", s.Project, team)
		}
		for _, a := range s.Agents {
			fmt.Fprintf(w, "hive agents update %s --project %s\n", a.ID, s.Project)
		}
	}
}
