// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/cmd/cli"
	"github.com/Work-Fort/Hive/internal/cliclient"
	internalpolicy "github.com/Work-Fort/Hive/internal/policy"
)

// NewCmd creates the policy subcommand: offline HuJSON validation plus
// runtime management of the DB-backed authorization policy (Decision 0047).
func NewCmd() *cobra.Command {
	var opts cliclient.Options
	var dbFlag string

	cmd := &cobra.Command{
		Use:   "policy",
		Short: "Manage the DB-backed authorization policy and validate HuJSON policy files",
		Long: `Manage Hive's runtime authorization policy (groups and capability rules
stored in the database) and validate HuJSON policy files.

Runtime subcommands talk to the daemon over REST (subject to the two-tier
admin boundary) or, with --db <dsn>, operate directly on the database for
offline/bootstrap work. The bundles, assignments and setup-grants subcommands
always need the daemon (no --db).`,
	}
	cmd.PersistentFlags().StringVar(&dbFlag, "db", "", "Database DSN for direct (offline) DB access")
	cliclient.RegisterPersistentFlags(cmd, &opts)

	cmd.AddCommand(
		newCheckCmd(),
		newShowCmd(&opts, &dbFlag),
		newEvalCmd(&opts, &dbFlag),
		newImportCmd(&opts, &dbFlag),
		newDiffCmd(&opts, &dbFlag),
		newGroupCmd(&opts, &dbFlag),
		newRuleCmd(&opts, &dbFlag),
		newBundlesCmd(&opts),
		newAssignmentsCmd(&opts),
		cli.NewPolicySetupGrantsCmd(&opts),
	)
	return cmd
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func newCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check <policy-file> [tests-file]",
		Short: "Validate a policy file and optionally run policy assertion tests",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			pol, err := internalpolicy.LoadFile(args[0])
			if err != nil {
				return err
			}
			fmt.Printf("policy OK: %s (%d groups, %d hive rules)\n", args[0], len(pol.Groups), len(pol.Hive))

			if len(args) == 2 {
				results, err := internalpolicy.RunTestsFile(pol, args[1])
				if err != nil {
					return err
				}
				failed := 0
				for _, r := range results {
					if r.Passed {
						fmt.Printf("PASS: %s\n", r.Name)
					} else {
						fmt.Printf("FAIL: %s (got %s, want %s)\n", r.Name, r.Got, r.Want)
						failed++
					}
				}
				if failed > 0 {
					return fmt.Errorf("%d of %d policy tests failed", failed, len(results))
				}
				fmt.Printf("all %d policy tests passed\n", len(results))
			}
			return nil
		},
	}
}

func newShowCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show the active authorization policy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			p, err := b.Policy(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(p)
			}
			fmt.Printf("source: %s  revision: %d\n", p.Source, p.Revision)
			if len(p.BootstrapAdmins) > 0 {
				fmt.Printf("bootstrap admins: %s\n", strings.Join(p.BootstrapAdmins, ", "))
			}
			fmt.Printf("\ngroups (%d):\n", len(p.Groups))
			for _, g := range p.Groups {
				printGroup(g)
			}
			fmt.Printf("\nrules (%d):\n", len(p.Rules))
			for _, r := range p.Rules {
				printRule(r)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func printGroup(g client.PolicyGroup) {
	prot := ""
	if g.Protected {
		prot = " [protected]"
	}
	fmt.Printf("  %s%s: %s\n", g.Name, prot, strings.Join(g.Members, ", "))
}

func printRule(r client.PolicyRule) {
	id := r.ID
	if id == "" {
		id = "-"
	}
	fmt.Printf("  %s team=%s principals=[%s] capabilities=[%s]", id, r.Team,
		strings.Join(r.Principals, ", "), strings.Join(r.Capabilities, ", "))
	if r.Description != "" {
		fmt.Printf("  # %s", r.Description)
	}
	fmt.Println()
}

func newEvalCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	var in client.PolicyEvaluateInput
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Dry-run an authorization decision against the active policy",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if in.Username == "" && in.Subject == "" {
				return fmt.Errorf("--user or --subject is required")
			}
			if in.Capability == "" {
				return fmt.Errorf("--cap is required")
			}
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			d, err := b.Evaluate(cmd.Context(), in)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(d)
			}
			verdict := "DENY"
			if d.Allowed {
				verdict = "ALLOW"
			}
			fmt.Printf("%s (%s)\n", verdict, d.Reason)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&in.Username, "user", "", "Caller username / principal")
	f.StringVar(&in.Subject, "subject", "", "Caller subject (defaults to --user)")
	f.StringSliceVar(&in.Groups, "group", nil, "Token (OIDC) group (repeatable)")
	f.StringVar(&in.AuthMethod, "auth-method", "", "Caller auth method: oidc, mtls, or api_key (typed user:/agent: principals need it)")
	f.StringVar(&in.Capability, "cap", "", "Capability to check")
	f.StringVar(&in.Team, "team", "", "Target team name (empty = global)")
	f.StringVar(&in.CallerTeam, "caller-team", "", "Caller's own team name")
	f.BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func newImportCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	var replace, dryRun, jsonOut bool
	var testsFile string
	cmd := &cobra.Command{
		Use:   "import <permissions.hujson>",
		Short: "Import a HuJSON permissions file into the DB policy with a decision-parity check",
		Long: `Import groups and "hive" rules from a HuJSON permissions file into the DB
policy. Needs policy:manage; also policy:admin when the import changes a rule
granting * or policy:admin, or a protected group. Groups named "admin" and
groups referenced by rules granting * or policy:admin are marked protected. Before committing, every
decision over --tests plus a synthesized matrix of all principals, groups,
teams, and capabilities is compared between the file and the resulting DB
policy; any divergence aborts the import. Merges by default; --replace
discards the existing DB policy.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			doc, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			in := client.PolicyImportInput{Document: string(doc), Replace: replace, DryRun: dryRun}
			if testsFile != "" {
				t, err := os.ReadFile(testsFile)
				if err != nil {
					return err
				}
				in.Tests = string(t)
			}
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			res, err := b.Import(cmd.Context(), in)
			if res != nil {
				if jsonOut {
					_ = writeJSON(res)
				} else {
					printImport(res)
				}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&replace, "replace", false, "Replace the DB policy instead of merging")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Report what would change without applying")
	cmd.Flags().StringVar(&testsFile, "tests", "", "Policy test suite (HuJSON) to include in the parity check")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func printImport(r *client.PolicyImportResult) {
	for _, l := range r.StructuralDiff {
		fmt.Println(l)
	}
	for _, m := range r.Mismatches {
		c := m.Case
		fmt.Printf("MISMATCH: user=%q groups=%v cap=%s team=%q caller_team=%q file=%v db=%v\n",
			c.Username, c.Groups, c.Capability, c.Team, c.CallerTeam, m.Want, m.Got)
	}
	for _, f := range r.TestFailures {
		fmt.Printf("TEST FAIL: %s\n", f)
	}
	state := "applied"
	switch {
	case r.DryRun:
		state = "dry run (not applied)"
	case !r.Applied:
		state = "not applied"
	}
	fmt.Printf("%s: %d groups, %d rules, revision %d; parity checked %d cases, %d mismatches, %d test failures\n",
		state, r.Groups, r.Rules, r.Revision, r.CasesChecked, len(r.Mismatches), len(r.TestFailures))
}

func newDiffCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	var testsFile string
	cmd := &cobra.Command{
		Use:   "diff <permissions.hujson>",
		Short: "Compare a HuJSON permissions file with the DB policy (structure and decisions)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			file, err := internalpolicy.LoadFile(args[0])
			if err != nil {
				return err
			}
			var suite *internalpolicy.TestSuite
			if testsFile != "" {
				data, err := os.ReadFile(testsFile)
				if err != nil {
					return err
				}
				if suite, err = internalpolicy.ParseTestSuite(data); err != nil {
					return err
				}
			}
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			p, err := b.Policy(cmd.Context())
			if err != nil {
				return err
			}
			db := clientPolicyToInternal(p)
			diff := internalpolicy.StructuralDiff(file, db)
			for _, l := range diff {
				fmt.Println(l)
			}
			cases := append(internalpolicy.ParityCasesFromSuite(suite), internalpolicy.SynthesizeParityCases(file, db)...)
			mism := internalpolicy.CheckParity(file, db, cases, false)
			for _, m := range mism {
				fmt.Println("MISMATCH: " + m.String())
			}
			fmt.Printf("structural differences: %d; decision parity: %d cases, %d mismatches\n", len(diff), len(cases), len(mism))
			if len(mism) > 0 {
				return fmt.Errorf("decision parity failed: %d mismatches", len(mism))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&testsFile, "tests", "", "Policy test suite (HuJSON) to include in the parity check")
	return cmd
}

func newGroupCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	cmd := &cobra.Command{Use: "group", Short: "Manage policy groups"}

	var jsonOut bool
	list := &cobra.Command{
		Use: "list", Short: "List policy groups", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			gs, err := b.ListGroups(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(gs)
			}
			for _, g := range gs {
				printGroup(g)
			}
			return nil
		},
	}
	list.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")

	var desc string
	var protected bool
	var members []string
	create := &cobra.Command{
		Use: "create <name>", Short: "Create a policy group", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			g, err := b.CreateGroup(cmd.Context(), client.CreatePolicyGroupInput{Name: args[0], Description: desc, Protected: protected, Members: members})
			if err != nil {
				return err
			}
			printGroup(*g)
			return nil
		},
	}
	create.Flags().StringVar(&desc, "description", "", "Description")
	create.Flags().BoolVar(&protected, "protected", false, "Mark protected (policy:admin only)")
	create.Flags().StringSliceVar(&members, "member", nil, "Initial member (repeatable)")

	var upDesc string
	var upProtected bool
	update := &cobra.Command{
		Use: "update <name>", Short: "Update a policy group's description or protected flag", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in := client.UpdatePolicyGroupInput{}
			if cmd.Flags().Changed("description") {
				in.Description = &upDesc
			}
			if cmd.Flags().Changed("protected") {
				in.Protected = &upProtected
			}
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			g, err := b.UpdateGroup(cmd.Context(), args[0], in)
			if err != nil {
				return err
			}
			printGroup(*g)
			return nil
		},
	}
	update.Flags().StringVar(&upDesc, "description", "", "Description")
	update.Flags().BoolVar(&upProtected, "protected", false, "Protected flag (policy:admin only)")

	del := &cobra.Command{
		Use: "delete <name>", Short: "Delete a policy group", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			if err := b.DeleteGroup(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Printf("deleted group %s\n", args[0])
			return nil
		},
	}

	add := &cobra.Command{
		Use: "add-member <group> <principal>", Short: "Add a member to a policy group", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			g, err := b.AddMember(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			printGroup(*g)
			return nil
		},
	}

	remove := &cobra.Command{
		Use: "remove-member <group> <principal>", Short: "Remove a member from a policy group", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			if err := b.RemoveMember(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			fmt.Printf("removed %s from %s\n", args[1], args[0])
			return nil
		},
	}

	cmd.AddCommand(list, create, update, del, add, remove)
	return cmd
}

func newRuleCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	cmd := &cobra.Command{Use: "rule", Short: "Manage policy rules"}

	var jsonOut bool
	list := &cobra.Command{
		Use: "list", Short: "List policy rules", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			rs, err := b.ListRules(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(rs)
			}
			for _, r := range rs {
				printRule(r)
			}
			return nil
		},
	}
	list.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")

	ruleFlags := func(c *cobra.Command, in *client.PolicyRuleInput) {
		c.Flags().StringVar(&in.Team, "team", "", "Team pattern: *, self, or a glob")
		c.Flags().StringSliceVar(&in.Principals, "principal", nil, "Principal: username, name prefix such as worker-*, group:<name>, or * (repeatable)")
		c.Flags().StringSliceVar(&in.Capabilities, "cap", nil, "Capability or * (repeatable)")
		c.Flags().StringVar(&in.Description, "description", "", "Description")
	}

	var createIn client.PolicyRuleInput
	create := &cobra.Command{
		Use: "create", Short: "Create a policy rule", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			r, err := b.CreateRule(cmd.Context(), createIn)
			if err != nil {
				return err
			}
			printRule(*r)
			return nil
		},
	}
	ruleFlags(create, &createIn)

	var updateIn client.PolicyRuleInput
	update := &cobra.Command{
		Use: "update <id>", Short: "Replace a policy rule", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			r, err := b.UpdateRule(cmd.Context(), args[0], updateIn)
			if err != nil {
				return err
			}
			printRule(*r)
			return nil
		},
	}
	ruleFlags(update, &updateIn)

	del := &cobra.Command{
		Use: "delete <id>", Short: "Delete a policy rule", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			b, cleanup, err := openBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()
			if err := b.DeleteRule(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Printf("deleted rule %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(list, create, update, del)
	return cmd
}
