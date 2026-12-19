// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newDevicesCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "devices",
		Short: "Manage who may use your devices (Scope Device Bridge)",
		Long: "Your devices are keyed on kind and serial (not Nexus's per-connect device ID). You can always use your own\n" +
			"devices; agents and teams on a device's allow-list may use it when they also hold device:use.\n" +
			"Only the owner, signed in with OIDC, manages a device's allow-list.",
		Example: "  hive devices grants list android R58M123\n" +
			"  hive devices grants add android R58M123 --agent dev-claude --team mobile\n" +
			"  hive devices grants remove android R58M123 --agent dev-claude\n" +
			"  hive devices grants set android R58M123 --team mobile\n" +
			"  hive devices grants clear android R58M123",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	grantsCmd := &cobra.Command{Use: "grants", Short: "List and change the allow-list of one of your devices"}
	cmd.AddCommand(grantsCmd)

	show := func(cmd *cobra.Command, g *client.DeviceGrants) error {
		if jsonOut {
			return writeJSON(cmd.OutOrStdout(), g)
		}
		if len(g.Grants) == 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "No grants: only you can use %s/%s\n", g.Kind, g.Serial)
			return nil
		}
		for _, e := range g.Grants {
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", e.Kind, e.ID)
		}
		return nil
	}

	grantsCmd.AddCommand(&cobra.Command{
		Use:   "list <kind> <serial>",
		Short: "List the agents and teams that may use the device",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			g, err := c.GetDeviceGrants(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return show(cmd, g)
		},
	})

	// change registers a command that edits the allow-list from --agent and
	// --team flags.
	change := func(use, short string, edit func(cur, flags []client.DeviceGrant) []client.DeviceGrant, needFlags bool) {
		var agents, teams []string
		c := &cobra.Command{
			Use:   use + " <kind> <serial>",
			Short: short,
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				flags := make([]client.DeviceGrant, 0, len(agents)+len(teams))
				for _, a := range agents {
					flags = append(flags, client.DeviceGrant{Kind: "agent", ID: a})
				}
				for _, t := range teams {
					flags = append(flags, client.DeviceGrant{Kind: "team", ID: t})
				}
				if needFlags && len(flags) == 0 {
					return fmt.Errorf("name at least one --agent or --team")
				}
				cl, err := newClient(cmd, &opts)
				if err != nil {
					return err
				}
				var cur []client.DeviceGrant
				if use != "set" {
					g, err := cl.GetDeviceGrants(cmd.Context(), args[0], args[1])
					if err != nil {
						return err
					}
					cur = g.Grants
				}
				g, err := cl.PutDeviceGrants(cmd.Context(), args[0], args[1], edit(cur, flags))
				if err != nil {
					return err
				}
				return show(cmd, g)
			},
		}
		c.Flags().StringSliceVar(&agents, "agent", nil, "Agent ID (repeatable)")
		c.Flags().StringSliceVar(&teams, "team", nil, "Team ID or name (repeatable)")
		grantsCmd.AddCommand(c)
	}
	same := func(a, b client.DeviceGrant) bool { return a.Kind == b.Kind && a.ID == b.ID }
	change("set", "Replace the allow-list (no flags: only you may use the device)",
		func(_, flags []client.DeviceGrant) []client.DeviceGrant { return flags }, false)
	change("add", "Add agents or teams to the allow-list",
		func(cur, flags []client.DeviceGrant) []client.DeviceGrant {
			for _, f := range flags {
				if !slices.ContainsFunc(cur, func(g client.DeviceGrant) bool { return same(g, f) }) {
					cur = append(cur, f)
				}
			}
			return cur
		}, true)
	change("remove", "Remove agents or teams from the allow-list",
		func(cur, flags []client.DeviceGrant) []client.DeviceGrant {
			return slices.DeleteFunc(cur, func(g client.DeviceGrant) bool {
				return slices.ContainsFunc(flags, func(f client.DeviceGrant) bool { return same(g, f) })
			})
		}, true)

	grantsCmd.AddCommand(&cobra.Command{
		Use:   "clear <kind> <serial>",
		Short: "Remove the whole allow-list: only you may use the device",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteDeviceGrants(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"status": "cleared"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Cleared the grants of %s/%s\n", args[0], args[1])
			return nil
		},
	})
	return cmd
}
