// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newMemoryCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "memory",
		Aliases: []string{"mem"},
		Short:   "Read and manage organization, team, project and agent memory documents",
		Long: "Memory comes at four levels, broadest first: --org (every agent), --team (a team),\n" +
			"--project (a project's agents) and, by default, one agent.\n" +
			"--team without a value (or --team me) means your own team; --project me means your\n" +
			"own project. Members can read team memory; changing it needs team:memory:write or\n" +
			"team:manage on the team. Every agent can read organization memory; changing it needs\n" +
			"agent:manage across all teams. A project's agents and its team can read its memory;\n" +
			"its agents and agent:manage holders on its team can change it.\n\n" +
			"Each document has a load: always (the default) puts it in every provisioning\n" +
			"response; reference leaves it out (provisioning only counts it), for large\n" +
			"collections agents fetch on demand with 'hive memory search' and 'hive memory get'.",
		Example: "  hive memory list\n" +
			"  hive memory create --title Notes --content \"Session learnings\"\n" +
			"  cat notes.md | hive memory create --title Notes --content-file -\n" +
			"  hive memory list --team\n" +
			"  hive memory create --team tm_abc123 --title Conventions --content-file ./conventions.md\n" +
			"  hive memory list --org\n" +
			"  hive memory create --project sharkfin --title Releases --content-file ./releases.md\n" +
			"  hive memory create --project sharkfin --load reference --title \"Series bible\" --content-file ./bible.md\n" +
			"  hive memory search \"character arc\" --level project --owner sharkfin",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var listAgentID, listTeam, listProject string
	var listOrg bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List agent or team memory documents",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			team, _, err := splitTeamArgs(cmd, listTeam, args, 0)
			if err != nil {
				return err
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			var docs []client.Document
			if listOrg {
				docs, err = c.ListOrgMemory(cmd.Context())
				if err != nil {
					return err
				}
			} else if listProject != "" {
				project, err := resolveProject(cmd.Context(), c, listProject)
				if err != nil {
					return err
				}
				docs, err = c.ListProjectMemory(cmd.Context(), project)
				if err != nil {
					return err
				}
			} else if team != "" {
				teamID, err := resolveTeam(cmd.Context(), c, team)
				if err != nil {
					return err
				}
				docs, err = c.ListTeamMemory(cmd.Context(), teamID)
				if err != nil {
					return err
				}
			} else {
				agentID := listAgentID
				if agentID == "" {
					me, err := resolveSelfAgent(cmd.Context(), c)
					if err != nil {
						return err
					}
					agentID = me.ID
				}
				docs, err = c.ListAgentMemory(cmd.Context(), agentID)
				if err != nil {
					return err
				}
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), docs)
			}
			for _, d := range docs {
				printMemoryLine(cmd, &d)
			}
			return nil
		},
	}
	listCmd.Flags().StringVar(&listAgentID, "agent", "", "Target agent ID (defaults to caller)")
	bindOptionalTeamFlag(listCmd, &listTeam)
	bindLevelFlags(listCmd, &listOrg, &listProject)

	getCmd := &cobra.Command{
		Use:   "get <doc-id>",
		Short: "Get a memory document of any level by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			d, err := c.GetMemory(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "# %s (%s)\n\n", d.Title, d.ID)
			if d.Revision > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "Revision: %d\n\n", d.Revision)
			}
			printMemoryMarks(cmd, d.GivenBy, d.PromotedFrom)
			fmt.Fprintf(cmd.OutOrStdout(), "%s\n", d.Content)
			printAttachmentSummary(cmd, c, d.ID)
			return nil
		},
	}

	var createAgentID, createTeam, createProject, createTitle, createContent, createFile, createLoad string
	var createOrg bool
	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Create an agent or team memory document",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			team, _, err := splitTeamArgs(cmd, createTeam, args, 0)
			if err != nil {
				return err
			}
			if createTitle == "" {
				return fmt.Errorf("--title is required")
			}
			content, _, err := readTextInput(createContent, createFile,
				cmd.Flags().Changed("content"), cmd.Flags().Changed("content-file"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := checkLoad(createLoad); err != nil {
				return err
			}
			withLoad := client.WithLoad(createLoad)
			var d *client.Document
			if createOrg {
				d, err = c.CreateOrgMemory(cmd.Context(), createTitle, content, withLoad)
				if err != nil {
					return err
				}
			} else if createProject != "" {
				project, err := resolveProject(cmd.Context(), c, createProject)
				if err != nil {
					return err
				}
				d, err = c.CreateProjectMemory(cmd.Context(), project, createTitle, content, withLoad)
				if err != nil {
					return err
				}
			} else if team != "" {
				teamID, err := resolveTeam(cmd.Context(), c, team)
				if err != nil {
					return err
				}
				d, err = c.CreateTeamMemory(cmd.Context(), teamID, createTitle, content, withLoad)
				if err != nil {
					return err
				}
			} else {
				agentID := createAgentID
				if agentID == "" {
					me, err := resolveSelfAgent(cmd.Context(), c)
					if err != nil {
						return err
					}
					agentID = me.ID
				}
				d, err = c.CreateAgentMemory(cmd.Context(), agentID, createTitle, content, withLoad)
				if err != nil {
					return err
				}
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			printMemoryLine(cmd, d)
			return nil
		},
	}
	createCmd.Flags().StringVar(&createAgentID, "agent", "", "Target agent ID (defaults to caller)")
	bindOptionalTeamFlag(createCmd, &createTeam)
	bindLevelFlags(createCmd, &createOrg, &createProject)
	createCmd.Flags().StringVar(&createTitle, "title", "", "Memory document title (required)")
	createCmd.Flags().StringVar(&createContent, "content", "", "Markdown content")
	createCmd.Flags().StringVar(&createFile, "content-file", "", "Read Markdown content from file path (or - for stdin)")
	createCmd.Flags().StringVar(&createLoad, "load", "", "always (provisioned at every start, the default), reference (only counted; fetched on demand) or scaffold (examples and procedures: reference for frontier models, loaded for standard and basic ones within their budget)")

	var updateTeam, updateProject, updateTitle, updateContent, updateFile, updateLoad string
	var updateOrg bool
	var updateBase int
	updateCmd := &cobra.Command{
		Use:   "update <doc-id>",
		Short: "Update a memory document",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			team, args, err := splitTeamArgs(cmd, updateTeam, args, 1)
			if err != nil {
				return err
			}
			content, contentProvided, err := readTextInput(updateContent, updateFile,
				cmd.Flags().Changed("content"), cmd.Flags().Changed("content-file"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("title") && !contentProvided && updateLoad == "" {
				return fmt.Errorf("specify --title, --content/--content-file and/or --load")
			}
			if err := checkLoad(updateLoad); err != nil {
				return err
			}
			options := []client.MemoryOption{client.WithLoad(updateLoad)}
			if cmd.Flags().Changed("base-revision") {
				if updateBase < 0 {
					return fmt.Errorf("invalid --base-revision %d: use the revision from 'hive memory get'", updateBase)
				}
				options = append(options, client.WithBaseRevision(updateBase))
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			title := updateTitle
			if !cmd.Flags().Changed("title") || !contentProvided {
				existing, err := c.GetMemory(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				if !cmd.Flags().Changed("title") {
					title = existing.Title
				}
				if !contentProvided {
					content = existing.Content
				}
			}
			var d *client.Document
			if updateOrg {
				d, err = c.UpdateOrgMemory(cmd.Context(), args[0], title, content, options...)
				if err != nil {
					return updateConflict(err, args[0])
				}
			} else if updateProject != "" {
				project, err := resolveProject(cmd.Context(), c, updateProject)
				if err != nil {
					return err
				}
				d, err = c.UpdateProjectMemory(cmd.Context(), project, args[0], title, content, options...)
				if err != nil {
					return updateConflict(err, args[0])
				}
			} else if team != "" {
				teamID, err := resolveTeam(cmd.Context(), c, team)
				if err != nil {
					return err
				}
				d, err = c.UpdateTeamMemory(cmd.Context(), teamID, args[0], title, content, options...)
				if err != nil {
					return updateConflict(err, args[0])
				}
			} else if d, err = c.UpdateDocument(cmd.Context(), args[0], title, content, options...); err != nil {
				return updateConflict(err, args[0])
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			printMemoryLine(cmd, d)
			return nil
		},
	}
	bindOptionalTeamFlag(updateCmd, &updateTeam)
	bindLevelFlags(updateCmd, &updateOrg, &updateProject)
	updateCmd.Flags().StringVar(&updateTitle, "title", "", "New title")
	updateCmd.Flags().StringVar(&updateContent, "content", "", "New Markdown content")
	updateCmd.Flags().StringVar(&updateFile, "content-file", "", "Read new content from file path (or - for stdin)")
	updateCmd.Flags().StringVar(&updateLoad, "load", "", "New load: always, reference or scaffold (default: keep the current load)")
	updateCmd.Flags().IntVar(&updateBase, "base-revision", 0, "Save only if this is still the document's current revision, as 'hive memory get' shows it (default: save in any case)")

	var deleteTeam, deleteProject string
	var deleteOrg bool
	deleteCmd := &cobra.Command{
		Use:   "delete <doc-id>",
		Short: "Delete a memory document",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			team, args, err := splitTeamArgs(cmd, deleteTeam, args, 1)
			if err != nil {
				return err
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if deleteOrg {
				if err := c.DeleteOrgMemory(cmd.Context(), args[0]); err != nil {
					return err
				}
			} else if deleteProject != "" {
				project, err := resolveProject(cmd.Context(), c, deleteProject)
				if err != nil {
					return err
				}
				if err := c.DeleteProjectMemory(cmd.Context(), project, args[0]); err != nil {
					return err
				}
			} else if team != "" {
				teamID, err := resolveTeam(cmd.Context(), c, team)
				if err != nil {
					return err
				}
				if err := c.DeleteTeamMemory(cmd.Context(), teamID, args[0]); err != nil {
					return err
				}
			} else if err := c.DeleteDocument(cmd.Context(), args[0]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted document %s\n", args[0])
			return nil
		},
	}

	bindOptionalTeamFlag(deleteCmd, &deleteTeam)
	bindLevelFlags(deleteCmd, &deleteOrg, &deleteProject)

	var searchLevel, searchOwner string
	var searchLimit int
	searchCmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Full-text search the memory documents you may read",
		Long: "Searches the title and content of organization, team, project and agent memory\n" +
			"(both always and reference documents) that you may read, best match first.\n" +
			"Documents must contain every word of the query, or a word starting with it.\n" +
			"Prints the ID, level, owner, load and title of each hit, then a snippet;\n" +
			"read a whole document with 'hive memory get <doc-id>'.",
		Example: "  hive memory search deploy checklist\n" +
			"  hive memory search \"character arc\" --level project --owner sharkfin --limit 5",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			hits, err := c.SearchMemory(cmd.Context(), strings.Join(args, " "), client.MemorySearchOptions{
				Level: searchLevel, Owner: searchOwner, Limit: searchLimit,
			})
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), hits)
			}
			for _, h := range hits {
				owner := h.OwnerID
				if owner == "" {
					owner = "-"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\t%s\n", h.ID, h.Level, owner, h.Load, h.Title)
				if h.Snippet != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "\t%s\n", strings.Join(strings.Fields(h.Snippet), " "))
				}
			}
			return nil
		},
	}
	searchCmd.Flags().StringVar(&searchLevel, "level", "", "Only memory of this level: org, team, project or agent")
	searchCmd.Flags().StringVar(&searchOwner, "owner", "", "Only memory of this team, project or agent (ID or name)")
	searchCmd.Flags().IntVar(&searchLimit, "limit", 0, "Maximum number of results, 1 to 100 (default 20)")

	cmd.AddCommand(listCmd, getCmd, createCmd, updateCmd, deleteCmd, searchCmd, newMemoryReviewCmd(&opts, &jsonOut), newMemoryMarkCmd(&opts, &jsonOut))
	cmd.AddCommand(newHistoryCmds(&opts, &jsonOut, "memory")...)
	cmd.AddCommand(newAttachmentsCmd(&opts, &jsonOut, "memory"))
	return cmd
}

// printMemoryLine prints a document's ID and title, its load unless always,
// and its revision.
func printMemoryLine(cmd *cobra.Command, d *client.Document) {
	line := d.ID + "\t" + d.Title
	if d.Load == client.LoadReference || d.Load == client.LoadScaffold {
		line += "\t(" + d.Load + ")"
	}
	if d.Revision > 0 {
		line += fmt.Sprintf("\trevision %d", d.Revision)
	}
	fmt.Fprintln(cmd.OutOrStdout(), line)
}

// updateConflict explains a refused --base-revision; other errors stay as
// they are.
func updateConflict(err error, id string) error {
	var c *client.DocumentConflictError
	if !errors.As(err, &c) {
		return err
	}
	return fmt.Errorf("nothing was saved: %s changed the document at %s. Read it with 'hive memory get %s', "+
		"put your change into the current text, and save with --base-revision %d: %w",
		c.UpdatedBy, c.UpdatedAt.UTC().Format(time.RFC3339), id, c.CurrentRevision, err)
}

// checkLoad validates a --load value; empty is allowed.
func checkLoad(load string) error {
	switch load {
	case "", client.LoadAlways, client.LoadReference, client.LoadScaffold:
		return nil
	}
	return fmt.Errorf("invalid --load %q: must be always, reference or scaffold", load)
}

// selfProject is the --project value that stands for the caller's own project.
const selfProject = "me"

// bindLevelFlags adds --org and --project, which exclude each other, --team and
// (where present) --agent.
func bindLevelFlags(cmd *cobra.Command, org *bool, project *string) {
	cmd.Flags().BoolVar(org, "org", false, "Use the organization memory, shared by every agent")
	cmd.Flags().StringVar(project, "project", "", "Use the shared memory of this project (name or ID; \"me\" = your own project)")
	others := []string{"org", "project", "team"}
	if cmd.Flags().Lookup("agent") != nil {
		others = append(others, "agent")
	}
	cmd.MarkFlagsMutuallyExclusive(others...)
}

// resolveProject turns a --project value into a project name or ID.
func resolveProject(ctx context.Context, c *client.Client, ref string) (string, error) {
	if ref != selfProject {
		return ref, nil
	}
	me, err := resolveSelfAgent(ctx, c)
	if err != nil {
		return "", err
	}
	if me.Project == "" {
		return "", errors.New("you belong to no project")
	}
	return me.Project, nil
}
