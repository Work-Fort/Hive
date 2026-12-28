// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"cmp"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newGetProvisioningCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	var agentID, project, workItem, model string
	var contextWindow int64

	cmd := &cobra.Command{
		Use:   "get-provisioning",
		Short: "Fetch composed role docs, lease assignment, and memory for an agent",
		Long: "Retrieves the authenticated caller's provisioning bundle (or a target agent's\n" +
			"bundle via --agent if permitted), including inherited role documents, active\n" +
			"workflow assignment, and organization, team, project and personal memory documents.",
		Example: "  hive get-provisioning\n" +
			"  hive get-provisioning --json\n" +
			"  hive get-provisioning --agent agent-alpha-claude --json\n" +
			"  hive get-provisioning --project hive --work-item wi_123 --json\n" +
			"  hive get-provisioning --model qwen3-32b --context-window 32768",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if agentID != "" && (project != "" || workItem != "") {
				return fmt.Errorf("--project/--work-item apply only to the caller's own provisioning")
			}
			if contextWindow < 0 {
				return fmt.Errorf("--context-window must be a positive number of tokens")
			}
			return runProvisioning(cmd, c, strings.TrimSpace(agentID), project, workItem, client.ProvisioningOptions{Model: strings.TrimSpace(model), ContextWindow: contextWindow}, jsonOut)
		},
	}

	bindClientFlags(cmd, &opts, &jsonOut)
	cmd.Flags().StringVar(&agentID, "agent", "", "Target agent ID (defaults to authenticated caller)")
	cmd.Flags().StringVar(&project, "project", "", "Project the worker acts for (must match the caller's lead)")
	cmd.Flags().StringVar(&workItem, "work-item", "", "Flow work item ID (audit only)")
	cmd.Flags().StringVar(&model, "model", "", "Model the runtime actually runs; selects memory by its tier (default: the profile's model)")
	cmd.Flags().Int64Var(&contextWindow, "context-window", 0, "Context window in tokens the harness really gets; sets the memory budget (default: the catalog's)")
	return cmd
}

func runProvisioning(cmd *cobra.Command, c *client.Client, agentID, project, workItem string, opts client.ProvisioningOptions, jsonOut bool) error {
	var resp *client.ProvisioningResponse
	var err error
	if agentID != "" {
		resp, err = c.GetAgentProvisioningWith(cmd.Context(), agentID, opts)
	} else {
		resp, err = c.GetMyProvisioningWith(cmd.Context(), project, workItem, opts)
	}
	if err != nil {
		return err
	}
	// The proof of a new session: whoever reads this output isn't one.
	resp.HandoffContextRef = ""
	if jsonOut {
		return writeJSON(cmd.OutOrStdout(), resp)
	}
	printProvisioningMarkdown(cmd.OutOrStdout(), resp)
	return nil
}

func printProvisioningMarkdown(w io.Writer, p *client.ProvisioningResponse) {
	fmt.Fprintf(w, "# Agent: %s (%s)\n", p.Agent.Name, p.Agent.ID)
	fmt.Fprintf(w, "- Team: %s\n", p.Agent.TeamID)
	if p.Agent.Project != "" {
		fmt.Fprintf(w, "- Project: %s\n", p.Agent.Project)
	}
	if p.Agent.Model != "" {
		fmt.Fprintf(w, "- Model: %s\n", p.Agent.Model)
	}
	if p.Agent.Runtime != "" {
		fmt.Fprintf(w, "- Runtime: %s\n", p.Agent.Runtime)
	}

	if p.Agent.Provider != "" {
		fmt.Fprintf(w, "- Provider: %s\n", p.Agent.Provider)
	}

	if p.Wakeable {
		fmt.Fprintln(w, "- Wakeable: yes")
	} else {
		fmt.Fprintf(w, "- Wakeable: no (%s)\n", cmp.Or(p.WakeBlocker, "unknown"))
	}

	if pr := p.Profile; pr != nil {
		fmt.Fprintf(w, "\n## Profile\n- Account: %s (%s)\n- Runtime: %s / %s\n- Provider: %s\n- Model: %s\n- Revision: %d (restart requested: %d)\n",
			pr.Account, pr.AccountKind, pr.Runtime, pr.Harness, pr.Provider, pr.Model,
			pr.ProfileRevision, pr.RestartRequestedRevision)
		if pr.AllotProvider != "" || pr.AllotAccount != "" {
			fmt.Fprintf(w, "- Allot: %s / %s\n", pr.AllotProvider, pr.AllotAccount)
		}
	}

	if len(p.BasePrompts) > 0 {
		fmt.Fprintf(w, "\n## Base Prompts (%d)\n", len(p.BasePrompts))
		for _, bp := range p.BasePrompts {
			fmt.Fprintf(w, "\n### %s (`%s`, priority %d)\n%s\n", bp.Name, bp.ID, bp.Priority, strings.TrimSpace(bp.Content))
		}
	}

	if p.CurrentAssignment != nil {
		fmt.Fprintf(w, "\n## Current Assignment\n")
		fmt.Fprintf(w, "- Role: %s\n- Project: %s\n- Workflow: %s\n- Lease Expires: %s\n",
			p.CurrentAssignment.Role, p.CurrentAssignment.Project,
			p.CurrentAssignment.WorkflowID, p.CurrentAssignment.LeaseExpiresAt.Format("2006-01-02T15:04:05Z07:00"))
	}

	fmt.Fprintf(w, "\n## Roles (%d)\n", len(p.Roles))
	for _, rg := range p.Roles {
		fmt.Fprintf(w, "\n### Priority %d\n", rg.Priority)
		for _, entry := range rg.Chain {
			fmt.Fprintf(w, "\n#### Role: %s\n", entry.Role)
			if len(entry.Documents) == 0 {
				fmt.Fprintln(w, "_No documents._")
				continue
			}
			for _, doc := range entry.Documents {
				fmt.Fprintf(w, "\n##### %s (`%s`)\n%s\n", doc.Title, doc.ID, strings.TrimSpace(doc.Content))
			}
		}
	}

	if h := p.Handoff; h != nil {
		version := ""
		if h.NoteVersion != "" {
			version = ", version " + h.NoteVersion
		}
		fmt.Fprintf(w, "\n## Pending Handoff\n_Saved %s%s_\n\n%s\n", h.UpdatedAt.Format(time.RFC3339), version, strings.TrimSpace(h.Content))
	}

	printMemorySection(w, "Organization Memory", p.OrgMemory)
	printMemorySection(w, "Team Memory", p.TeamMemory)
	printMemorySection(w, "Project Memory", p.ProjectMemory)

	fmt.Fprintf(w, "\n## Agent Memory (%d)\n", len(p.Memory))
	for _, doc := range p.Memory {
		fmt.Fprintf(w, "\n### %s (`%s`)\n%s\n", doc.Title, doc.ID, strings.TrimSpace(doc.Content))
	}

	printReferenceCounts(w, p.ReferenceCounts)
	printMemorySelection(w, p)
}

// printMemorySelection says which model and tier the memory was selected for
// and the budget it fit in; nothing for servers that do not report it.
func printMemorySelection(w io.Writer, p *client.ProvisioningResponse) {
	if p.Tier == "" {
		return
	}
	fmt.Fprintf(w, "\n## Memory Selection\n- Model: %s\n- Tier: %s\n", p.Model, p.Tier)
	if p.MemoryBudgetTokens > 0 {
		fmt.Fprintf(w, "- Memory: ~%d of %d tokens (context window %d)\n", p.MemoryTokens, p.MemoryBudgetTokens, p.ContextWindow)
	} else {
		fmt.Fprintf(w, "- Memory: ~%d tokens (no budget: context window unknown)\n", p.MemoryTokens)
	}
	if len(p.ScaffoldDropped) > 0 {
		fmt.Fprintf(w, "- Scaffold documents left out to fit the budget (read them as reference): %s\n", strings.Join(p.ScaffoldDropped, ", "))
	}
}

// printReferenceCounts says how many reference memory documents provisioning
// left out, and how to find them; nothing when there are none.
func printReferenceCounts(w io.Writer, c client.ProvisioningReferenceCounts) {
	var parts []string
	for _, l := range []struct {
		n    int
		name string
	}{{c.Org, "organization"}, {c.Team, "team"}, {c.Project, "project"}, {c.Memory, "agent"}} {
		if l.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", l.n, l.name))
		}
	}
	if len(parts) == 0 {
		return
	}
	fmt.Fprintf(w, "\n## Reference Memory\nNot loaded: %s memory documents. Find them with `hive memory search <words>` "+
		"and read one with `hive memory get <doc-id>`.\n", strings.Join(parts, ", "))
}

// printMemorySection prints a shared memory level; nothing when it is empty.
func printMemorySection(w io.Writer, heading string, docs []client.Document) {
	if len(docs) == 0 {
		return
	}
	fmt.Fprintf(w, "\n## %s (%d)\n", heading, len(docs))
	for _, doc := range docs {
		fmt.Fprintf(w, "\n### %s (`%s`)\n%s\n", doc.Title, doc.ID, strings.TrimSpace(doc.Content))
	}
}
