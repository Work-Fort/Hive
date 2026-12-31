// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func printBundlesRevision(r *client.PolicyBundlesRevision) {
	fmt.Printf("%d  %s  %s", r.Revision, r.CreatedAt.Local().Format(time.RFC3339), r.Sha256[:min(12, len(r.Sha256))])
	if r.CreatedBy != "" {
		fmt.Printf("  by %s", r.CreatedBy)
	}
	if r.RolledBackFrom != nil {
		fmt.Printf("  rollback to %d", *r.RolledBackFrom)
	}
	if r.Note != "" {
		fmt.Printf("  # %s", r.Note)
	}
	fmt.Println()
}

func parseRevision(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("invalid revision %q: want a positive number", s)
	}
	return n, nil
}

// newBundleRevisionsCmd returns "bundles revisions [<revision>]".
func newBundleRevisionsCmd(opts *cliclient.Options) *cobra.Command {
	var (
		before int64
		limit  int
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "revisions [<revision>]",
		Short: "List saved revisions of the bundles and assignments, or show one",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			if len(args) == 1 {
				rev, err := parseRevision(args[0])
				if err != nil {
					return err
				}
				snap, err := c.GetPolicyBundlesRevision(cmd.Context(), rev)
				if err != nil {
					return err
				}
				if asJSON {
					return writeJSON(snap)
				}
				printBundlesRevision(&snap.Revision)
				fmt.Println("bundles:")
				for _, b := range snap.Bundles {
					printBundle(b)
				}
				fmt.Println("assignments:")
				for _, a := range snap.Assignments {
					printAssignment(a)
				}
				return nil
			}
			page, err := c.ListPolicyBundlesRevisions(cmd.Context(), before, limit)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(page)
			}
			for i := range page.Revisions {
				printBundlesRevision(&page.Revisions[i])
			}
			if page.NextBefore != nil {
				fmt.Printf("more: --before %d\n", *page.NextBefore)
			}
			return nil
		},
	}
	cmd.Flags().Int64Var(&before, "before", 0, "Only revisions older than this one")
	cmd.Flags().IntVar(&limit, "limit", 0, "Page size (server default 50, at most 200)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Emit JSON output")
	return cmd
}

// newBundleRollbackCmd returns "bundles rollback <revision>".
func newBundleRollbackCmd(opts *cliclient.Options) *cobra.Command {
	var (
		note string
		base int64
	)
	cmd := &cobra.Command{
		Use:   "rollback <revision>",
		Short: "Restore the bundles and assignments of a saved revision as a new revision",
		Long: "Restore the bundles and assignments of a saved revision. The daemon validates the old\n" +
			"snapshot again and saves it as a new revision. Needs policy:manage; also\n" +
			"policy:admin when a privileged bundle or an assignment of one changes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rev, err := parseRevision(args[0])
			if err != nil {
				return err
			}
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			var basePtr *int64
			if cmd.Flags().Changed("base-revision") {
				basePtr = &base
			}
			res, err := c.RollbackPolicyBundles(cmd.Context(), rev, basePtr, note)
			if err != nil {
				return err
			}
			fmt.Printf("rolled back to revision %d as revision %d\n", rev, res.Revision.Revision)
			return nil
		},
	}
	cmd.Flags().StringVar(&note, "note", "", "Note saved with the new revision")
	cmd.Flags().Int64Var(&base, "base-revision", 0, "Fail unless this is still the current revision")
	requirePositiveBaseRevision(cmd, &base)
	return cmd
}
