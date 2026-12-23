// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newRuntimeImagesCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	var req hivev1.ResolveRuntimeImageRequest

	cmd := &cobra.Command{
		Use:   "runtime-images",
		Short: "List the image of each runtime and tool set, or find one",
		Long: "Without --runtime, lists the whole map (change it with set and delete). With --runtime and one of --variant and --current-image, prints the image " +
			"Hive picks: --current-image keeps that image's tool set (variant) and changes the runtime. Requires profile:resolve, agent:read or agent:manage.",
		Example: "  hive runtime-images\n" +
			"  hive runtime-images --runtime acp --variant dev\n" +
			"  hive runtime-images --runtime adjutant-openai --current-image localhost/adjutant-acp-dev:v3",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if req.Runtime == "" && (req.ToolSet != "" || req.CurrentImage != "") {
				return errors.New("--variant and --current-image need --runtime")
			}
			if req.Runtime != "" && (req.ToolSet == "") == (req.CurrentImage == "") {
				return errors.New("--runtime needs exactly one of --variant and --current-image")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if req.Runtime == "" {
				list, err := c.ListRuntimeImages(cmd.Context())
				if err != nil {
					return err
				}
				if jsonOut {
					return writeJSON(out, list)
				}
				for _, i := range list.GetImages() {
					printRuntimeImage(out, i)
				}
				return nil
			}
			img, err := c.ResolveRuntimeImage(cmd.Context(), &req)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(out, img)
			}
			printRuntimeImage(out, img)
			return nil
		},
	}
	bindClientFlags(cmd, &opts, &jsonOut)
	cmd.AddCommand(newRuntimeImagesSetCmd(&opts, &jsonOut), newRuntimeImagesDeleteCmd(&opts))
	cmd.Flags().StringVar(&req.Runtime, "runtime", "", "Runtime to find the image for; aliases such as acp are accepted")
	cmd.Flags().StringVar(&req.ToolSet, "variant", "", "Tool set (variant) the image must have")
	cmd.Flags().StringVar(&req.CurrentImage, "current-image", "", "Image in use now; its tool set is kept")
	return cmd
}

func printRuntimeImage(w io.Writer, i *hivev1.RuntimeImage) {
	fmt.Fprintf(w, "%s\t%s\t%s\n", i.GetRuntime(), i.GetToolSet(), i.GetImage())
}

// newRuntimeImagesSetCmd shares the client flags of the parent command.
func newRuntimeImagesSetCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	return &cobra.Command{
		Use:   "set <runtime> <tool-set> <image>",
		Short: "Set the image of a runtime with a tool set",
		Long: "Creates or replaces one entry; Hive uses it at once, without a restart. Names are case-insensitive. " +
			"An image may belong to one runtime and tool set only. Requires agent:manage on every team.",
		Example: "  hive runtime-images set adjutant-acp dev localhost/adjutant-acp-dev:v4",
		Args:    cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			img, err := c.PutRuntimeImage(cmd.Context(), args[0], args[1], args[2])
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), img)
			}
			printRuntimeImage(cmd.OutOrStdout(), img)
			return nil
		},
	}
}

func newRuntimeImagesDeleteCmd(opts *cliclient.Options) *cobra.Command {
	return &cobra.Command{
		Use:     "delete <runtime> <tool-set>",
		Short:   "Remove the image of a runtime with a tool set",
		Long:    "Hive stops using it at once, without a restart. Requires agent:manage on every team.",
		Example: "  hive runtime-images delete adjutant-acp dev",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			if err := c.DeleteRuntimeImage(cmd.Context(), args[0], args[1]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted %s/%s\n", args[0], args[1])
			return nil
		},
	}
}
