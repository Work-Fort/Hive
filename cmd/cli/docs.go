// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newDocsCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "docs",
		Aliases: []string{"doc"},
		Short:   "Manage Markdown role documents",
		Example: "  hive docs list --role rl_abc123\n" +
			"  hive docs create --role rl_abc123 --title Standards --content-file ./standards.md\n" +
			"  cat guide.md | hive docs create --role rl_abc123 --title Guide --content-file -",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var listRoleID string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List documents for a role",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if listRoleID == "" {
				return fmt.Errorf("--role is required")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			docs, err := c.ListRoleDocuments(cmd.Context(), listRoleID)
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
	listCmd.Flags().StringVar(&listRoleID, "role", "", "Role ID (required)")

	getCmd := &cobra.Command{
		Use:   "get <doc-id>",
		Short: "Get a role or memory document by ID",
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
			printAttachmentSummary(cmd, c, d.ID)
			return nil
		},
	}

	var createRoleID, createTitle, createContent, createFile string
	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Create a role document",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if createRoleID == "" {
				return fmt.Errorf("--role is required")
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
			d, err := c.CreateRoleDocument(cmd.Context(), createRoleID, createTitle, content)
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
	createCmd.Flags().StringVar(&createRoleID, "role", "", "Role ID (required)")
	createCmd.Flags().StringVar(&createTitle, "title", "", "Document title (required)")
	createCmd.Flags().StringVar(&createContent, "content", "", "Markdown content")
	createCmd.Flags().StringVar(&createFile, "content-file", "", "Read Markdown content from file path (or - for stdin)")

	var updateTitle, updateContent, updateFile string
	updateCmd := &cobra.Command{
		Use:   "update <doc-id>",
		Short: "Update a document's title and/or content",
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
	updateCmd.Flags().StringVar(&updateTitle, "title", "", "New document title")
	updateCmd.Flags().StringVar(&updateContent, "content", "", "New Markdown content")
	updateCmd.Flags().StringVar(&updateFile, "content-file", "", "Read new content from file path (or - for stdin)")

	deleteCmd := &cobra.Command{
		Use:   "delete <doc-id>",
		Short: "Delete a document",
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
	cmd.AddCommand(newHistoryCmds(&opts, &jsonOut, "docs")...)
	cmd.AddCommand(newAttachmentsCmd(&opts, &jsonOut, "docs"))
	return cmd
}
