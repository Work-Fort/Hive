// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

const teamGrantWarning = "Granting a role to a team lets anyone who can add members to that team hand out the role."

// newRoleGrantCmds returns the commands for the roles of people.
func newRoleGrantCmds(opts *cliclient.Options, jsonOut *bool) []*cobra.Command {
	var user, team string

	// change builds grant and revoke.
	change := func(use, short, status, done string, toUser, toTeam func(c *client.Client, ctx context.Context, holder, roleID string) error) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <role-id> (--user <oidc-sub> | --team <team-id>)",
			Short: short,
			Long: short + ".\n\nNeeds the rights to change the role: role:write for its owning team (a \"*\" grant without an owner), and role:lock while it is locked. --team also needs team:manage on that team.\n\n" +
				teamGrantWarning + " Agents never get roles from this, and it gives no rights in Hive: other services read the roles from the team directory.",
			Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := newClient(cmd, opts)
				if err != nil {
					return err
				}
				out := map[string]string{"role_id": args[0], "status": status}
				kind, holder, call := "user", user, toUser
				if cmd.Flags().Changed("team") {
					kind, holder, call = "team", team, toTeam
				}
				if holder == "" {
					return fmt.Errorf("--%s must not be empty", kind)
				}
				if err := call(c, cmd.Context(), holder, args[0]); err != nil {
					return err
				}
				if *jsonOut {
					out[kind] = holder
					return writeJSON(cmd.OutOrStdout(), out)
				}
				fmt.Fprintf(cmd.OutOrStdout(), done+"\n", args[0], kind, holder)
				return nil
			},
		}
	}
	grantCmd := change("grant", "Grant a role to a person, or to the people of a team", "granted", "Granted role %s to %s %s",
		(*client.Client).GrantUserRole, (*client.Client).GrantTeamRole)
	revokeCmd := change("revoke", "Revoke a role from a person, or from the people of a team", "revoked", "Revoked role %s from %s %s",
		(*client.Client).RevokeUserRole, (*client.Client).RevokeTeamRole)

	grantsCmd := &cobra.Command{
		Use:   "grants (--user <oidc-sub> | --team <team-id>)",
		Short: "List the roles granted directly to a person, or to the people of a team",
		Long:  "List the roles granted directly to a person, or to the people of a team. \"hive teams directory\" shows all roles that a person holds.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			kind, holder, list := "user", user, c.ListUserRoles
			if cmd.Flags().Changed("team") {
				kind, holder, list = "team", team, c.ListTeamRoles
			}
			if holder == "" {
				return fmt.Errorf("--%s must not be empty", kind)
			}
			roles, err := list(cmd.Context(), holder)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), roles)
			}
			for _, r := range roles {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s%s\n", r.ID, r.Name, lockSuffix(&r))
			}
			return nil
		},
	}

	cmds := []*cobra.Command{grantCmd, revokeCmd, grantsCmd}
	for _, c := range cmds {
		c.Flags().StringVar(&user, "user", "", "The person's exact OIDC sub, not their username")
		c.Flags().StringVar(&team, "team", "", "Team ID")
		c.MarkFlagsOneRequired("user", "team")
		c.MarkFlagsMutuallyExclusive("user", "team")
	}
	return cmds
}
