// SPDX-License-Identifier: GPL-3.0-or-later
package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newMemoryCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "memory",
		Aliases: []string{"mem"},
		Short:   "Read and manage agent memory documents",
		Example: "  hive memory list\n" +
			"  hive memory create --title Notes --content \"Session learnings\"\n" +
			"  cat notes.md | hive memory create --title Notes --content-file -",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var listAgentID string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List agent memory documents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			agentID := listAgentID
			if agentID == "" {
				me, err := resolveSelfAgent(cmd.Context(), c)
				if err != nil {
					return err
				}
				agentID = me.ID
			}
			docs, err := c.ListAgentMemory(cmd.Context(), agentID)
			if err != nil {
				return err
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

	getCmd := &cobra.Command{
		Use:   "get <doc-id>",
		Short: "Get a memory document by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			d, err := c.GetDocument(cmd.Context(), args[0])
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

	var createAgentID, createTitle, createContent, createFile string
	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Create an agent memory document",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			agentID := createAgentID
			if agentID == "" {
				me, err := resolveSelfAgent(cmd.Context(), c)
				if err != nil {
					return err
				}
				agentID = me.ID
			}
			d, err := c.CreateAgentMemory(cmd.Context(), agentID, createTitle, content)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", d.ID, d.Title)
			return nil
		},
	}
	createCmd.Flags().StringVar(&createAgentID, "agent", "", "Target agent ID (defaults to caller)")
	createCmd.Flags().StringVar(&createTitle, "title", "", "Memory document title (required)")
	createCmd.Flags().StringVar(&createContent, "content", "", "Markdown content")
	createCmd.Flags().StringVar(&createFile, "content-file", "", "Read Markdown content from file path (or - for stdin)")

	var updateTitle, updateContent, updateFile string
	updateCmd := &cobra.Command{
		Use:   "update <doc-id>",
		Short: "Update a memory document",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			existing, err := c.GetDocument(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			title := existing.Title
			if cmd.Flags().Changed("title") {
				title = updateTitle
			}
			if !contentProvided {
				content = existing.Content
			}
			d, err := c.UpdateDocument(cmd.Context(), args[0], title, content)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", d.ID, d.Title)
			return nil
		},
	}
	updateCmd.Flags().StringVar(&updateTitle, "title", "", "New title")
	updateCmd.Flags().StringVar(&updateContent, "content", "", "New Markdown content")
	updateCmd.Flags().StringVar(&updateFile, "content-file", "", "Read new content from file path (or - for stdin)")

	deleteCmd := &cobra.Command{
		Use:   "delete <doc-id>",
		Short: "Delete a memory document",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteDocument(cmd.Context(), args[0]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted document %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(listCmd, getCmd, createCmd, updateCmd, deleteCmd)
	return cmd
}
