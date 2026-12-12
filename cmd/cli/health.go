// SPDX-License-Identifier: GPL-3.0-or-later
package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newHealthCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "health",
		Short:   "Check daemon health status",
		Example: "  hive health\n  hive health --url http://127.0.0.1:17000 --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			report, err := c.Health(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				if err := writeJSON(cmd.OutOrStdout(), report); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "status=%s\n", report.Status)
				for _, chk := range report.Checks {
					if chk.Message != "" {
						fmt.Fprintf(cmd.OutOrStdout(), "  %s\t%s\t%s\n", chk.Name, chk.Severity, chk.Message)
					} else {
						fmt.Fprintf(cmd.OutOrStdout(), "  %s\t%s\n", chk.Name, chk.Severity)
					}
				}
			}
			if report.Status == "unhealthy" {
				return fmt.Errorf("daemon reported unhealthy status")
			}
			return nil
		},
	}

	bindClientFlags(cmd, &opts, &jsonOut)
	return cmd
}
