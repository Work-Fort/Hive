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

func printTeam(cmd *cobra.Command, t *client.Team) {
	locked := ""
	if t.RolesLocked {
		locked = "\troles locked"
	}
	if t.Memory == "disabled" {
		locked += "\tmemory disabled"
	}
	if t.OrgMemory != "" && t.OrgMemory != client.OrgMemoryFull {
		locked += "\torg memory " + t.OrgMemory
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s%s\n", t.ID, t.Name, t.Slug, locked)
}

// checkOrgMemory reads the team back when want is none. An older Hive may
// ignore the setting and still answer with success.
func checkOrgMemory(cmd *cobra.Command, c *client.Client, teamID, want string) error {
	if want != client.OrgMemoryNone {
		return nil
	}
	t, err := c.GetTeam(cmd.Context(), teamID)
	if err != nil {
		return fmt.Errorf("check org_memory of team %s: %w", teamID, err)
	}
	if !t.WithoutOrgMemory() {
		return fmt.Errorf("team %s was saved, but its org_memory is %q, not %q: its agents still get organization memory (is this Hive too old?)", teamID, t.OrgMemory, client.OrgMemoryNone)
	}
	return nil
}

func printMember(cmd *cobra.Command, prefix string, m client.DirectoryMember) {
	holder := ""
	if m.CanHoldHandle {
		holder = "\tcan-hold-handle"
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s%s\t%s\t%s%s\n", prefix, m.Kind, m.Principal, m.Username, holder)
}

func newTeamsCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "teams",
		Aliases: []string{"team"},
		Short:   "Manage Hive teams",
		Example: "  hive teams list\n  hive teams create Engineering --slug engineering --sharkfin-handle eng --json\n  hive teams directory\n  hive teams members list tm_abc123",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var createIn client.CreateTeamInput
	var updateName, updateDisplay, updateHandle, updateMemory, updateOrgMemory string
	var updateLockRoles bool

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List all teams",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			teams, err := c.ListTeams(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), teams)
			}
			for _, t := range teams {
				printTeam(cmd, &t)
			}
			return nil
		},
	}

	getCmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Get a team by ID",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			t, err := c.GetTeam(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), t)
			}
			printTeam(cmd, t)
			return nil
		},
	}

	createCmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a team",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			createIn.Name = args[0]
			t, err := c.CreateTeamWithInput(cmd.Context(), createIn)
			if err != nil {
				return err
			}
			if err := checkOrgMemory(cmd, c, t.ID, createIn.OrgMemory); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), t)
			}
			printTeam(cmd, t)
			return nil
		},
	}

	createCmd.Flags().StringVar(&createIn.Slug, "slug", "", "Immutable cross-service identifier (default: derived from the name)")
	createCmd.Flags().StringVar(&createIn.DisplayName, "display-name", "", "Display name (default: the name)")
	createCmd.Flags().StringVar(&createIn.SharkfinHandle, "sharkfin-handle", "", "Sharkfin mention handle, without the @")

	createCmd.Flags().StringVar(&createIn.OrgMemory, "org-memory", "", "Organization memory for the team's agents: full (default) or none")

	updateCmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Change a team's name, display name or Sharkfin handle",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var in client.UpdateTeamInput
			if cmd.Flags().Changed("name") {
				in.Name = &updateName
			}
			if cmd.Flags().Changed("display-name") {
				in.DisplayName = &updateDisplay
			}
			if cmd.Flags().Changed("sharkfin-handle") {
				in.SharkfinHandle = &updateHandle
			}
			if cmd.Flags().Changed("lock-roles") {
				in.RolesLocked = &updateLockRoles
			}
			if cmd.Flags().Changed("memory") {
				in.Memory = &updateMemory
			}
			if cmd.Flags().Changed("org-memory") {
				in.OrgMemory = &updateOrgMemory
			}
			if in == (client.UpdateTeamInput{}) {
				return fmt.Errorf("at least one of --name, --display-name, --sharkfin-handle, --lock-roles, --memory or --org-memory is required")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			t, err := c.UpdateTeamWithInput(cmd.Context(), args[0], in)
			if err != nil {
				return err
			}
			if err := checkOrgMemory(cmd, c, t.ID, updateOrgMemory); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), t)
			}
			printTeam(cmd, t)
			return nil
		},
	}
	updateCmd.Flags().StringVar(&updateName, "name", "", "New team name")
	updateCmd.Flags().StringVar(&updateDisplay, "display-name", "", "New display name")
	updateCmd.Flags().BoolVar(&updateLockRoles, "lock-roles", false, "Lock (true) or unlock (false) the roles of the team; needs role:lock for the team")
	updateCmd.Flags().StringVar(&updateHandle, "sharkfin-handle", "", "New Sharkfin mention handle (empty to clear)")
	updateCmd.Flags().StringVar(&updateMemory, "memory", "", "Memory switch: enabled, or disabled to give the team's agents no memory and refuse memory writes; needs team:manage")
	updateCmd.Flags().StringVar(&updateOrgMemory, "org-memory", "", "Organization memory for the team's agents: full or none; back to full needs team:manage for all teams")

	deleteCmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a team (its name and slug stay reserved)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteTeam(cmd.Context(), args[0]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted team %s\n", args[0])
			return nil
		},
	}

	var ifNoneMatch string
	directoryCmd := &cobra.Command{
		Use:   "directory",
		Short: "Show all teams with their effective members",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			dir, err := c.GetTeamDirectory(cmd.Context(), ifNoneMatch)
			if errors.Is(err, client.ErrNotModified) {
				if jsonOut {
					return writeJSON(cmd.OutOrStdout(), map[string]string{"etag": ifNoneMatch, "status": "not_modified"})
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
			for _, t := range dir.Teams {
				handle := ""
				if t.SharkfinHandle != nil {
					handle = "\t@" + *t.SharkfinHandle
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s%s\n", t.Slug, t.DisplayName, handle)
				for _, m := range t.Members {
					printMember(cmd, "  ", m.DirectoryMember)
					if len(m.RoleIDs) > 0 {
						fmt.Fprintf(cmd.OutOrStdout(), "    roles\t%s\n", strings.Join(m.RoleIDs, ","))
					}
				}
			}
			return nil
		},
	}
	directoryCmd.Flags().StringVar(&ifNoneMatch, "if-none-match", "", "etag of a previous directory; reports when nothing changed")

	cmd.AddCommand(listCmd, getCmd, createCmd, updateCmd, deleteCmd, directoryCmd, newTeamMembersCmd(&opts, &jsonOut))
	return cmd
}

func newTeamMembersCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "members",
		Short: "Manage team members",
		Example: "  hive teams members add tm_abc123 --kind agent --principal agent-eng-worker --can-hold-handle\n" +
			"  hive teams members remove tm_abc123 --kind user --principal <oidc-sub>",
	}

	listCmd := &cobra.Command{
		Use:   "list <team-id>",
		Short: "List effective members, including agents whose primary team it is",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			members, err := c.ListTeamMembers(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), members)
			}
			for _, m := range members {
				printMember(cmd, "", m.DirectoryMember)
			}
			return nil
		},
	}

	var in client.DirectoryMember
	addCmd := &cobra.Command{
		Use:   "add <team-id>",
		Short: "Add a member, or replace its username and handle permission",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			m, err := c.UpsertTeamMember(cmd.Context(), args[0], in)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), m)
			}
			printMember(cmd, "", m.DirectoryMember)
			return nil
		},
	}
	addCmd.Flags().StringVar(&in.Username, "username", "", "Exact Sharkfin username (agents: defaults to the principal)")
	addCmd.Flags().BoolVar(&in.CanHoldHandle, "can-hold-handle", false, "Allow the member to hold the team's Sharkfin handle")

	removeCmd := &cobra.Command{
		Use:   "remove <team-id>",
		Short: "Remove an explicit member",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			if err := c.RemoveTeamMember(cmd.Context(), args[0], in.Kind, in.Principal); err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{
					"team_id": args[0], "kind": in.Kind, "principal": in.Principal, "status": "removed",
				})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed %s %s from team %s\n", in.Kind, in.Principal, args[0])
			return nil
		},
	}

	for _, c := range []*cobra.Command{addCmd, removeCmd} {
		c.Flags().StringVar(&in.Kind, "kind", "agent", "Member kind: agent or user")
		c.Flags().StringVar(&in.Principal, "principal", "", "Agent ID (not its display name), or the user's OIDC sub (required)")
		_ = c.MarkFlagRequired("principal")
	}

	cmd.AddCommand(listCmd, addCmd, removeCmd)
	return cmd
}
