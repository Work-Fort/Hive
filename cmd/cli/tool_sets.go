// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func newToolSetsCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "tool-sets",
		Aliases: []string{"tool-set"},
		Short:   "Manage tool sets and the agent images built from them",
		Example: "  hive tool-sets apply media --file media.yaml\n" +
			"  hive tool-sets get media --json\n" +
			"  hive tool-sets report-image media --runtime adjutant-acp --node node-1 --image localhost/adjutant-acp-media:3 --revision 3",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List tool sets",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			sets, err := c.ListToolSets(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), sets)
			}
			for _, t := range sets {
				printToolSet(cmd.OutOrStdout(), t)
			}
			return nil
		},
	}

	getCmd := &cobra.Command{
		Use:   "get <name>",
		Short: "Get a tool set and its current images (--json also shows the content)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			t, err := c.GetToolSet(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), t)
			}
			printToolSet(cmd.OutOrStdout(), *t)
			for _, i := range t.Images {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s\tnode=%s\t%s\trevision=%d\n", i.Runtime, i.NodeID, i.Image, i.SetRevision)
			}
			return nil
		},
	}

	var file string
	applyCmd := &cobra.Command{
		Use:   "apply <name>",
		Short: "Create or replace a tool set from a YAML or JSON file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, ok, err := readTextInput("", file, false, cmd.Flags().Changed("file"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("--file is required")
			}
			in, err := parseToolSet([]byte(raw))
			if err != nil {
				return fmt.Errorf("parse %q: %w", file, err)
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			t, err := c.PutToolSet(cmd.Context(), args[0], *in)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), t)
			}
			printToolSet(cmd.OutOrStdout(), *t)
			return nil
		},
	}
	applyCmd.Flags().StringVar(&file, "file", "", "File with description, packages, binaries, env and checks (- for stdin)")

	deleteCmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a tool set that no agent uses",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteToolSet(cmd.Context(), args[0]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"name": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted tool set %s\n", args[0])
			return nil
		},
	}

	var report client.ToolSetImageReport
	reportCmd := &cobra.Command{
		Use:   "report-image <name>",
		Short: "Report an image built from a tool set, and roll it out to the set's agents",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			out, err := c.ReportToolSetImage(cmd.Context(), args[0], report)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s is current for %s on node %s\n", out.Image.Image, out.Image.Runtime, out.Image.NodeID)
			for _, q := range out.Queued {
				fmt.Fprintf(cmd.OutOrStdout(), "queued\t%s\t%s\n", q.AgentID, q.ReplacementID)
			}
			for _, s := range out.Skipped {
				fmt.Fprintf(cmd.OutOrStdout(), "skipped\t%s\t%s\n", s.AgentID, s.Reason)
			}
			return nil
		},
	}
	reportCmd.Flags().StringVar(&report.Runtime, "runtime", "", "Runtime the image is for, as in hive runtime-images")
	reportCmd.Flags().StringVar(&report.NodeID, "node", "", "Nexus node ID that has the image")
	reportCmd.Flags().StringVar(&report.Image, "image", "", "Image as Nexus lists it")
	reportCmd.Flags().Int64Var(&report.SetRevision, "revision", 0, "Revision of the tool set that the build read")
	for _, f := range []string{"runtime", "node", "image", "revision"} {
		_ = reportCmd.MarkFlagRequired(f)
	}

	cmd.AddCommand(listCmd, getCmd, applyCmd, deleteCmd, reportCmd)
	return cmd
}

// parseToolSet reads YAML, of which JSON is a subset, and refuses unknown fields
// and duplicate keys. It decodes by way of JSON because the client's types have
// JSON names only, which also refuses a number where a string is needed: YAML
// would turn the version 1.10 into 1.1.
func parseToolSet(raw []byte) (*client.ToolSetInput, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if len(doc) == 0 {
		return nil, errors.New("the file is empty")
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var in client.ToolSetInput
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return nil, err
	}
	return &in, nil
}

func printToolSet(w io.Writer, t client.ToolSet) {
	fmt.Fprintf(w, "%s\trevision=%d\tpackages=%d\tbinaries=%d\timages=%d\t%s\n",
		t.Name, t.Revision, len(t.Packages), len(t.Binaries), len(t.Images), t.Description)
}
