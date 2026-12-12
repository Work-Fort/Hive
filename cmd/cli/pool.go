// SPDX-License-Identifier: GPL-3.0-or-later
package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newPoolCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "pool",
		Short: "Claim, renew, list, and release agent workflow leases",
		Example: "  hive pool list --assigned true\n" +
			"  hive pool claim --role developer --project hive --workflow wf-123 --ttl 3600\n" +
			"  hive pool release agent-alpha --workflow wf-123",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var listTeam, listAssigned, listWorkflow, listRole, listProject string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List agents filtered by pool assignment",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if listAssigned != "" && listAssigned != "true" && listAssigned != "false" {
				return fmt.Errorf("--assigned must be true or false")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			agents, err := c.ListAgentsByAssignment(cmd.Context(), listTeam, listAssigned, listWorkflow, listRole, listProject)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), agents)
			}
			for _, a := range agents {
				if a.CurrentWorkflowID != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\tclaimed\trole=%s\tproject=%s\tworkflow=%s\n",
						a.ID, a.AssignedRole, a.CurrentProject, a.CurrentWorkflowID)
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\tfree\tteam=%s\n", a.ID, a.TeamID)
				}
			}
			return nil
		},
	}
	listCmd.Flags().StringVar(&listTeam, "team", "", "Filter by team ID")
	listCmd.Flags().StringVar(&listAssigned, "assigned", "", "Filter by assignment state (true|false)")
	listCmd.Flags().StringVar(&listWorkflow, "workflow", "", "Filter by claiming workflow ID")
	listCmd.Flags().StringVar(&listRole, "role", "", "Filter by assigned role")
	listCmd.Flags().StringVar(&listProject, "project", "", "Filter by current project")

	var claimRole, claimProject, claimWorkflow string
	var claimTTL int
	claimCmd := &cobra.Command{
		Use:   "claim",
		Short: "Atomically claim a free agent for a workflow",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if claimRole == "" || claimProject == "" || claimWorkflow == "" {
				return fmt.Errorf("--role, --project, and --workflow are required")
			}
			if claimTTL <= 0 {
				return fmt.Errorf("--ttl must be positive")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			a, err := c.ClaimAgent(cmd.Context(), claimRole, claimProject, claimWorkflow, claimTTL)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), a)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\trole=%s\tproject=%s\tworkflow=%s\texpires=%s\n",
				a.ID, a.AssignedRole, a.CurrentProject, a.CurrentWorkflowID, a.LeaseExpiresAt.Format("2006-01-02T15:04:05Z07:00"))
			return nil
		},
	}
	claimCmd.Flags().StringVar(&claimRole, "role", "", "Role name (required)")
	claimCmd.Flags().StringVar(&claimProject, "project", "", "Project name (required)")
	claimCmd.Flags().StringVar(&claimWorkflow, "workflow", "", "Workflow ID (required)")
	claimCmd.Flags().IntVar(&claimTTL, "ttl", 3600, "Lease duration in seconds")

	var renewWorkflow string
	var renewTTL int
	renewCmd := &cobra.Command{
		Use:   "renew <agent-id>",
		Short: "Extend an agent workflow lease",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if renewWorkflow == "" {
				return fmt.Errorf("--workflow is required")
			}
			if renewTTL <= 0 {
				return fmt.Errorf("--ttl must be positive")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.RenewAgentLease(cmd.Context(), args[0], renewWorkflow, renewTTL); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]any{
					"agent_id":          args[0],
					"workflow_id":       renewWorkflow,
					"lease_ttl_seconds": renewTTL,
					"status":            "renewed",
				})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Renewed lease for %s (workflow=%s, ttl=%ds)\n", args[0], renewWorkflow, renewTTL)
			return nil
		},
	}
	renewCmd.Flags().StringVar(&renewWorkflow, "workflow", "", "Workflow ID holding the lease (required)")
	renewCmd.Flags().IntVar(&renewTTL, "ttl", 3600, "New lease duration in seconds")

	var releaseWorkflow string
	releaseCmd := &cobra.Command{
		Use:   "release <agent-id>",
		Short: "Release an agent workflow lease",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if releaseWorkflow == "" {
				return fmt.Errorf("--workflow is required")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.ReleaseAgent(cmd.Context(), args[0], releaseWorkflow); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{
					"agent_id":    args[0],
					"workflow_id": releaseWorkflow,
					"status":      "released",
				})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Released lease for %s (workflow=%s)\n", args[0], releaseWorkflow)
			return nil
		},
	}
	releaseCmd.Flags().StringVar(&releaseWorkflow, "workflow", "", "Workflow ID holding the lease (required)")

	cmd.AddCommand(listCmd, claimCmd, renewCmd, releaseCmd)
	return cmd
}
