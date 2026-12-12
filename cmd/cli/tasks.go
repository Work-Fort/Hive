// SPDX-License-Identifier: GPL-3.0-or-later
package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func validateTaskStatus(status string) error {
	switch status {
	case "pending", "in_progress", "completed":
		return nil
	default:
		return fmt.Errorf("invalid task status %q (want pending, in_progress, or completed)", status)
	}
}

func newTasksCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "tasks",
		Aliases: []string{"task"},
		Short:   "Manage team tasks",
		Example: "  hive tasks list --status pending\n" +
			"  hive tasks create --title \"Verify migration\" --description \"Run e2e\"\n" +
			"  hive tasks update tk_abc123 --status completed",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var listTeamID, listStatus string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List tasks for a team",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if listStatus != "" {
				if err := validateTaskStatus(listStatus); err != nil {
					return err
				}
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			teamID := listTeamID
			if teamID == "" {
				me, err := resolveSelfAgent(cmd.Context(), c)
				if err != nil {
					return err
				}
				teamID = me.TeamID
			}
			tasks, err := c.ListTeamTasks(cmd.Context(), teamID)
			if err != nil {
				return err
			}
			if listStatus != "" {
				filtered := make([]client.Task, 0, len(tasks))
				for _, t := range tasks {
					if t.Status == listStatus {
						filtered = append(filtered, t)
					}
				}
				tasks = filtered
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), tasks)
			}
			for _, t := range tasks {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t[%s]\t%s\tagent=%s\n", t.ID, t.Status, t.Title, t.AgentID)
			}
			return nil
		},
	}
	listCmd.Flags().StringVar(&listTeamID, "team", "", "Team ID (defaults to caller's team)")
	listCmd.Flags().StringVar(&listStatus, "status", "", "Filter by status: pending, in_progress, completed")

	getCmd := &cobra.Command{
		Use:   "get <task-id>",
		Short: "Get a task by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			t, err := c.GetTask(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), t)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t[%s]\t%s\n", t.ID, t.Status, t.Title)
			if t.Description != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "\n%s\n", t.Description)
			}
			return nil
		},
	}

	var createTeamID, createAgentID, createTitle, createDesc, createDescFile, createStatus, createFlowRef string
	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Create a team task",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if createTitle == "" {
				return fmt.Errorf("--title is required")
			}
			if createStatus != "" {
				if err := validateTaskStatus(createStatus); err != nil {
					return err
				}
			}
			desc, _, err := readTextInput(createDesc, createDescFile,
				cmd.Flags().Changed("description"), cmd.Flags().Changed("description-file"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			teamID := createTeamID
			if teamID == "" {
				me, err := resolveSelfAgent(cmd.Context(), c)
				if err != nil {
					return err
				}
				teamID = me.TeamID
			}
			t, err := c.CreateTask(cmd.Context(), client.CreateTaskInput{
				TeamID:      teamID,
				AgentID:     createAgentID,
				Title:       createTitle,
				Description: desc,
				Status:      createStatus,
				FlowTaskRef: createFlowRef,
			})
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), t)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t[%s]\t%s\n", t.ID, t.Status, t.Title)
			return nil
		},
	}
	createCmd.Flags().StringVar(&createTeamID, "team", "", "Team ID (defaults to caller's team)")
	createCmd.Flags().StringVar(&createAgentID, "agent", "", "Assigned agent ID")
	createCmd.Flags().StringVar(&createTitle, "title", "", "Task title (required)")
	createCmd.Flags().StringVar(&createDesc, "description", "", "Task description")
	createCmd.Flags().StringVar(&createDescFile, "description-file", "", "Read description from file path (or - for stdin)")
	createCmd.Flags().StringVar(&createStatus, "status", "", "Initial status: pending, in_progress, completed")
	createCmd.Flags().StringVar(&createFlowRef, "flow-task-ref", "", "Opaque workflow task reference")

	var updateTitle, updateDesc, updateDescFile, updateStatus, updateAgentID, updateFlowRef string
	var unassign bool
	updateCmd := &cobra.Command{
		Use:   "update <task-id>",
		Short: "Update a task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("agent") && unassign {
				return fmt.Errorf("specify either --agent or --unassign, not both")
			}
			if updateStatus != "" {
				if err := validateTaskStatus(updateStatus); err != nil {
					return err
				}
			}
			desc, descProvided, err := readTextInput(updateDesc, updateDescFile,
				cmd.Flags().Changed("description"), cmd.Flags().Changed("description-file"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			// Fetch existing task first so AgentID is preserved on partial updates.
			existing, err := c.GetTask(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			in := client.UpdateTaskInput{
				AgentID: existing.AgentID,
			}
			if cmd.Flags().Changed("title") {
				in.Title = updateTitle
			}
			if descProvided {
				in.Description = desc
			}
			if cmd.Flags().Changed("status") {
				in.Status = updateStatus
			}
			if cmd.Flags().Changed("flow-task-ref") {
				in.FlowTaskRef = updateFlowRef
			}
			if unassign {
				in.AgentID = ""
			} else if cmd.Flags().Changed("agent") {
				in.AgentID = updateAgentID
			}

			t, err := c.UpdateTask(cmd.Context(), args[0], in)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), t)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t[%s]\t%s\tagent=%s\n", t.ID, t.Status, t.Title, t.AgentID)
			return nil
		},
	}
	updateCmd.Flags().StringVar(&updateTitle, "title", "", "New task title")
	updateCmd.Flags().StringVar(&updateDesc, "description", "", "New task description")
	updateCmd.Flags().StringVar(&updateDescFile, "description-file", "", "Read description from file path (or - for stdin)")
	updateCmd.Flags().StringVar(&updateStatus, "status", "", "New status: pending, in_progress, completed")
	updateCmd.Flags().StringVar(&updateAgentID, "agent", "", "Assign task to agent ID")
	updateCmd.Flags().BoolVar(&unassign, "unassign", false, "Clear task agent assignment")
	updateCmd.Flags().StringVar(&updateFlowRef, "flow-task-ref", "", "New workflow task reference")

	deleteCmd := &cobra.Command{
		Use:   "delete <task-id>",
		Short: "Delete a task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteTask(cmd.Context(), args[0]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted task %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(listCmd, getCmd, createCmd, updateCmd, deleteCmd)
	return cmd
}
