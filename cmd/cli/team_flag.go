// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
)

// selfTeam is the --team value that stands for the caller's own team.
const selfTeam = "me"

// resolveTeam turns a --team value into a team ID.
func resolveTeam(ctx context.Context, c *client.Client, ref string) (string, error) {
	if ref != selfTeam {
		return ref, nil
	}
	me, err := resolveSelfAgent(ctx, c)
	if err != nil {
		return "", err
	}
	return me.TeamID, nil
}

// bindOptionalTeamFlag adds a --team flag whose value may be omitted. Use
// splitTeamArgs to read it.
func bindOptionalTeamFlag(cmd *cobra.Command, team *string) {
	cmd.Flags().StringVar(team, "team", "", "Use the shared memory of this team (no value or \"me\" = your own team)")
	cmd.Flags().Lookup("team").NoOptDefVal = selfTeam
}

// splitTeamArgs returns the --team value ("" when the flag is absent) and the
// want positional arguments. Because the value is optional, pflag leaves the
// ID of "--team tm_x" among the positional arguments; it is picked out here.
func splitTeamArgs(cmd *cobra.Command, team string, args []string, want int) (string, []string, error) {
	given := cmd.Flags().Changed("team")
	if given && team == selfTeam && len(args) == want+1 {
		at := -1
		for i, a := range args {
			if want == 0 || a == selfTeam || strings.HasPrefix(a, "tm_") {
				if at >= 0 {
					return "", nil, errors.New("ambiguous team ID: use --team=<team-id>")
				}
				at = i
			}
		}
		if at < 0 {
			return "", nil, errors.New("cannot tell the team ID from the document ID: use --team=<team-id>")
		}
		team = args[at]
		args = append(append([]string{}, args[:at]...), args[at+1:]...)
	}
	if len(args) != want {
		return "", nil, fmt.Errorf("accepts %d arg(s), received %d", want, len(args))
	}
	if given && strings.TrimSpace(team) == "" {
		return "", nil, errors.New("--team must not be empty")
	}
	return team, args, nil
}
