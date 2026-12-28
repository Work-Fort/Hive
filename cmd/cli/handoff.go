// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

// handoffContextRefEnv holds the secret handoff_context_ref of the provisioning
// that the session booted with.
const handoffContextRefEnv = "HIVE_HANDOFF_CONTEXT_REF"

func newHandoffCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	var agentID string

	cmd := &cobra.Command{
		Use:   "handoff",
		Short: "Save, read and clear the handoff an agent leaves for its next session",
		Long: "Each agent has one handoff slot. Saving replaces it, reading keeps it, and it\n" +
			"appears in get-provisioning until it is cleared.\n\n" +
			"The next session only gets a handoff that was saved with the session's proof,\n" +
			"which set reads from " + handoffContextRefEnv + ". The runtime sets that\n" +
			"variable; there is no flag for it, so that the proof stays out of command lines.",
		Example: "  hive handoff set --content \"Finish the review of PR 12\"\n" +
			"  cat handoff.md | hive handoff set --content-file -\n" +
			"  hive handoff get --json\n" +
			"  hive handoff clear --if-match nv_0123",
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
			h, err := c.PutHandoffWithProof(cmd.Context(), strings.TrimSpace(agentID), text, strings.TrimSpace(os.Getenv(handoffContextRefEnv)))
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), h)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Saved handoff for %s (%s)\n", h.AgentID, h.UpdatedAt.Format(time.RFC3339))
			if h.NoteVersion == "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "Warning: saved without a proof (%s), so the next session will not get it\n", handoffContextRefEnv)
			}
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
			fmt.Fprintf(cmd.OutOrStdout(), "# Handoff: %s (%s)\n_Version %s_\n\n%s\n", h.AgentID, h.UpdatedAt.Format(time.RFC3339), h.NoteVersion, h.Content)
			return nil
		},
	}

	var ifMatch string
	clearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Clear the handoff that you read (succeeds when there is none)",
		Long: "Clears the handoff only if it still has the version in --if-match, which is\n" +
			"note_version in get and get-provisioning. A newer handoff stays.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteHandoffVersion(cmd.Context(), strings.TrimSpace(agentID), strings.Trim(strings.TrimSpace(ifMatch), `"`)); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"status": "cleared"})
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Cleared handoff")
			return nil
		},
	}

	clearCmd.Flags().StringVar(&ifMatch, "if-match", "", "note_version of the handoff to clear")

	cmd.AddCommand(setCmd, getCmd, clearCmd)
	return cmd
}
