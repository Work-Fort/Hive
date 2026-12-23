// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// bundleClient returns a REST client for the bundle and assignment commands.
// They have no offline mode: the daemon validates bundles and enforces the
// privileged-bundle rules. Without remote configuration it targets the local
// daemon.
func bundleClient(cmd *cobra.Command, opts *cliclient.Options) (*client.Client, error) {
	if f := cmd.Flags().Lookup("db"); f != nil && f.Changed {
		return nil, fmt.Errorf("--db is not supported for %q; it needs a running daemon", cmd.CommandPath())
	}
	opts.Resolve(cmd)
	return opts.RESTClient()
}

// parseScope parses "k=v" pairs into a scope map (nil when empty).
func parseScope(pairs []string) (map[string]string, error) {
	var scope map[string]string
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("invalid scope %q: want key=value", p)
		}
		if _, dup := scope[k]; dup {
			return nil, fmt.Errorf("duplicate scope key %q", k)
		}
		if scope == nil {
			scope = map[string]string{}
		}
		scope[k] = v
	}
	return scope, nil
}

// parseGrant parses "<permission>[@k=v,k2=v2]".
func parseGrant(s string) (*policyv1.Grant, error) {
	perm, rest, scoped := strings.Cut(s, "@")
	perm = strings.TrimSpace(perm)
	if perm == "" {
		return nil, fmt.Errorf("invalid grant %q: permission is empty", s)
	}
	g := &policyv1.Grant{Permission: perm}
	if scoped {
		scope, err := parseScope(strings.Split(rest, ","))
		if err != nil {
			return nil, fmt.Errorf("invalid grant %q: %w", s, err)
		}
		g.Scope = scope
	}
	return g, nil
}

func formatScope(scope map[string]string) string {
	parts := make([]string, 0, len(scope))
	for _, k := range slices.Sorted(maps.Keys(scope)) {
		parts = append(parts, k+"="+scope[k])
	}
	return strings.Join(parts, ",")
}

func printBundle(b *policyv1.Bundle) {
	priv := ""
	if b.Privileged {
		priv = " [privileged]"
	}
	grants := make([]string, len(b.Grants))
	for i, g := range b.Grants {
		grants[i] = g.Permission
		if len(g.Scope) > 0 {
			grants[i] += "@" + formatScope(g.Scope)
		}
	}
	// Scopes contain commas, so grants are space separated.
	fmt.Printf("  %s%s: %s", b.Name, priv, strings.Join(grants, " "))
	if b.Description != "" {
		fmt.Printf("  # %s", b.Description)
	}
	fmt.Println()
}

func printAssignment(a *policyv1.BundleAssignment) {
	fmt.Printf("  %s bundle=%s target=%s", a.Id, a.Bundle, strings.Join(a.Principals, ", "))
	if len(a.Scope) > 0 {
		fmt.Printf(" scope=[%s]", formatScope(a.Scope))
	}
	if a.Description != "" {
		fmt.Printf("  # %s", a.Description)
	}
	fmt.Println()
}

// baseRevisionFlag registers --base-revision on a bundle or assignment
// write.
func baseRevisionFlag(c *cobra.Command, rev *int64) {
	c.Flags().Int64Var(rev, "base-revision", 0,
		"Fail (409) unless this is still the current bundles revision (the revision of list --json)")
	requirePositiveBaseRevision(c, rev)
}

// requirePositiveBaseRevision rejects an explicit --base-revision of 0 or
// less, which would otherwise send no If-Match and save unconditionally.
func requirePositiveBaseRevision(c *cobra.Command, rev *int64) {
	prev := c.PreRunE
	c.PreRunE = func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("base-revision") && *rev <= 0 {
			return fmt.Errorf("--base-revision must be a positive revision, got %d", *rev)
		}
		if prev != nil {
			return prev(cmd, args)
		}
		return nil
	}
}

type bundleFlags struct {
	grants             []string
	label, description string
	file               string
	baseRevision       int64
}

func (f *bundleFlags) register(c *cobra.Command) {
	c.Flags().StringArrayVar(&f.grants, "grant", nil, "Grant <service:resource:action>[@k=v,k2=v2] (repeatable)")
	c.Flags().StringVar(&f.label, "label", "", "Label")
	c.Flags().StringVar(&f.description, "description", "", "Description")
	c.Flags().StringVar(&f.file, "file", "", "Bundle JSON file; other flags override its fields")
	baseRevisionFlag(c, &f.baseRevision)
}

// bundle builds the request body from --file and the flags.
func (f *bundleFlags) bundle(cmd *cobra.Command, name string) (*policyv1.Bundle, error) {
	b := &policyv1.Bundle{}
	if f.file != "" {
		data, err := os.ReadFile(f.file)
		if err != nil {
			return nil, err
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(b); err != nil {
			return nil, fmt.Errorf("parse %s: %w", f.file, err)
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, fmt.Errorf("parse %s: unexpected data after the bundle", f.file)
		}
		if b.Name != "" && b.Name != name {
			return nil, fmt.Errorf("bundle name %q in %s does not match %q", b.Name, f.file, name)
		}
	}
	b.Name = name
	b.Privileged = false // read-only
	if cmd.Flags().Changed("label") {
		b.Label = f.label
	}
	if cmd.Flags().Changed("description") {
		b.Description = f.description
	}
	if cmd.Flags().Changed("grant") {
		b.Grants = nil
		for _, s := range f.grants {
			g, err := parseGrant(s)
			if err != nil {
				return nil, err
			}
			b.Grants = append(b.Grants, g)
		}
	}
	return b, nil
}

func newBundlesCmd(opts *cliclient.Options) *cobra.Command {
	cmd := &cobra.Command{Use: "bundles", Short: "Manage shared permission bundles"}

	var listJSON bool
	list := &cobra.Command{
		Use: "list", Short: "List permission bundles", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			res, err := c.ListPolicyBundles(cmd.Context())
			if err != nil {
				return err
			}
			if listJSON {
				return writeJSON(res)
			}
			for _, b := range res.Bundles {
				printBundle(b)
			}
			return nil
		},
	}
	list.Flags().BoolVar(&listJSON, "json", false, "Emit JSON output")

	var getJSON bool
	get := &cobra.Command{
		Use: "get <name>", Short: "Show a permission bundle", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			b, err := c.GetPolicyBundle(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if getJSON {
				return writeJSON(b)
			}
			printBundle(b)
			return nil
		},
	}
	get.Flags().BoolVar(&getJSON, "json", false, "Emit JSON output")

	var createIn bundleFlags
	create := &cobra.Command{
		Use: "create <name>", Short: "Create a permission bundle", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := createIn.bundle(cmd, args[0])
			if err != nil {
				return err
			}
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			b, err := c.CreatePolicyBundle(cmd.Context(), in, client.IfBundlesRevision(createIn.baseRevision))
			if err != nil {
				return err
			}
			printBundle(b)
			return nil
		},
	}
	createIn.register(create)

	var updateIn bundleFlags
	update := &cobra.Command{
		Use: "update <name>", Short: "Replace a permission bundle", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := updateIn.bundle(cmd, args[0])
			if err != nil {
				return err
			}
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			b, err := c.UpdatePolicyBundle(cmd.Context(), args[0], in, client.IfBundlesRevision(updateIn.baseRevision))
			if err != nil {
				return err
			}
			printBundle(b)
			return nil
		},
	}
	updateIn.register(update)

	var delBundleBase int64
	del := &cobra.Command{
		Use: "delete <name>", Short: "Delete a permission bundle", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			if err := c.DeletePolicyBundle(cmd.Context(), args[0], client.IfBundlesRevision(delBundleBase)); err != nil {
				return err
			}
			fmt.Printf("deleted bundle %s\n", args[0])
			return nil
		},
	}
	baseRevisionFlag(del, &delBundleBase)

	cmd.AddCommand(list, get, create, update, del, newBundleRevisionsCmd(opts), newBundleRollbackCmd(opts))
	return cmd
}

type assignmentFlags struct {
	bundle, target, description string
	scope                       []string
	baseRevision                int64
}

func (f *assignmentFlags) register(c *cobra.Command) {
	c.Flags().StringVar(&f.bundle, "bundle", "", "Bundle name (required)")
	c.Flags().StringVar(&f.target, "target", "", "Target: team:<slug>, role:<name> or an agent name (required)")
	c.Flags().StringArrayVar(&f.scope, "scope", nil, "Scope key=value (repeatable)")
	c.Flags().StringVar(&f.description, "description", "", "Description")
	_ = c.MarkFlagRequired("bundle")
	_ = c.MarkFlagRequired("target")
	baseRevisionFlag(c, &f.baseRevision)
}

func (f *assignmentFlags) assignment(id string) (*policyv1.BundleAssignment, error) {
	scope, err := parseScope(f.scope)
	if err != nil {
		return nil, err
	}
	return &policyv1.BundleAssignment{
		Id: id, Bundle: f.bundle, Principals: []string{f.target}, Scope: scope, Description: f.description,
	}, nil
}

func newAssignmentsCmd(opts *cliclient.Options) *cobra.Command {
	cmd := &cobra.Command{Use: "assignments", Short: "Manage central bundle assignments"}

	var listJSON bool
	list := &cobra.Command{
		Use: "list", Short: "List bundle assignments", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			res, err := c.ListBundleAssignments(cmd.Context())
			if err != nil {
				return err
			}
			if listJSON {
				return writeJSON(res)
			}
			for _, a := range res.Assignments {
				printAssignment(a)
			}
			return nil
		},
	}
	list.Flags().BoolVar(&listJSON, "json", false, "Emit JSON output")

	var getJSON bool
	get := &cobra.Command{
		Use: "get <id>", Short: "Show a bundle assignment", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			a, err := c.GetBundleAssignment(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if getJSON {
				return writeJSON(a)
			}
			printAssignment(a)
			return nil
		},
	}
	get.Flags().BoolVar(&getJSON, "json", false, "Emit JSON output")

	var createIn assignmentFlags
	var createID string
	create := &cobra.Command{
		Use: "create", Short: "Assign a bundle to a team, role or agent", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := createIn.assignment(createID)
			if err != nil {
				return err
			}
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			a, err := c.CreateBundleAssignment(cmd.Context(), in, client.IfBundlesRevision(createIn.baseRevision))
			if err != nil {
				return err
			}
			printAssignment(a)
			return nil
		},
	}
	createIn.register(create)
	create.Flags().StringVar(&createID, "id", "", "Assignment ID (generated when empty)")

	var updateIn assignmentFlags
	update := &cobra.Command{
		Use: "update <id>", Short: "Replace a bundle assignment", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := updateIn.assignment(args[0])
			if err != nil {
				return err
			}
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			a, err := c.UpdateBundleAssignment(cmd.Context(), args[0], in, client.IfBundlesRevision(updateIn.baseRevision))
			if err != nil {
				return err
			}
			printAssignment(a)
			return nil
		},
	}
	updateIn.register(update)

	var delAssignmentBase int64
	del := &cobra.Command{
		Use: "delete <id>", Short: "Delete a bundle assignment", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := bundleClient(cmd, opts)
			if err != nil {
				return err
			}
			if err := c.DeleteBundleAssignment(cmd.Context(), args[0], client.IfBundlesRevision(delAssignmentBase)); err != nil {
				return err
			}
			fmt.Printf("deleted assignment %s\n", args[0])
			return nil
		},
	}
	baseRevisionFlag(del, &delAssignmentBase)

	cmd.AddCommand(list, get, create, update, del)
	return cmd
}
