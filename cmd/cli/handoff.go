// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newHandoffCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	var agentID string

	cmd := &cobra.Command{
		Use:   "handoff",
		Short: "Save, read and clear the handoff an agent leaves for its next session",
		Long: "Each agent has one handoff slot. Saving replaces it, reading keeps it, and it\n" +
			"appears in get-provisioning until it is cleared.",
		Example: "  hive handoff set --content \"Finish the review of PR 12\"\n" +
			"  cat handoff.md | hive handoff set --content-file -\n" +
			"  hive handoff get --json\n" +
			"  hive handoff clear",
	}
	bindClientFlags(cmd, &opts, &jsonOut)
	cmd.PersistentFlags().StringVar(&agentID, "agent", "", "Target agent ID (defaults to caller)")

	var content, contentFile string
	setCmd := &cobra.Command{
		Use:   "set",
		Short: "Save the handoff, replacing any existing one",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			text, provided, err := readTextInput(content, contentFile,
				cmd.Flags().Changed("content"), cmd.Flags().Changed("content-file"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			if !provided {
				return errors.New("specify --content or --content-file")
			}
			if strings.TrimSpace(text) == "" {
				return errors.New("handoff content must not be empty")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			h, err := c.PutHandoff(cmd.Context(), strings.TrimSpace(agentID), text)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), h)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved handoff for %s (%s)\n", h.AgentID, h.UpdatedAt.Format(time.RFC3339))
			return nil
		},
	}
	setCmd.Flags().StringVar(&content, "content", "", "Markdown content")
	setCmd.Flags().StringVar(&contentFile, "content-file", "", "Read Markdown content from file path (or - for stdin)")

	getCmd := &cobra.Command{
		Use:   "get",
		Short: "Show the handoff without clearing it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			h, err := c.GetHandoff(cmd.Context(), strings.TrimSpace(agentID))
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), h)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "# Handoff: %s (%s)\n\n%s\n", h.AgentID, h.UpdatedAt.Format(time.RFC3339), h.Content)
			return nil
		},
	}

	clearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Clear the handoff (succeeds when there is none)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteHandoff(cmd.Context(), strings.TrimSpace(agentID)); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"status": "cleared"})
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Cleared handoff")
			return nil
		},
	}

	cmd.AddCommand(setCmd, getCmd, clearCmd)
	return cmd
}
