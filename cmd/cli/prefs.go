// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// newPrefsCmd manages the caller's own namespaced preferences
// (/v1/me/preferences). They are keyed by the OIDC subject, or by the
// canonical name for API-key and mTLS callers.
func newPrefsCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "prefs",
		Short: "Read and write your own namespaced preferences",
		Long: "Your preferences are JSON objects in namespaces (^[a-z][a-z0-9-]{0,62}$, at most 64, 16 KiB each). " +
			"Nobody else, not even an admin, can read or change them.",
		Example: "  hive prefs list\n" +
			"  hive prefs get scope\n" +
			"  hive prefs set scope '{\"theme\":\"dark\",\"old\":null}'\n" +
			"  echo '{\"theme\":\"dark\"}' | hive prefs set scope - --replace --if-match 3\n" +
			"  hive prefs reset scope",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	ifMatchOpt := func(c *cobra.Command, v int64) client.PreferenceWriteOptions {
		if c.Flags().Changed("if-match") {
			return client.PreferenceWriteOptions{IfMatch: &v}
		}
		return client.PreferenceWriteOptions{}
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List all of your namespaces",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			all, err := c.ListPreferences(cmd.Context(), "")
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), all)
			}
			names := make([]string, 0, len(all.Preferences))
			for ns := range all.Preferences {
				names = append(names, ns)
			}
			slices.Sort(names)
			for _, ns := range names {
				p := all.Preferences[ns]
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%d\t%s\n", ns, p.Revision, formatPrefTime(p.UpdatedAt))
			}
			return nil
		},
	}

	var ifNoneMatch int64
	getCmd := &cobra.Command{
		Use:   "get <namespace>",
		Short: "Print one namespace's value (--json: with revision and time)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			inm := int64(-1)
			if cmd.Flags().Changed("if-none-match") {
				inm = ifNoneMatch
			}
			p, err := c.GetPreference(cmd.Context(), args[0], inm)
			if errors.Is(err, client.ErrNotModified) {
				if jsonOut {
					return writeJSON(cmd.OutOrStdout(), map[string]any{"revision": inm, "status": "not_modified"})
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Not modified")
				return nil
			}
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), p)
			}
			return writePrefValue(cmd.OutOrStdout(), p)
		},
	}
	getCmd.Flags().Int64Var(&ifNoneMatch, "if-none-match", 0, "Revision you already have: prints \"Not modified\" when still current")

	var setIfMatch int64
	var replace bool
	setCmd := &cobra.Command{
		Use:   "set <namespace> <json|->",
		Short: "Merge a JSON merge patch (RFC 7396) into a namespace; null deletes a key",
		Long: "Merges the JSON object into the namespace (RFC 7396: nested objects merge, null deletes a key). " +
			"Use - to read it from stdin, --replace to replace the whole value instead, and --if-match to fail when " +
			"someone wrote the namespace since you read revision N.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw := args[1]
			if raw == "-" {
				b, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return fmt.Errorf("read stdin: %w", err)
				}
				raw = string(b)
			}
			raw = strings.TrimSpace(raw)
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(raw), &obj); err != nil || obj == nil {
				return errors.New("the value must be a JSON object")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			wo := ifMatchOpt(cmd, setIfMatch)
			var p *client.Preference
			if replace {
				p, err = c.PutPreference(cmd.Context(), args[0], json.RawMessage(raw), wo)
			} else {
				p, err = c.PatchPreference(cmd.Context(), args[0], json.RawMessage(raw), wo)
			}
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), p)
			}
			return writePrefValue(cmd.OutOrStdout(), p)
		},
	}
	setCmd.Flags().BoolVar(&replace, "replace", false, "Replace the whole value instead of merging")
	setCmd.Flags().Int64Var(&setIfMatch, "if-match", 0, "Only write if the namespace is still at this revision (0: never written)")

	var resetIfMatch int64
	resetCmd := &cobra.Command{
		Use:   "reset <namespace>",
		Short: "Reset a namespace to {}",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.ResetPreference(cmd.Context(), args[0], ifMatchOpt(cmd, resetIfMatch)); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"namespace": args[0], "status": "reset"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Reset %s\n", args[0])
			return nil
		},
	}
	resetCmd.Flags().Int64Var(&resetIfMatch, "if-match", 0, "Only reset if the namespace is still at this revision")

	cmd.AddCommand(listCmd, getCmd, setCmd, resetCmd)
	return cmd
}

func formatPrefTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

// writePrefValue prints the value as indented JSON.
func writePrefValue(w io.Writer, p *client.Preference) error {
	v := p.Value
	if v == nil {
		v = map[string]json.RawMessage{}
	}
	return writeJSON(w, v)
}
