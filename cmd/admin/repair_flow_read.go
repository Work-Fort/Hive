// SPDX-License-Identifier: Apache-2.0
package admin

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/localseed"
)

func newRepairLocalFlowReadCmd() *cobra.Command {
	var db string
	var apply bool
	cmd := &cobra.Command{
		Use:   "repair-local-flow-read",
		Short: "Give local mode's Flow service team:read and directory:read in an older database (needs access to the database)",
		Long: `Give the Flow service that a local-mode seed set up team:read and
directory:read, which newer seeds include.

Without --apply it only shows the change. It adds what is missing to Flow's active
seeded API keys (seed:flow:*) and to the policy, for Flow alone, and changes
nothing else. It never creates or reactivates a key, and refuses if Flow has no
active seeded key or lost its agent:manage rule.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dsn := resolveDSN(db)
			// SQLite would create a missing file.
			if !strings.Contains(dsn, "://") {
				if _, err := os.Stat(dsn); err != nil {
					return fmt.Errorf("open database: %w", err)
				}
			}
			store, err := openStore(dsn)
			if err != nil {
				return err
			}
			defer store.Close()
			repair := localseed.PreviewFlowRead
			if apply {
				repair = localseed.ApplyFlowRead
			}
			r, err := repair(cmd.Context(), store)
			if err != nil {
				return fmt.Errorf("nothing changed: %w", err)
			}
			printFlowReadRepair(cmd.OutOrStdout(), r, apply)
			return nil
		},
	}
	cmd.Flags().StringVar(&db, "db", "", "Database DSN (default: HIVE_DB, else Hive's own database)")
	cmd.Flags().BoolVar(&apply, "apply", false, "Save the change (default: only show it)")
	return cmd
}

func printFlowReadRepair(w io.Writer, r *localseed.FlowReadRepair, applied bool) {
	list := func(s []string) string { return "[" + strings.Join(s, ", ") + "]" }
	rule := func(r *domain.PolicyRule) string {
		return fmt.Sprintf("team %s, principals %s, capabilities %s", r.Team, list(r.Principals), list(r.Capabilities))
	}
	fmt.Fprintf(w, "Principal: %s\n", r.Principal)
	for _, k := range r.Keys {
		fmt.Fprintf(w, "API key %s (%s): scopes %s\n", k.ID, k.Name, list(k.Scopes))
		if k.NewScopes != nil {
			fmt.Fprintf(w, "  + %s -> scopes %s\n", strings.Join(k.Adds, ", "), list(k.NewScopes))
		}
	}
	for i := range r.Rules {
		fmt.Fprintf(w, "Policy rule %s: %s\n", r.Rules[i].ID, rule(&r.Rules[i]))
		if r.UpdateRule != nil && r.UpdateRule.ID == r.Rules[i].ID {
			fmt.Fprintf(w, "  + %s -> capabilities %s\n", strings.Join(r.RuleAdds, ", "), list(r.UpdateRule.Capabilities))
		}
	}
	if r.CreateRule != nil {
		id := ""
		if applied {
			id = " " + r.CreateRule.ID
		}
		fmt.Fprintf(w, "+ New policy rule%s: %s\n", id, rule(r.CreateRule))
	}
	switch {
	case r.Satisfied():
		fmt.Fprintln(w, "Already satisfied: nothing to change.")
	case applied:
		fmt.Fprintln(w, "Applied.")
	default:
		fmt.Fprintln(w, "Preview only: nothing was changed. Pass --apply to save this.")
	}
}
