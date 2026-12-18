// SPDX-License-Identifier: Apache-2.0
package importcmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/internal/cliclient"
	"github.com/Work-Fort/Hive/internal/infra"
	"github.com/Work-Fort/Hive/internal/transfer"
)

// NewCmd returns the import cobra command.
func NewCmd() *cobra.Command {
	var opts cliclient.Options
	var db string
	var upsert bool
	var dryRun bool

	cmd := &cobra.Command{
		Use:   "import <dir>",
		Short: "Import entities from a directory",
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

			importOpts := transfer.ImportOptions{
				Upsert: upsert,
				DryRun: dryRun,
			}

			result, err := transfer.Import(ctx, ds, dir, importOpts)
			if err != nil {
				return err
			}

			if dryRun {
				fmt.Println("Dry run results:")
			} else {
				fmt.Println("Imported:")
			}
			fmt.Printf("  teams:       %d create\n", result.Teams)
			fmt.Printf("  projects:    %d create\n", result.Projects)
			fmt.Printf("  roles:       %d create\n", result.Roles)
			fmt.Printf("  permissions: %d create\n", result.Permissions)
			fmt.Printf("  tool sets:   %d create\n", result.ToolSets)
			fmt.Printf("  agents:      %d create\n", result.Agents)
			fmt.Printf("  documents:   %d create\n", result.Documents)
			fmt.Printf("  tasks:       %d create\n", result.Tasks)
			if result.Updated > 0 {
				fmt.Printf("  updated:     %d total\n", result.Updated)
			}

			return nil
		},
	}

	cliclient.RegisterFlags(cmd, &opts)
	cmd.Flags().StringVar(&db, "db", "", "Database DSN for direct DB access")
	cmd.Flags().BoolVar(&upsert, "upsert", false, "Update existing entities instead of failing")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Validate only, don't create")

	return cmd
}
