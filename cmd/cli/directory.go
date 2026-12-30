// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newDirectoryCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "directory",
		Short:   "Read Hive's cross-service directories",
		Example: "  hive directory principals\n  hive directory principals --kind agent --q dev --json",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var in client.PrincipalDirectoryOptions
	principalsCmd := &cobra.Command{
		Use:   "principals",
		Short: "List the humans and agents you may see, with their teams (everyone with directory:read)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if in.Kind != "" && in.Kind != "user" && in.Kind != "agent" {
				return fmt.Errorf("--kind must be user or agent, got %q", in.Kind)
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			dir, err := c.GetPrincipalDirectory(cmd.Context(), in)
			if errors.Is(err, client.ErrNotModified) {
				if jsonOut {
					return writeJSON(cmd.OutOrStdout(), map[string]string{"etag": in.ETag, "status": "not_modified"})
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Not modified")
				return nil
			}
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), dir)
			}
			for _, p := range dir.Principals {
				lead := ""
				if p.IsLead {
					lead = "\tlead"
				}
				lead += accessSuffix(p.AgentAccessState)
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\t%s%s\n",
					p.Kind, p.Principal, p.Username, p.DisplayName, strings.Join(p.Teams, ","), lead)
			}
			return nil
		},
	}
	principalsCmd.Flags().StringVar(&in.Kind, "kind", "", "Only this kind: user or agent")
	principalsCmd.Flags().StringVar(&in.Query, "q", "", "Case-insensitive filter on principal, username or display name")
	principalsCmd.Flags().StringVar(&in.ETag, "if-none-match", "", "ETag of a previous listing with the same filters")

	cmd.AddCommand(principalsCmd)
	return cmd
}
