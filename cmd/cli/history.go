// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// parseWhen reads a date (2026-12-01, UTC midnight) or an RFC 3339 time.
func parseWhen(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid --before %q: use a date (2026-12-01) or an RFC 3339 time", v)
}

// deletedLevels are the levels 'hive history deleted' filters by, with the
// document kind of each.
var deletedLevels = map[string]string{
	"org": "org_memory", "team": "team_memory", "project": "project_memory", "agent": "memory", "role": "role",
}

// deletedLevel is the level of a document kind, or the kind itself when unknown.
func deletedLevel(kind string) string {
	for level, k := range deletedLevels {
		if k == kind {
			return level
		}
	}
	return kind
}

// newHistoryCmd is 'hive history': what became of documents of every level.
// The history of one document is under 'hive memory' and 'hive docs'.
func newHistoryCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List deleted memory and role documents",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var list client.DeletedListOptions
	deleted := &cobra.Command{
		Use:   "deleted",
		Short: "List deleted documents, newest deletion first",
		Long: "Lists the deleted documents you could read while they existed. Each line shows the ID, level,\n" +
			"owner, number of the deleting version, time, who deleted it and title. Bring one back with\n" +
			"'hive memory restore <doc-id> <number>', or 'hive docs restore' for a role document.",
		Example: "  hive history deleted\n" +
			"  hive history deleted --level team --owner team_abc --json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, ok := deletedLevels[list.Level]; list.Level != "" && !ok {
				return fmt.Errorf("invalid --level %q: must be org, team, project, agent or role", list.Level)
			}
			if list.Cursor < 0 {
				return fmt.Errorf("invalid --cursor %d: must not be negative", list.Cursor)
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			page, err := c.ListDeletedDocuments(cmd.Context(), list)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if jsonOut {
				return writeJSON(w, page)
			}
			for _, d := range page.Documents {
				owner, title := d.OwnerID, d.Title
				switch {
				case owner == "":
					owner = "-"
				case !d.OwnerExists:
					owner += " (gone)"
				}
				if d.Purged {
					title = "(purged)"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
					d.DocumentID, deletedLevel(d.Kind), owner, d.Number, d.DeletedAt.UTC().Format(time.RFC3339), d.DeletedBy, title)
			}
			if page.NextCursor > 0 {
				fmt.Fprintf(w, "More: --cursor %d\n", page.NextCursor)
			}
			return nil
		},
	}
	deleted.Flags().StringVar(&list.Level, "level", "", "Only documents of this level: org, team, project, agent or role")
	deleted.Flags().StringVar(&list.Owner, "owner", "", "Only documents of this team, project, agent or role ID")
	deleted.Flags().IntVar(&list.Cursor, "cursor", 0, "The next page, as printed at the end of the previous one")
	cmd.AddCommand(deleted)
	return cmd
}

// newHistoryCmds returns the version commands, history, show, restore and
// purge, for 'hive memory' and 'hive docs'. noun is "memory" or "docs"
// (role documents); purge targets differ by it.
func newHistoryCmds(opts *cliclient.Options, jsonOut *bool, noun string) []*cobra.Command {
	history := &cobra.Command{
		Use:   "history <doc-id>",
		Short: "List the versions of a document, newest first",
		Long: "Every change of a document is kept as a version, also after the document was deleted.\n" +
			"A purged version shows its number, action, actor and time, but no title or content.",
		Args: cobra.ExactArgs(1),
	}
	var before, limit int
	history.Flags().IntVar(&before, "before", 0, "Only versions with a lower number (the next page)")
	history.Flags().IntVar(&limit, "limit", 0, "Maximum number of versions (default 50)")
	history.RunE = func(cmd *cobra.Command, args []string) error {
		c, err := newClient(cmd, opts)
		if err != nil {
			return err
		}
		page, err := c.ListDocumentRevisions(cmd.Context(), args[0], client.RevisionListOptions{Before: before, Limit: limit})
		if err != nil {
			return err
		}
		if *jsonOut {
			return writeJSON(cmd.OutOrStdout(), page)
		}
		for _, r := range page.Revisions {
			title := r.Title
			if r.Purged {
				title = fmt.Sprintf("(purged by %s at %s)", r.PurgedBy, r.PurgedAt.UTC().Format(time.RFC3339))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%d\t%s\t%s\t%s\t%s\n", r.Number, r.CreatedAt.UTC().Format(time.RFC3339), r.Action, r.Actor, title)
		}
		if page.NextBefore > 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "More: --before %d\n", page.NextBefore)
		}
		return nil
	}

	show := &cobra.Command{
		Use:   "show <doc-id> <number>",
		Short: "Show one version of a document with its content",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 1 {
				return fmt.Errorf("invalid version %q: use a number from 1", args[1])
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			r, err := c.GetDocumentRevision(cmd.Context(), args[0], n)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			if r.Purged {
				fmt.Fprintf(cmd.OutOrStdout(), "Version %d of %s was purged by %s at %s; its title and content are gone.\n",
					r.Number, r.DocumentID, r.PurgedBy, r.PurgedAt.UTC().Format(time.RFC3339))
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "# %s (%s, version %d, %s by %s at %s)\n\n%s\n",
				r.Title, r.DocumentID, r.Number, r.Action, r.Actor, r.CreatedAt.UTC().Format(time.RFC3339), r.Content)
			return nil
		},
	}

	restore := &cobra.Command{
		Use:   "restore <doc-id> <number>",
		Short: "Write a version of a document as a new version",
		Long: "Writes the title, content and load of the version as a new version; history is never rewritten.\n" +
			"A deleted document comes back under its ID if its owner still exists. A purged version cannot be restored.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 1 {
				return fmt.Errorf("invalid version %q: use a number from 1", args[1])
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			d, err := c.RestoreDocumentRevision(cmd.Context(), args[0], n)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Restored version %d of %s as a new version\n", n, d.ID)
			return nil
		},
	}

	var target client.PurgeTarget
	var targetTeam, targetProject, beforeStr, reason string
	var keepLast int
	var revisions []int
	var dryRun bool
	purge := &cobra.Command{
		Use:   "purge",
		Short: "Remove old versions' title and content for good",
		Long: "Purge removes the title and content of old versions for good; their rows stay, with number, action,\n" +
			"actor and time, and who purged them and when. The current version of an existing document is never\n" +
			"purged. Needs history:purge on the team of the target.\n\n" +
			"Give one target (--document, --agent, --team, --project, --role or --org) and exactly one rule\n" +
			"(--before, --keep-last or --revisions). --dry-run counts without changing anything.",
		Example: "  hive " + noun + " purge --document doc_abc --keep-last 5 --dry-run\n" +
			"  hive " + noun + " purge --document doc_abc --revisions 3,4 --reason \"secret saved by mistake\"\n" +
			"  hive " + noun + " purge --agent agent-1 --before 2026-06-01",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			if targetTeam != "" {
				if target.Team, err = resolveTeam(cmd.Context(), c, targetTeam); err != nil {
					return err
				}
			}
			if targetProject != "" {
				if target.Project, err = resolveProject(cmd.Context(), c, targetProject); err != nil {
					return err
				}
			}
			req := client.PurgeRevisionsRequest{Target: target, KeepLast: keepLast, Revisions: revisions, Reason: reason, DryRun: dryRun}
			if beforeStr != "" {
				t, err := parseWhen(beforeStr)
				if err != nil {
					return err
				}
				req.Before = &t
			}
			res, err := c.PurgeDocumentRevisions(cmd.Context(), req)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			verb := "Purged"
			if res.DryRun {
				verb = "Would purge"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %d versions of %d documents\n", verb, res.Revisions, res.Documents)
			return nil
		},
	}
	f := purge.Flags()
	f.StringVar(&target.Document, "document", "", "Purge the versions of this document")
	if noun == "memory" {
		f.StringVar(&target.Agent, "agent", "", "Purge the versions of all memory of this agent, also deleted documents")
		f.StringVar(&targetTeam, "team", "", "Purge the versions of all memory of this team (ID, or me)")
		f.StringVar(&targetProject, "project", "", "Purge the versions of all memory of this project (name or ID; me)")
		f.BoolVar(&target.Org, "org", false, "Purge the versions of all organization memory")
	} else {
		f.StringVar(&target.Role, "role", "", "Purge the versions of all documents of this role")
	}
	f.StringVar(&beforeStr, "before", "", "Rule: versions made before this date (2026-12-01) or RFC 3339 time")
	f.IntVar(&keepLast, "keep-last", 0, "Rule: per document, keep the newest N versions (at least 1)")
	f.IntSliceVar(&revisions, "revisions", nil, "Rule: these version numbers of --document, comma separated")
	f.StringVar(&reason, "reason", "", "Why, for the audit log")
	f.BoolVar(&dryRun, "dry-run", false, "Count what would be purged without changing anything")
	return []*cobra.Command{history, show, restore, purge}
}
