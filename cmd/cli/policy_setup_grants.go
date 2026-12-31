// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"crypto/rand"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// NewPolicySetupGrantsCmd returns "hive policy setup-grants". The parent
// registers the client flags of opts.
func NewPolicySetupGrantsCmd(opts *cliclient.Options) *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "setup-grants",
		Short: "Manage which services may set up new teams",
		Long: "Manage setup grants. An enabled rule gives a service a grant for one operation on\n" +
			"each team created from then on. Disabling a rule stops new grants; issued grants\n" +
			"work until they are revoked, which is final.\n\n" +
			"Needs policy:admin (policy:manage is not enough) and a running daemon (no --db).",
	}
	cmd.PersistentFlags().BoolVar(&jsonOut, "json", false, "Emit JSON output")
	cmd.AddCommand(
		newSetupRulesCmd(opts, &jsonOut),
		newSetupEnableCmd(opts, &jsonOut),
		newSetupDisableCmd(opts, &jsonOut),
		newSetupListCmd(opts, &jsonOut),
		newSetupRevokeCmd(opts, &jsonOut),
		newSetupBulkRevokeCmd(opts, &jsonOut),
	)
	return cmd
}

func setupGrantsClient(cmd *cobra.Command, opts *cliclient.Options) (*client.Client, error) {
	if cmd.Flags().Changed("db") {
		return nil, fmt.Errorf("--db is not supported for %q; it needs a running daemon", cmd.CommandPath())
	}
	return newClient(cmd, opts)
}

func newSetupRulesCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "rules",
		Short: "List the rules and the operations that can be enabled",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := setupGrantsClient(cmd, opts)
			if err != nil {
				return err
			}
			resp, err := c.ListSetupGrantRules(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if *jsonOut {
				return writeProtoJSON(out, resp)
			}
			printSetupRules(out, resp.GetRules(), resp.GetRevision())
			fmt.Fprintf(out, "\navailable operations (%d):\n", len(resp.GetOperations()))
			for _, op := range resp.GetOperations() {
				fmt.Fprintf(out, "  %s\n", op)
			}
			return nil
		},
	}
}

func newSetupEnableCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	var service, note string
	var operations []string
	var base int64
	cmd := &cobra.Command{
		Use:   "enable --service <principal> --operation <op>...",
		Short: "Issue grants to a service for teams created from now on",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := setupGrantsClient(cmd, opts)
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("base-revision") {
				rules, err := c.ListSetupGrantRules(cmd.Context())
				if err != nil {
					return fmt.Errorf("read the current revision: %w", err)
				}
				base = rules.GetRevision()
			}
			resp, err := c.EnableSetupGrants(cmd.Context(), &commonv1.EnableSetupGrantsRequest{
				IdempotencyKey: rand.Text(), ServicePrincipal: service, Operations: operations, BaseRevision: &base, Note: note,
			})
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeProtoJSON(cmd.OutOrStdout(), resp)
			}
			printSetupRules(cmd.OutOrStdout(), resp.GetRules(), resp.GetRevision())
			return nil
		},
	}
	bindSetupService(cmd, &service, &note)
	bindSetupOperations(cmd, &operations)
	cmd.Flags().Int64Var(&base, "base-revision", 0, "Fail unless this is the current revision of the rules (default: read it first)")
	return cmd
}

func newSetupDisableCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	var service, note string
	var operations []string
	cmd := &cobra.Command{
		Use:   "disable --service <principal> --operation <op>...",
		Short: "Stop issuing grants to a service; issued grants keep working",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := setupGrantsClient(cmd, opts)
			if err != nil {
				return err
			}
			resp, err := c.DisableSetupGrants(cmd.Context(), &commonv1.DisableSetupGrantsRequest{
				IdempotencyKey: rand.Text(), ServicePrincipal: service, Operations: operations, Note: note,
			})
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeProtoJSON(cmd.OutOrStdout(), resp)
			}
			printSetupRules(cmd.OutOrStdout(), resp.GetRules(), resp.GetRevision())
			return nil
		},
	}
	bindSetupService(cmd, &service, &note)
	bindSetupOperations(cmd, &operations)
	return cmd
}

func newSetupListCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	in := &commonv1.ListSetupGrantsRequest{}
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List issued grants",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := setupGrantsClient(cmd, opts)
			if err != nil {
				return err
			}
			all := &commonv1.ListSetupGrantsResponse{}
			for {
				page, err := c.ListSetupGrants(cmd.Context(), in)
				if err != nil {
					return err
				}
				all.Grants = append(all.Grants, page.GetGrants()...)
				next := page.GetNextPageToken()
				if next == "" {
					break
				}
				if next == in.PageToken {
					return fmt.Errorf("hive sent the same page of grants twice")
				}
				in.PageToken = next
			}
			out := cmd.OutOrStdout()
			if *jsonOut {
				return writeProtoJSON(out, all)
			}
			fmt.Fprintf(out, "grants (%d):\n", len(all.Grants))
			for _, g := range all.Grants {
				printSetupGrant(out, g)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&in.ServicePrincipal, "service", "", "Only grants of this service")
	cmd.Flags().StringVar(&in.TeamId, "team", "", "Only grants on this team ID")
	cmd.Flags().StringVar(&in.Operation, "operation", "", "Only grants for this operation")
	cmd.Flags().BoolVar(&in.IncludeRevoked, "include-revoked", false, "Also list revoked grants")
	return cmd
}

func newSetupRevokeCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	in := &commonv1.RevokeSetupGrantRequest{}
	cmd := &cobra.Command{
		Use:   "revoke --service <principal> --team <team-id> --operation <op>",
		Short: "Revoke one grant for good",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := setupGrantsClient(cmd, opts)
			if err != nil {
				return err
			}
			resp, err := c.RevokeSetupGrant(cmd.Context(), in)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeProtoJSON(cmd.OutOrStdout(), resp)
			}
			printSetupGrant(cmd.OutOrStdout(), resp.GetGrant())
			return nil
		},
	}
	bindSetupService(cmd, &in.ServicePrincipal, &in.Note)
	cmd.Flags().StringVar(&in.TeamId, "team", "", "Team ID")
	cmd.Flags().StringVar(&in.Operation, "operation", "", "Operation of the grant")
	requireFlags(cmd, "team", "operation")
	return cmd
}

func newSetupBulkRevokeCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	in := &commonv1.BulkRevokeSetupGrantsRequest{}
	cmd := &cobra.Command{
		Use:   "bulk-revoke --service <principal> --operation <op>... (--team <team-id>... | --all-teams)",
		Short: "Revoke the grants of a service for good, on some or all teams",
		Long: "Revoke the grants of a service for good, on some or all teams. Rules stay as they\n" +
			"are: disable them first to stop new grants.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// --all-teams=false, or an empty --team, names no team at all.
			if !in.AllTeams && len(in.TeamIds) == 0 {
				return fmt.Errorf("name the teams with --team, or use --all-teams")
			}
			c, err := setupGrantsClient(cmd, opts)
			if err != nil {
				return err
			}
			resp, err := c.BulkRevokeSetupGrants(cmd.Context(), in)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeProtoJSON(cmd.OutOrStdout(), resp)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Revoked %d grants of %s\n", resp.GetRevokedCount(), in.ServicePrincipal)
			return nil
		},
	}
	bindSetupService(cmd, &in.ServicePrincipal, &in.Note)
	bindSetupOperations(cmd, &in.Operations)
	cmd.Flags().StringSliceVar(&in.TeamIds, "team", nil, "Team ID (repeatable)")
	cmd.Flags().BoolVar(&in.AllTeams, "all-teams", false, "Revoke on all teams")
	cmd.MarkFlagsOneRequired("team", "all-teams")
	cmd.MarkFlagsMutuallyExclusive("team", "all-teams")
	return cmd
}

func bindSetupService(cmd *cobra.Command, service, note *string) {
	cmd.Flags().StringVar(service, "service", "", "Exact name of the calling service, such as service-flow")
	cmd.Flags().StringVar(note, "note", "", "Reason, for the audit log")
	requireFlags(cmd, "service")
}

func bindSetupOperations(cmd *cobra.Command, operations *[]string) {
	cmd.Flags().StringSliceVar(operations, "operation", nil, "Operation, spelled out (repeatable)")
	requireFlags(cmd, "operation")
}

func requireFlags(cmd *cobra.Command, names ...string) {
	for _, n := range names {
		if err := cmd.MarkFlagRequired(n); err != nil {
			panic(err)
		}
	}
}

// setupStateName is the last part of a ProtoJSON enum name, in lower case.
func setupStateName(state fmt.Stringer, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(state.String(), prefix))
}

func setupTime(t *timestamppb.Timestamp) string { return t.AsTime().Format(time.RFC3339) }

func printSetupRules(w io.Writer, rules []*commonv1.SetupGrantRule, revision int64) {
	fmt.Fprintf(w, "revision: %d\nrules (%d):\n", revision, len(rules))
	for _, r := range rules {
		fmt.Fprintf(w, "  %s\t%s\t%s\tafter_seq=%d\tactive_grants=%d", r.GetServicePrincipal(), r.GetOperation(),
			setupStateName(r.GetState(), "SETUP_GRANT_RULE_STATE_"), r.GetCutoff().GetOptInAfterSeq(), r.GetActiveGrantCount())
		if r.GetState() == commonv1.SetupGrantRuleState_SETUP_GRANT_RULE_STATE_SUSPENDED {
			fmt.Fprintf(w, "\treason=%s", setupStateName(r.GetSuspensionReason(), "SETUP_GRANT_SUSPENSION_REASON_"))
		}
		fmt.Fprintln(w)
	}
}

func printSetupGrant(w io.Writer, g *commonv1.SetupGrant) {
	fmt.Fprintf(w, "  %s\t%s\t%s\t%s\tissued=%s", g.GetServicePrincipal(), g.GetTeamId(), g.GetOperation(),
		setupStateName(g.GetState(), "SETUP_GRANT_STATE_"), setupTime(g.GetIssuedAt()))
	if g.GetRevokedAt() != nil {
		fmt.Fprintf(w, "\trevoked=%s", setupTime(g.GetRevokedAt()))
	}
	fmt.Fprintln(w)
}
