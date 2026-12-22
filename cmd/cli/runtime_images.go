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
		Long: "Without --runtime, lists the whole map. With --runtime and one of --variant and --current-image, prints the image " +
			"Hive picks: --current-image keeps that image's tool set (variant) and changes the runtime. Requires profile:resolve.",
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
	cmd.Flags().StringVar(&req.Runtime, "runtime", "", "Runtime to find the image for; aliases such as acp are accepted")
	cmd.Flags().StringVar(&req.ToolSet, "variant", "", "Tool set (variant) the image must have")
	cmd.Flags().StringVar(&req.CurrentImage, "current-image", "", "Image in use now; its tool set is kept")
	return cmd
}

func printRuntimeImage(w io.Writer, i *hivev1.RuntimeImage) {
	fmt.Fprintf(w, "%s\t%s\t%s\n", i.GetRuntime(), i.GetToolSet(), i.GetImage())
}
