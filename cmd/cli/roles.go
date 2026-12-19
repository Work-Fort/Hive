// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newRolesCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "roles",
		Aliases: []string{"role"},
		Short:   "Manage Hive role definitions and inheritance",
		Example: "  hive roles list\n  hive roles create developer\n  hive roles create go-dev --parent rl_abc123",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var listParent string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List roles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			roles, err := c.ListRoles(cmd.Context(), listParent)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), roles)
			}
			for _, r := range roles {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tparent=%s%s\n", r.ID, r.Name, r.ParentID, builtinSuffix(r.Builtin, r.BuiltinVersion))
			}
			return nil
		},
	}
	listCmd.Flags().StringVar(&listParent, "parent", "", "Filter by parent role ID")

	getCmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Get a role by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			r, err := c.GetRole(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tparent=%s%s\n", r.ID, r.Name, r.ParentID, builtinSuffix(r.Builtin, r.BuiltinVersion))
			return nil
		},
	}

	var createParent string
	createCmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a role",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			r, err := c.CreateRole(cmd.Context(), args[0], createParent)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tparent=%s%s\n", r.ID, r.Name, r.ParentID, builtinSuffix(r.Builtin, r.BuiltinVersion))
			return nil
		},
	}
	createCmd.Flags().StringVar(&createParent, "parent", "", "Optional parent role ID")

	var updateName string
	var updateParent string
	var clearParent bool
	updateCmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update a role name or parent",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			existing, err := c.GetRole(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			name := existing.Name
			if cmd.Flags().Changed("name") {
				name = updateName
			}
			parent := existing.ParentID
			if clearParent {
				parent = ""
			} else if cmd.Flags().Changed("parent") {
				parent = updateParent
			}
			r, err := c.UpdateRole(cmd.Context(), args[0], name, parent)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tparent=%s%s\n", r.ID, r.Name, r.ParentID, builtinSuffix(r.Builtin, r.BuiltinVersion))
			return nil
		},
	}
	updateCmd.Flags().StringVar(&updateName, "name", "", "New role name")
	updateCmd.Flags().StringVar(&updateParent, "parent", "", "New parent role ID")
	updateCmd.Flags().BoolVar(&clearParent, "clear-parent", false, "Clear parent role ID (make root role)")

	deleteCmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a role",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteRole(cmd.Context(), args[0]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted role %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(listCmd, getCmd, createCmd, updateCmd, deleteCmd)
	return cmd
}

// builtinSuffix marks built-in roles in plain-text listings.
func builtinSuffix(builtin bool, version int) string {
	if !builtin {
		return ""
	}
	return fmt.Sprintf("\tbuiltin=v%d", version)
}
