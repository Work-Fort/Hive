// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// projectIDPrefix starts every project ID. A project name can't have a "_".
const projectIDPrefix = "prj_"

// newProjectLeadsCmd returns the commands for the Leads of a project.
func newProjectLeadsCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "leads",
		Short: "Show or replace the Leads of a project",
		Example: "  hive project leads get sharkfin\n" +
			"  hive project leads set sharkfin sharkfin-lead",
	}

	getCmd := &cobra.Command{
		Use:     "get <project-name-or-id>",
		Aliases: []string{"list"},
		Short:   "Show the Leads of a project and their revision",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			leads, err := c.GetProjectLeads(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return writeProjectLeads(cmd, c, leads, *jsonOut)
		},
	}

	var clearAll bool
	var revision int64
	setCmd := &cobra.Command{
		Use:   "set <project-name-or-id> (<agent-id>... | --clear)",
		Short: "Replace the Leads of a project",
		Long: "Replaces all Leads of a project with the given agents, or removes them all with\n" +
			"--clear. Needs project:lead:manage on the project's team. Each Lead must be an\n" +
			"active agent of that team, and an agent can't add itself.\n\n" +
			"Without --revision it replaces the current Leads, whatever they are. With\n" +
			"--revision (from hive project leads get) it is refused if they changed since. Then\n" +
			"give the project ID, because a name may belong to another project by now.",
		Example: "  hive project leads set sharkfin sharkfin-lead\n" +
			"  hive project leads set prj_abc123 sharkfin-lead sharkfin-dev --revision 3\n" +
			"  hive project leads set sharkfin --clear",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, agentIDs := args[0], args[1:]
			hasRevision := cmd.Flags().Changed("revision")
			switch {
			case clearAll && len(agentIDs) > 0:
				return errors.New("give agent IDs or --clear, not both")
			case !clearAll && len(agentIDs) == 0:
				return errors.New("give at least one agent ID, or --clear to remove all Leads")
			case hasRevision && revision < 1:
				return errors.New("--revision must be 1 or higher")
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			// The PUT takes only the project ID.
			projectID := ref
			if !hasRevision || !strings.HasPrefix(ref, projectIDPrefix) {
				current, err := c.GetProjectLeads(cmd.Context(), ref)
				if err != nil {
					return err
				}
				projectID = current.GetProjectId()
				if !hasRevision {
					revision = current.GetRevision()
				}
			}
			leads, err := c.SetProjectLeads(cmd.Context(), projectID, revision, agentIDs)
			if err != nil {
				return err
			}
			return writeProjectLeads(cmd, c, leads, *jsonOut)
		},
	}
	setCmd.Flags().BoolVar(&clearAll, "clear", false, "Remove all Leads")
	setCmd.Flags().Int64Var(&revision, "revision", 0, "Refuse the change unless this is the current revision (default: read it first)")

	cmd.AddCommand(getCmd, setCmd)
	return cmd
}

func writeProjectLeads(cmd *cobra.Command, c *client.Client, leads *hivev1.ProjectLeadsResponse, jsonOut bool) error {
	if jsonOut {
		return writeProtoJSON(cmd.OutOrStdout(), leads)
	}
	printProjectLeads(cmd.OutOrStdout(), projectName(cmd.Context(), c, leads.GetProjectId()), leads)
	return nil
}

// projectName returns the name of a project for display, or "-" when it can't
// be read: project:lead:manage gives access to the Leads but not the project.
func projectName(ctx context.Context, c *client.Client, id string) string {
	p, err := c.GetProject(ctx, id)
	if err != nil {
		return "-"
	}
	return p.Name
}

func printProjectLeads(w io.Writer, name string, leads *hivev1.ProjectLeadsResponse) {
	ids := "-"
	if len(leads.GetLeadAgentIds()) > 0 {
		ids = strings.Join(leads.GetLeadAgentIds(), ",")
	}
	fmt.Fprintf(w, "%s\t%s\trevision=%d\tleads=%s\n", leads.GetProjectId(), name, leads.GetRevision(), ids)
}
