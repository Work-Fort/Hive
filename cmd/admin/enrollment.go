// SPDX-License-Identifier: Apache-2.0
package admin

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/config"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra"
)

// resolveDSN returns the --db value, else HIVE_DB, else Hive's own database.
func resolveDSN(db string) string {
	if dsn := strings.TrimSpace(db); dsn != "" {
		return dsn
	}
	if dsn := strings.TrimSpace(os.Getenv("HIVE_DB")); dsn != "" {
		return dsn
	}
	return filepath.Join(config.GetPaths().StateDir, "hive.db")
}

func openStore(dsn string) (domain.Store, error) {
	store, err := infra.Open(dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	return store, nil
}

// newEnrollmentCmd works on the database only: what an operator confirms here
// unblocks an agent, and no API call may do that.
func newEnrollmentCmd() *cobra.Command {
	var db string
	cmd := &cobra.Command{Use: "enrollment", Short: "Inspect and reconcile agents' credentials (needs access to the database)"}
	cmd.PersistentFlags().StringVar(&db, "db", "", "Database DSN (default: HIVE_DB, else Hive's own database)")
	open := func() (domain.Store, error) { return openStore(resolveDSN(db)) }

	var agent string
	list := &cobra.Command{
		Use: "list", Short: "List enrollments with the certificates that the CA was asked for", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, err := open()
			if err != nil {
				return err
			}
			defer store.Close()
			all, err := store.ListAgentEnrollments(cmd.Context(), agent, "")
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ENROLLMENT\tAGENT\tNODE\tSTATUS\tOPERATION\tCERTIFICATE\tSERIAL\tEXPIRES BY\tREVOKED AT CA")
			for _, e := range all {
				signings, err := store.ListEnrollmentSignings(cmd.Context(), e.ID)
				if err != nil {
					return err
				}
				if len(signings) == 0 {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t-\t-\t-\t-\t-\n", e.ID, e.AgentID, e.NodeID, e.Status)
				}
				for _, s := range signings {
					expires, revoked := s.MaxNotAfter, "no"
					if s.State == domain.SigningIssued {
						expires = s.Certificate.NotAfter
					}
					if !s.RevokedAt.IsZero() {
						revoked = s.RevokedAt.Format(time.RFC3339)
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.ID, e.AgentID, e.NodeID, e.Status, s.OperationID, s.State,
						s.Certificate.Serial, expires.Format(time.RFC3339), revoked)
				}
			}
			return w.Flush()
		},
	}
	list.Flags().StringVar(&agent, "agent", "", "Only this agent")

	var yes bool
	confirm := func(use, short, long, need string, do func(cmd *cobra.Command, store domain.Store, id string) error) *cobra.Command {
		c := &cobra.Command{Use: use + " <enrollment-id>", Short: short, Long: long, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return fmt.Errorf("pass --yes to confirm: %s", need)
			}
			store, err := open()
			if err != nil {
				return err
			}
			defer store.Close()
			return do(cmd, store, args[0])
		}}
		c.Flags().BoolVar(&yes, "yes", false, "Confirm: "+need)
		return c
	}
	cmd.AddCommand(list,
		confirm("reconcile", "Settle an enrollment whose certificate request has an unknown outcome",
			"Look for the certificate at the CA first, by the agent's name and the time of the request, and revoke it there if there is one. Then the enrollment can go on.",
			"the CA issued no certificate that Hive doesn't know, or it was revoked at the CA",
			func(cmd *cobra.Command, store domain.Store, id string) error {
				e, err := store.ReconcileEnrollment(cmd.Context(), id)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s is %s\n", e.ID, e.Status)
				return nil
			}),
		confirm("sessions-closed", "Confirm that no service accepts an ended enrollment's certificates any more",
			"Refused while a certificate is neither revoked at the CA nor expired. The daemon then unblocks the agent within a minute, or at the next call about it.",
			"every service that relies on the old certificates refuses them and has no session left that they opened",
			func(cmd *cobra.Command, store domain.Store, id string) error {
				// As the daemon does: a service's clock may be behind.
				if err := store.ConfirmSessionsClosed(cmd.Context(), id, time.Now().Add(-2*time.Minute)); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: sessions closed\n", id)
				return nil
			}))
	return cmd
}
