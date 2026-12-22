// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// newMemoryReviewCmd is 'hive memory review': the memory a reviewer at one
// level sees, with the levels below it.
func newMemoryReviewCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	var level, owner string
	var content bool
	cmd := &cobra.Command{
		Use:   "review",
		Short: "List the memory of a level together with the levels below it, for memory reviews",
		Long: "Lists what a reviewer at one level sees during a memory review (nap time):\n" +
			"  --level org      organization memory, then every project's and team's memory\n" +
			"  --level project  the project's memory, then its agents' memory\n" +
			"  --level team     the team's memory, then the memory of its agents\n" +
			"  --level agent    the agent's own memory\n" +
			"--owner names the project, team or agent (ID or name); it defaults to your own.\n" +
			"Each line shows the ID, level, owner, load and title, and the review marks:\n" +
			"given by (a rule a person gave: never delete it on your own judgment) and\n" +
			"promoted from (where a promoted rule came from: do not move it back down).\n" +
			"Documents you may not read are left out and counted.",
		Example: "  hive memory review --level team\n" +
			"  hive memory review --level project --owner sharkfin --content --json\n" +
			"  hive memory review --level org",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			switch level {
			case "org":
				if owner != "" {
					return errors.New("--owner cannot be combined with --level org")
				}
			case "project", "team", "agent":
				if owner == "" {
					me, err := resolveSelfAgent(cmd.Context(), c)
					if err != nil {
						return err
					}
					owner = map[string]string{"project": me.Project, "team": me.TeamID, "agent": me.ID}[level]
					if owner == "" {
						return fmt.Errorf("you belong to no %s: pass --owner", level)
					}
				}
			default:
				return fmt.Errorf("invalid --level %q: must be org, project, team or agent", level)
			}
			r, err := c.ReviewMemory(cmd.Context(), level, owner, content)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			w := cmd.OutOrStdout()
			for _, d := range r.Documents {
				ownerName := d.OwnerName
				if ownerName == "" {
					ownerName = "-"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", d.ID, d.Level, ownerName, d.Load, d.Title)
				if d.GivenBy != "" {
					fmt.Fprintf(w, "\tgiven by: %s\n", d.GivenBy)
				}
				if len(d.PromotedFrom) > 0 {
					fmt.Fprintf(w, "\tpromoted from: %s\n", formatMemorySources(d.PromotedFrom))
				}
				if content && d.Content != "" {
					for _, line := range strings.Split(d.Content, "\n") {
						fmt.Fprintf(w, "\t| %s\n", line)
					}
				}
			}
			if r.Unreadable > 0 {
				fmt.Fprintf(w, "(%d documents left out: you may not read them)\n", r.Unreadable)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&level, "level", "", "Reviewer level: org, project, team or agent")
	cmd.Flags().StringVar(&owner, "owner", "", "Project, team or agent under review (ID or name; default: your own)")
	cmd.Flags().BoolVar(&content, "content", false, "Include each document's content")
	_ = cmd.MarkFlagRequired("level")
	return cmd
}

// newMemoryMarkCmd is 'hive memory mark': set the review marks of a memory
// document.
func newMemoryMarkCmd(opts *cliclient.Options, jsonOut *bool) *cobra.Command {
	var givenBy string
	var clearGivenBy, clearFrom bool
	var from, addFrom []string
	cmd := &cobra.Command{
		Use:   "mark <doc-id>",
		Short: "Mark a memory document as a person's rule or record where a promoted rule came from",
		Long: "Sets the review marks of a memory document of any level:\n" +
			"  --given-by <name>  the person who gave the rule; memory reviews never delete it\n" +
			"                     on their own judgment\n" +
			"  --from <level>:<owner-id>:<doc-id>  (repeatable) the lower-level documents a\n" +
			"                     promoted rule was made from; replaces the recorded list\n" +
			"  --add-from ...     adds sources to the recorded list\n" +
			"Marks you do not pass are kept. Each change is a new version of the document.",
		Example: "  hive memory mark doc_abc --given-by kaz\n" +
			"  hive memory mark doc_team1 --from agent:ag_1:doc_x --from agent:ag_2:doc_y\n" +
			"  hive memory mark doc_abc --clear-given-by --clear-from",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			fl := cmd.Flags()
			if fl.Changed("given-by") && clearGivenBy {
				return errors.New("--given-by and --clear-given-by exclude each other")
			}
			if clearFrom && (len(from) > 0 || len(addFrom) > 0) {
				return errors.New("--clear-from cannot be combined with --from or --add-from")
			}
			if len(from) > 0 && len(addFrom) > 0 {
				return errors.New("--from and --add-from exclude each other")
			}
			var m client.MemoryMarks
			if fl.Changed("given-by") || clearGivenBy {
				g := givenBy
				if clearGivenBy {
					g = ""
				}
				m.GivenBy = &g
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			switch {
			case clearFrom:
				m.PromotedFrom = &[]client.MemorySource{}
			case len(from) > 0:
				srcs, err := parseMemorySources(from)
				if err != nil {
					return err
				}
				m.PromotedFrom = &srcs
			case len(addFrom) > 0:
				added, err := parseMemorySources(addFrom)
				if err != nil {
					return err
				}
				cur, err := c.GetMemory(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				srcs := append([]client.MemorySource{}, cur.PromotedFrom...)
				for _, a := range added {
					dup := false
					for _, s := range srcs {
						dup = dup || s.DocumentID == a.DocumentID
					}
					if !dup {
						srcs = append(srcs, a)
					}
				}
				m.PromotedFrom = &srcs
			}
			if m.GivenBy == nil && m.PromotedFrom == nil {
				return errors.New("nothing to change: pass --given-by, --clear-given-by, --from, --add-from or --clear-from")
			}
			d, err := c.SetMemoryMarks(cmd.Context(), args[0], m)
			if err != nil {
				return err
			}
			if *jsonOut {
				return writeJSON(cmd.OutOrStdout(), d)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Marked document %s\n", d.ID)
			printMemoryMarks(cmd, d.GivenBy, d.PromotedFrom)
			return nil
		},
	}
	cmd.Flags().StringVar(&givenBy, "given-by", "", "Person who gave the rule the document holds")
	cmd.Flags().BoolVar(&clearGivenBy, "clear-given-by", false, "Remove the given-by mark")
	cmd.Flags().StringArrayVar(&from, "from", nil, "Source of a promoted rule as <level>:<owner-id>:<doc-id> (repeatable; replaces the list)")
	cmd.Flags().StringArrayVar(&addFrom, "add-from", nil, "Source to add, as <level>:<owner-id>:<doc-id> (repeatable)")
	cmd.Flags().BoolVar(&clearFrom, "clear-from", false, "Remove every recorded source")
	return cmd
}

// parseMemorySources reads <level>:<owner-id>:<doc-id> values.
func parseMemorySources(vals []string) ([]client.MemorySource, error) {
	out := make([]client.MemorySource, 0, len(vals))
	for _, v := range vals {
		parts := strings.Split(v, ":")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
			return nil, fmt.Errorf("invalid source %q: want <level>:<owner-id>:<doc-id>, such as agent:ag_123:doc_456", v)
		}
		switch parts[0] {
		case "agent", "team", "project":
		default:
			return nil, fmt.Errorf("invalid source %q: level must be agent, team or project", v)
		}
		out = append(out, client.MemorySource{Level: parts[0], OwnerID: parts[1], DocumentID: parts[2]})
	}
	return out, nil
}

func formatMemorySources(srcs []client.MemorySource) string {
	parts := make([]string, len(srcs))
	for i, s := range srcs {
		parts[i] = s.Level + ":" + s.OwnerID + ":" + s.DocumentID
	}
	return strings.Join(parts, ", ")
}

// printMemoryMarks prints a document's review marks, if any.
func printMemoryMarks(cmd *cobra.Command, givenBy string, srcs []client.MemorySource) {
	if givenBy != "" {
		fmt.Fprintf(cmd.OutOrStdout(), "Given by: %s\n", givenBy)
	}
	if len(srcs) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "Promoted from: %s\n", formatMemorySources(srcs))
	}
	if givenBy != "" || len(srcs) > 0 {
		fmt.Fprintln(cmd.OutOrStdout())
	}
}
