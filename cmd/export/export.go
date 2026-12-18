// SPDX-License-Identifier: Apache-2.0
package export

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
	"github.com/Work-Fort/Hive/internal/infra"
	"github.com/Work-Fort/Hive/internal/transfer"
)

// NewCmd returns the export cobra command.
func NewCmd() *cobra.Command {
	var opts cliclient.Options
	var db string

	cmd := &cobra.Command{
		Use:   "export <dir>",
		Short: "Export all entities to a directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Resolve(cmd)

			dir := args[0]
			ctx := cmd.Context()

			var ds transfer.DataSource
			if db != "" {
				store, err := infra.Open(db)
				if err != nil {
					return fmt.Errorf("open database: %w", err)
				}
				defer store.Close()
				ds = transfer.NewDBDataSource(store)
			} else {
				c, err := opts.RESTClient()
				if err != nil {
					return err
				}
				ds = transfer.NewRESTDataSource(c)
			}

			result, err := transfer.Export(ctx, ds, dir)
			if err != nil {
				return err
			}

			fmt.Printf("Exported %d teams, %d projects, %d roles, %d permissions, %d agents, %d documents, %d tasks, %d tool sets\n",
				result.Teams, result.Projects, result.Roles, result.Permissions, result.Agents, result.Documents, result.Tasks, result.ToolSets)

			return nil
		},
	}

	cliclient.RegisterFlags(cmd, &opts)
	cmd.Flags().StringVar(&db, "db", "", "Database DSN for direct DB access")

	return cmd
}
