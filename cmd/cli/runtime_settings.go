// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newRuntimeEnvCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "runtime-env",
		Short: "List and change the environment variables of each runtime",
		Long: "The non-secret environment variables that the VMs of a runtime get. Never store secrets in them: Hive refuses names that look like one. " +
			"Requires agent:manage on every team.",
	}
	bindClientFlags(cmd, &opts, &jsonOut)
	cmd.AddCommand(newRuntimeEnvListCmd(&opts, &jsonOut), newRuntimeEnvSetCmd(&opts, &jsonOut), newRuntimeEnvDeleteCmd(&opts, &jsonOut))
	return cmd
}

// printRuntimeEnv prints one line for each variable, or one for an entry
// without variables.
func printRuntimeEnv(w io.Writer, e *hivev1.RuntimeEnv) {
	if len(e.GetEnv()) == 0 {
		fmt.Fprintf(w, "%s\t(no variables)\n", e.GetRuntime())
	}
	for _, k := range slices.Sorted(maps.Keys(e.GetEnv())) {
		fmt.Fprintf(w, "%s\t%s=%s\n", e.GetRuntime(), k, e.GetEnv()[k])
	}
}

func newRuntimeEnvListCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the environment variables of every runtime",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			list, err := c.ListRuntimeEnv(cmd.Context())
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), list)
			}
			for _, e := range list.GetRuntimes() {
				printRuntimeEnv(cmd.OutOrStdout(), e)
			}
			return nil
		},
	}
}

func newRuntimeEnvSetCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	var empty bool
	cmd := &cobra.Command{
		Use:   "set <runtime> <KEY=VALUE>...",
		Short: "Replace the environment variables of a runtime",
		Long: "Replaces all variables of the runtime: one that is not given is removed. Hive uses them at once, without a restart. " +
			"With --empty the runtime keeps an entry without variables, so it doesn't get those of its alias either.",
		Example: "  hive runtime-env set adjutant-acp LOG_LEVEL=info MODE=fast\n" +
			"  hive runtime-env set adjutant-native --empty",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if empty == (len(args) > 1) {
				return errors.New("give at least one KEY=VALUE, or --empty for none")
			}
			env := map[string]string{}
			for i, arg := range args[1:] {
				k, v, ok := strings.Cut(arg, "=")
				if !ok || k == "" { // not repeated: it may be a value
					return fmt.Errorf("variable %d is not KEY=VALUE", i+1)
				}
				if _, twice := env[k]; twice {
					return fmt.Errorf("%s is given twice", k)
				}
				env[k] = v
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			e, err := c.PutRuntimeEnv(cmd.Context(), args[0], env)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), e)
			}
			printRuntimeEnv(cmd.OutOrStdout(), e)
			return nil
		},
	}
	cmd.Flags().BoolVar(&empty, "empty", false, "Keep an entry without variables")
	return cmd
}

func newRuntimeEnvDeleteCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <runtime>",
		Short:   "Remove the environment variables of a runtime",
		Long:    "Hive stops using them at once, without a restart. The runtime then gets the variables of its alias, if that has an entry.",
		Example: "  hive runtime-env delete adjutant-acp",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			if err := c.DeleteRuntimeEnv(cmd.Context(), args[0]); err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"deleted": args[0]})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted %s\n", args[0])
			return nil
		},
	}
}

func newSettingsCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	cmd := &cobra.Command{Use: "settings", Short: "Read and change the settings of this Hive"}
	bindClientFlags(cmd, &opts, &jsonOut)
	keepers := &cobra.Command{
		Use:   "keepers",
		Short: "Get and set the default keepers of model accounts",
		Long:  "The default sign-in keepers used when creating model accounts. Requires policy:manage or policy:admin.",
	}
	keepers.AddCommand(newKeepersGetCmd(&opts, &jsonOut), newKeepersSetCmd(&opts, &jsonOut))
	cmd.AddCommand(keepers)
	return cmd
}

func printKeepers(w io.Writer, jsonOut bool, k *hivev1.KeeperSettings) error {
	if jsonOut {
		return writeJSON(w, k)
	}
	_, err := fmt.Fprintf(w, "default_keeper\t%s\ndefault_login_keeper\t%s\n", k.GetDefaultKeeper(), k.GetDefaultLoginKeeper())
	return err
}

func newKeepersGetCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "get",
		Short: "Get the default keepers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			k, err := c.GetKeeperSettings(cmd.Context())
			if err != nil {
				return err
			}
			return printKeepers(cmd.OutOrStdout(), *jsonOut, k)
		},
	}
}

func newKeepersSetCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	var keeper, loginKeeper string
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Change the default keepers",
		Long:  "Changes the keepers whose flag is given; an empty value clears it. Hive uses them at once, without a restart. Accounts that have a keeper keep it.",
		Example: "  hive settings keepers set --default-keeper adjutant-keeper\n" +
			"  hive settings keepers set --default-login-keeper \"\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			req := &hivev1.PutKeeperSettingsRequest{}
			if cmd.Flags().Changed("default-keeper") {
				req.DefaultKeeper = &keeper
			}
			if cmd.Flags().Changed("default-login-keeper") {
				req.DefaultLoginKeeper = &loginKeeper
			}
			if req.DefaultKeeper == nil && req.DefaultLoginKeeper == nil {
				return errors.New("give --default-keeper, --default-login-keeper or both")
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			k, err := c.PutKeeperSettings(cmd.Context(), req)
			if err != nil {
				return err
			}
			return printKeepers(cmd.OutOrStdout(), *jsonOut, k)
		},
	}
	cmd.Flags().StringVar(&keeper, "default-keeper", "", "Keeper of new openai-chatgpt accounts that name none; empty clears it")
	cmd.Flags().StringVar(&loginKeeper, "default-login-keeper", "", "Keeper that apps suggest for claude-acp, agy-acp, github-copilot and grok-acp accounts; empty clears it")
	return cmd
}
