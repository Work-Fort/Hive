// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newAgentsCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "agents",
		Aliases: []string{"agent"},
		Short:   "Manage Hive agents, role assignments, and caller identity",
		Example: "  hive agents me\n" +
			"  hive agents provisioning\n" +
			"  hive agents list --team tm_abc123\n" +
			"  hive agents set-roles agent-alpha --role rl_dev:1 --role rl_base:2",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	meCmd := &cobra.Command{
		Use:   "me",
		Short: "Show caller's own agent record",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			a, err := c.GetMe(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), a)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tteam=%s\tmodel=%s\truntime=%s%s\n",
				a.ID, a.Name, a.TeamID, a.Model, a.Runtime, leadSuffix(a.LeadID)+toolSetSuffix(a.ToolSet)+projectSuffix(a.Project)+switchSuffix(a.Switch)+accessSuffix(a.AccessState))
			return nil
		},
	}

	provCmd := &cobra.Command{
		Use:   "provisioning [id]",
		Short: "Fetch composed provisioning bundle for caller or target agent",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			var targetID string
			if len(args) == 1 {
				targetID = strings.TrimSpace(args[0])
			}
			return runProvisioning(cmd, c, targetID, "", "", client.ProvisioningOptions{}, jsonOut)
		},
	}

	var listTeamID, listLeadID string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List agents",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			agents, err := c.ListAgentsWithFilter(cmd.Context(), client.ListAgentsFilter{TeamID: listTeamID, LeadID: listLeadID})
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), agents)
			}
			for _, a := range agents {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tteam=%s\tmodel=%s\truntime=%s%s\n",
					a.ID, a.Name, a.TeamID, a.Model, a.Runtime, leadSuffix(a.LeadID)+toolSetSuffix(a.ToolSet)+projectSuffix(a.Project)+switchSuffix(a.Switch)+accessSuffix(a.AccessState))
			}
			return nil
		},
	}
	listCmd.Flags().StringVar(&listTeamID, "team", "", "Filter by team ID")
	listCmd.Flags().StringVar(&listLeadID, "lead", "", "Filter to direct reports of this agent ID")

	getCmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Get an agent and its role assignments",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			a, err := c.GetAgent(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), a)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tteam=%s\tmodel=%s\truntime=%s%s\troles=%d\n",
				a.ID, a.Name, a.TeamID, a.Model, a.Runtime, leadSuffix(a.LeadID)+toolSetSuffix(a.ToolSet)+projectSuffix(a.Project)+switchSuffix(a.Switch)+accessSuffix(a.AccessState), len(a.Roles))
			return nil
		},
	}

	var createID, createName, createTeamID, createModel, createRuntime, createLeadID, createNexusVMID, createToolSet, createProject string
	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Create an agent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if createID == "" || createName == "" || createTeamID == "" {
				return fmt.Errorf("--id, --name, and --team are required")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			a, err := c.CreateAgentWithInput(cmd.Context(), client.CreateAgentInput{
				ID: createID, Name: createName, TeamID: createTeamID,
				Model: createModel, Runtime: createRuntime, LeadID: createLeadID, NexusVMID: createNexusVMID, ToolSet: createToolSet, Project: createProject,
			})
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), a)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tteam=%s%s\n", a.ID, a.Name, a.TeamID, leadSuffix(a.LeadID)+toolSetSuffix(a.ToolSet)+projectSuffix(a.Project)+switchSuffix(a.Switch)+accessSuffix(a.AccessState))
			return nil
		},
	}
	createCmd.Flags().StringVar(&createID, "id", "", "Canonical agent ID (required)")
	createCmd.Flags().StringVar(&createName, "name", "", "Agent display name (required)")
	createCmd.Flags().StringVar(&createTeamID, "team", "", "Team ID (required)")
	createCmd.Flags().StringVar(&createModel, "model", "", "LLM model identifier")
	createCmd.Flags().StringVar(&createRuntime, "runtime", "", "Runtime variant")
	createCmd.Flags().StringVar(&createLeadID, "lead", "", "Agent ID this agent reports to")
	createCmd.Flags().StringVar(&createNexusVMID, "nexus-vm-id", "", "Nexus VM the agent runs in (enables replacement)")
	createCmd.Flags().StringVar(&createToolSet, "tool-set", "", "Tool set whose images the agent runs on")
	createCmd.Flags().StringVar(&createProject, "project", "", "Name of the project the agent works on")

	var updateName, updateTeamID, updateModel, updateRuntime, updateLeadID, updateNexusVMID, updateToolSet, updateProject string
	updateCmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update an agent",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			existing, err := c.GetAgent(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			name := existing.Name
			if cmd.Flags().Changed("name") {
				name = updateName
			}
			teamID := existing.TeamID
			if cmd.Flags().Changed("team") {
				teamID = updateTeamID
			}
			model := existing.Model
			if cmd.Flags().Changed("model") {
				model = updateModel
			}
			runtime := existing.Runtime
			if cmd.Flags().Changed("runtime") {
				runtime = updateRuntime
			}
			in := client.UpdateAgentInput{Name: name, TeamID: teamID, Model: model, Runtime: runtime}
			if cmd.Flags().Changed("lead") {
				// Only send lead_id when --lead was given: omitted leaves the
				// lead unchanged, --lead "" clears it.
				lead := updateLeadID
				in.LeadID = &lead
			}
			if cmd.Flags().Changed("nexus-vm-id") {
				in.NexusVMID = &updateNexusVMID
			}
			if cmd.Flags().Changed("tool-set") {
				in.ToolSet = &updateToolSet
			}
			if cmd.Flags().Changed("project") {
				in.Project = &updateProject
			}
			a, err := c.UpdateAgentWithInput(cmd.Context(), args[0], in)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), a)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\tteam=%s\tmodel=%s\truntime=%s%s\n",
				a.ID, a.Name, a.TeamID, a.Model, a.Runtime, leadSuffix(a.LeadID)+toolSetSuffix(a.ToolSet)+projectSuffix(a.Project)+switchSuffix(a.Switch)+accessSuffix(a.AccessState))
			return nil
		},
	}
	updateCmd.Flags().StringVar(&updateName, "name", "", "New agent name")
	updateCmd.Flags().StringVar(&updateTeamID, "team", "", "New team ID")
	updateCmd.Flags().StringVar(&updateModel, "model", "", "New LLM model identifier")
	updateCmd.Flags().StringVar(&updateRuntime, "runtime", "", "New runtime variant")
	updateCmd.Flags().StringVar(&updateLeadID, "lead", "", "Agent ID this agent reports to (empty string clears)")
	updateCmd.Flags().StringVar(&updateNexusVMID, "nexus-vm-id", "", "Nexus VM the agent runs in (empty string clears)")
	updateCmd.Flags().StringVar(&updateToolSet, "tool-set", "", "Tool set whose images the agent runs on from its next replacement (empty string clears)")
	updateCmd.Flags().StringVar(&updateProject, "project", "", "Name of the project the agent works on (empty string clears)")

	var deleteForce bool
	deleteCmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete an agent and its Nexus VM",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			var delOpts []client.DeleteAgentOption
			if deleteForce {
				delOpts = append(delOpts, client.ForceDelete())
			}
			if err := c.DeleteAgent(cmd.Context(), args[0], delOpts...); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted agent %s\n", args[0])
			return nil
		},
	}

	deleteCmd.Flags().BoolVar(&deleteForce, "force", false, "Delete the agent also when Nexus is unreachable; its VM may still exist on that host")

	var roleSpecs []string
	setRolesCmd := &cobra.Command{
		Use:   "set-roles <agent-id>",
		Short: "Replace role assignments for an agent",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			assignments, err := parseRoleAssignments(roleSpecs)
			if err != nil {
				return err
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			updated, err := c.SetAgentRoles(cmd.Context(), args[0], assignments)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), updated)
			}
			for _, ar := range updated {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\trole=%s\tpriority=%d\n", ar.AgentID, ar.RoleID, ar.Priority)
			}
			return nil
		},
	}
	setRolesCmd.Flags().StringSliceVar(&roleSpecs, "role", nil, "Role assignment <role-id>[:priority] (repeatable; omit all --role flags to clear)")

	replaceCmd := &cobra.Command{
		Use:   "replace <id>",
		Short: "Replace an agent's VM contents gracefully (finishes the current turn first)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			r, err := c.ReplaceAgent(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			printReplacement(cmd.OutOrStdout(), *r)
			return nil
		},
	}

	replacementsCmd := &cobra.Command{
		Use:   "replacements <id>",
		Short: "List an agent's replacements, newest first",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			list, err := c.ListAgentReplacements(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), list)
			}
			if l := list.Lock; l != nil {
				fmt.Fprintf(cmd.OutOrStdout(), "locked by %s until %s\n", l.Holder, l.ExpiresAt.Format(time.RFC3339))
			}
			for _, r := range list.Replacements {
				printReplacement(cmd.OutOrStdout(), r)
			}
			return nil
		},
	}

	recoverCmd := &cobra.Command{
		Use:   "recover <id>",
		Short: "Recover an agent that cannot start to its last verified image and own profile",
		Long: "Hive queues a recovery only when Nexus gave up restarting the agent's VM and its Adjutant\n" +
			"reports start_failed, and at most once per change of image and profile. Otherwise it says why not.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			res, err := c.RecoverAgent(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			out := cmd.OutOrStdout()
			fmt.Fprint(out, res.Action)
			if res.Reason != "" {
				fmt.Fprintf(out, "\treason=%s", res.Reason)
			}
			if res.UnhealthyReason != "" {
				fmt.Fprintf(out, "\tunhealthy_reason=%s", res.UnhealthyReason)
			}
			if res.LockHolder != "" {
				fmt.Fprintf(out, "\tlock_holder=%s", res.LockHolder)
			}
			if res.Action == "queued" {
				fmt.Fprintf(out, "\trevert_image=%t\trevert_profile=%t", res.RevertImage, res.RevertProfile)
				if res.TargetImage != "" {
					fmt.Fprintf(out, "\ttarget_image=%s", res.TargetImage)
				}
			}
			fmt.Fprintln(out)
			if res.Replacement != nil {
				printReplacement(out, *res.Replacement)
			}
			return nil
		},
	}

	var setImage, setSource string
	var setCurrent bool
	verifiedCmd := &cobra.Command{
		Use:   "verified-state <id>",
		Short: "Show, or record, the state automatic recovery returns an agent to",
		Long: "Without flags, shows the agent's last verified image and own profile. With --set-image, records\n" +
			"that the agent runs fine on that image with its current own profile; --set-current takes the\n" +
			"image Nexus reports for its VM.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			var st *client.AgentVerifiedState
			if setImage != "" || setCurrent {
				if setImage != "" && setCurrent {
					return fmt.Errorf("--set-image and --set-current exclude each other")
				}
				st, err = c.PutAgentVerifiedState(cmd.Context(), args[0], client.VerifiedStateRequest{Image: setImage, Source: setSource})
			} else {
				st, err = c.GetAgentVerifiedState(cmd.Context(), args[0])
			}
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), st)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "%s\timage=%s\tmanaged_image=%s\tsource=%s\tverified=%s", st.AgentID, st.VerifiedImage,
				st.LastManagedImage, st.VerifiedSource, st.VerifiedAt.Format(time.RFC3339))
			if p := st.VerifiedProfile; p != nil {
				fmt.Fprintf(out, "\taccount=%s\tmodel=%s", p.Account, p.Model)
			} else if st.VerifiedProfileSaved {
				fmt.Fprint(out, "\town_profile=none")
			}
			fmt.Fprintf(out, "\trevision=%d", st.VerifiedProfileRevision)
			if st.LastRecoveryReplacementID != "" {
				fmt.Fprintf(out, "\tlast_recovery=%s", st.LastRecoveryReplacementID)
			}
			fmt.Fprintln(out)
			return nil
		},
	}
	verifiedCmd.Flags().StringVar(&setImage, "set-image", "", "Record this image as verified, with the agent's current own profile")
	verifiedCmd.Flags().BoolVar(&setCurrent, "set-current", false, "Record the image Nexus reports for the agent's VM as verified")
	verifiedCmd.Flags().StringVar(&setSource, "source", "", "Label of who verified it (default external)")

	switchCmd := func(use, short, long string, do func(*cobra.Command, *client.Client, string) (*client.Agent, error)) *cobra.Command {
		return &cobra.Command{
			Use: use, Short: short, Long: long, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := newClient(cmd, &opts)
				if err != nil {
					return err
				}
				a, err := do(cmd, c, args[0])
				if err != nil {
					return err
				}
				if jsonOut {
					return writeJSON(cmd.OutOrStdout(), a)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s%s\n", a.ID, a.Name, switchSuffix(a.Switch)+accessSuffix(a.AccessState))
				return nil
			},
		}
	}
	var disableNow bool
	disableCmd := switchCmd("disable <id>", "Take an agent offline until it is switched on again",
		"Stops the agent's VM after its current turn, however long that takes, and keeps it stopped.\n"+
			"Nothing is deleted. The command returns at once; follow the progress with 'hive agents get <id>'.\n"+
			"Repeat it with --now to stop an agent that is still finishing its turn.",
		func(cmd *cobra.Command, c *client.Client, id string) (*client.Agent, error) {
			return c.SwitchOffAgent(cmd.Context(), id, disableNow)
		})
	disableCmd.Flags().BoolVar(&disableNow, "now", false, "Stop at once; the current turn is lost")
	enableCmd := switchCmd("enable <id>", "Bring an agent back that was switched off",
		"Starts the agent's VM with its current profile and image, or cancels a switch-off that has not\n"+
			"stopped it yet. Run it again to retry an agent that failed to start. The command returns at once;\n"+
			"follow the progress with 'hive agents get <id>'.",
		func(cmd *cobra.Command, c *client.Client, id string) (*client.Agent, error) {
			return c.SwitchOnAgent(cmd.Context(), id)
		})

	var loadedAt string
	loadedCmd := &cobra.Command{
		Use:   "loaded-documents <id>",
		Short: "Show which document versions an agent had loaded at a time",
		Long: "Provisioning records the versions of the documents it served to an agent whenever that set changes.\n" +
			"Shows the set that held at --at (default now). A purged version has no title; documents you may not read are only counted.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var at time.Time
			if loadedAt != "" {
				t, err := parseWhen(loadedAt)
				if err != nil {
					return fmt.Errorf("invalid --at %q: use a date (2026-12-01) or an RFC 3339 time", loadedAt)
				}
				at = t
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			out, err := c.GetLoadedDocuments(cmd.Context(), strings.TrimSpace(args[0]), at)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Recorded at %s\n", out.RecordedAt.UTC().Format(time.RFC3339))
			for _, d := range out.Documents {
				title := d.Title
				if !d.HasContent {
					title = "(purged)"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\tv%d\t%s\t%s\n", d.DocumentID, d.Number, d.Kind, title)
			}
			if out.Hidden > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%d more you may not read\n", out.Hidden)
			}
			return nil
		},
	}
	loadedCmd.Flags().StringVar(&loadedAt, "at", "", "Date or RFC 3339 time (default now)")

	cmd.AddCommand(loadedCmd, disableCmd, enableCmd, meCmd, provCmd, listCmd, getCmd, createCmd, updateCmd, deleteCmd, setRolesCmd, replaceCmd, replacementsCmd, recoverCmd, verifiedCmd)
	cmd.AddCommand(newWakeCmds(&opts, &jsonOut)...)
	cmd.AddCommand(newAgentAccessCmd(&opts, &jsonOut))
	return cmd
}

func printReplacement(w io.Writer, r client.AgentReplacement) {
	fmt.Fprintf(w, "%s\t%s\trevision=%d\tupdated=%s", r.ID, r.State, r.TargetRevision, r.UpdatedAt.Format(time.RFC3339))
	if r.Error != "" {
		fmt.Fprintf(w, "\terror=%s", r.Error)
	}
	fmt.Fprintln(w)
}

// switchSuffix renders the agent's switch for tabular output, or "" when it is
// simply on.
func switchSuffix(sw *client.AgentSwitch) string {
	if sw == nil || (sw.Step == "on" && sw.Error == "") {
		return ""
	}
	out := "\tswitch=" + sw.Step
	if sw.ChangedBy != "" {
		out += "\tswitched_by=" + sw.ChangedBy
	}
	if sw.Error != "" {
		out += "\tswitch_error=" + sw.Error
	}
	return out
}

// accessLabel is the short name of an access state: active, disabled, or
// unknown for anything else, such as the answer of an older server.
func accessLabel(state string) string {
	switch state {
	case client.AgentAccessActive:
		return "active"
	case client.AgentAccessDisabled:
		return "disabled"
	}
	return "unknown"
}

// accessSuffix renders "\taccess=disabled", or "" for an agent that may act or
// a server that doesn't tell.
func accessSuffix(state string) string {
	if state == "" || state == client.AgentAccessActive {
		return ""
	}
	return "\taccess=" + accessLabel(state)
}

func newAgentAccessCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "access",
		Short: "Show or change whether an agent may act at all",
		Long: "A disabled agent is quarantined: Hive refuses its requests by every authentication method and\n" +
			"drops its handoff. This is independent of \"hive agents enable\" and \"disable\", which only start\n" +
			"and stop its VM: starting the VM never ends a quarantine.",
	}

	var state, reason string
	set := &cobra.Command{
		Use:     "set <id>",
		Short:   "Disable an agent's access, or make it active again",
		Example: "  hive agents access set hive-dev --state disabled --reason \"credential review\"\n  hive agents access set hive-dev --state active",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			wire, ok := map[string]string{"active": client.AgentAccessActive, "disabled": client.AgentAccessDisabled}[state]
			if !ok {
				return fmt.Errorf("--state must be active or disabled, got %q", state)
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			a, err := c.SetAgentAccess(cmd.Context(), args[0], wire, reason)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), a)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\taccess=%s\tchanged_by=%s", a.AgentID, accessLabel(a.AccessState), a.ChangedBy)
			if a.Reason != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "\treason=%s", a.Reason)
			}
			fmt.Fprintln(cmd.OutOrStdout())
			return nil
		},
	}
	set.Flags().StringVar(&state, "state", "", "active or disabled (required)")
	set.Flags().StringVar(&reason, "reason", "", "Why; recorded with the state and in the audit log")
	_ = set.MarkFlagRequired("state")

	get := &cobra.Command{
		Use:   "get <id>",
		Short: "Show whether an agent may act",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			a, err := c.GetAgent(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"agent_id": a.ID, "access_state": a.AccessState})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\taccess=%s\n", a.ID, accessLabel(a.AccessState))
			return nil
		},
	}
	cmd.AddCommand(set, get)
	return cmd
}

// leadSuffix renders "\tlead=<id>" for tabular output, or "" when no lead.
func leadSuffix(leadID string) string {
	if leadID == "" {
		return ""
	}
	return "\tlead=" + leadID
}

func projectSuffix(name string) string {
	if name == "" {
		return ""
	}
	return "\tproject=" + name
}

func toolSetSuffix(name string) string {
	if name == "" {
		return ""
	}
	return "\ttool_set=" + name
}

func parseRoleAssignments(specs []string) ([]client.RoleAssignment, error) {
	out := make([]client.RoleAssignment, 0, len(specs))
	for i, spec := range specs {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			return nil, fmt.Errorf("empty role specification")
		}
		roleID := spec
		priority := i + 1
		if idx := strings.LastIndexByte(spec, ':'); idx >= 0 {
			roleID = strings.TrimSpace(spec[:idx])
			prioStr := strings.TrimSpace(spec[idx+1:])
			p, err := strconv.Atoi(prioStr)
			if err != nil {
				return nil, fmt.Errorf("invalid priority in %q: %w", spec, err)
			}
			priority = p
		}
		if roleID == "" {
			return nil, fmt.Errorf("missing role ID in %q", spec)
		}
		out = append(out, client.RoleAssignment{RoleID: roleID, Priority: priority})
	}
	return out, nil
}
