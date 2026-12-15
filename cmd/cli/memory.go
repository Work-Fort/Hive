// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"fmt"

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
		Short:   "Read and manage agent and team memory documents",
		Long: "Memory documents belong to one agent or, with --team, are shared by a team.\n" +
			"--team without a value (or --team me) means your own team. Members can read team\n" +
			"memory; changing it needs team:memory:write or team:manage on the team.",
		Example: "  hive memory list\n" +
			"  hive memory create --title Notes --content \"Session learnings\"\n" +
			"  cat notes.md | hive memory create --title Notes --content-file -\n" +
			"  hive memory list --team\n" +
			"  hive memory create --team tm_abc123 --title Conventions --content-file ./conventions.md",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var listAgentID, listTeam string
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
			if team != "" {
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
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", d.ID, d.Title)
			}
			return nil
		},
	}
	listCmd.Flags().StringVar(&listAgentID, "agent", "", "Target agent ID (defaults to caller)")
	bindOptionalTeamFlag(listCmd, &listTeam)
	listCmd.MarkFlagsMutuallyExclusive("agent", "team")

	getCmd := &cobra.Command{
		Use:   "get <doc-id>",
		Short: "Get an agent or team memory document by ID",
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
			fmt.Fprintf(cmd.OutOrStdout(), "# %s (%s)\n\n%s\n", d.Title, d.ID, d.Content)
			return nil
		},
	}

	var createAgentID, createTeam, createTitle, createContent, createFile string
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
			var d *client.Document
			if team != "" {
				teamID, err := resolveTeam(cmd.Context(), c, team)
				if err != nil {
					return err
				}
				d, err = c.CreateTeamMemory(cmd.Context(), teamID, createTitle, content)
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
				d, err = c.CreateAgentMemory(cmd.Context(), agentID, createTitle, content)
				if err != nil {
					return err
				}
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", d.ID, d.Title)
			return nil
		},
	}
	createCmd.Flags().StringVar(&createAgentID, "agent", "", "Target agent ID (defaults to caller)")
	bindOptionalTeamFlag(createCmd, &createTeam)
	createCmd.MarkFlagsMutuallyExclusive("agent", "team")
	createCmd.Flags().StringVar(&createTitle, "title", "", "Memory document title (required)")
	createCmd.Flags().StringVar(&createContent, "content", "", "Markdown content")
	createCmd.Flags().StringVar(&createFile, "content-file", "", "Read Markdown content from file path (or - for stdin)")

	var updateTeam, updateTitle, updateContent, updateFile string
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
			if !cmd.Flags().Changed("title") && !contentProvided {
				return fmt.Errorf("specify --title and/or --content/--content-file")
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
			if team != "" {
				teamID, err := resolveTeam(cmd.Context(), c, team)
				if err != nil {
					return err
				}
				d, err = c.UpdateTeamMemory(cmd.Context(), teamID, args[0], title, content)
				if err != nil {
					return err
				}
			} else if d, err = c.UpdateDocument(cmd.Context(), args[0], title, content); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", d.ID, d.Title)
			return nil
		},
	}
	bindOptionalTeamFlag(updateCmd, &updateTeam)
	updateCmd.Flags().StringVar(&updateTitle, "title", "", "New title")
	updateCmd.Flags().StringVar(&updateContent, "content", "", "New Markdown content")
	updateCmd.Flags().StringVar(&updateFile, "content-file", "", "Read new content from file path (or - for stdin)")

	var deleteTeam string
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
			if team != "" {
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

	cmd.AddCommand(listCmd, getCmd, createCmd, updateCmd, deleteCmd)
	return cmd
}
