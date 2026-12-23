// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// rolloutPoll is how often a followed rollout is read.
var rolloutPoll = 2 * time.Second

var rolloutStatusLabel = map[string]string{
	"waiting":    "waiting",
	"draining":   "finishing its turn",
	"restarting": "restarting",
	"switched":   "switched",
	"updated":    "profile updated (applies at its next start)",
	"pending":    "waiting for its next turn",
	"failed":     "failed",
	"skipped":    "skipped",
	"cancelled":  "cancelled",
}

func newRolloutCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "rollout",
		Aliases: []string{"rollouts", "account-rollout"},
		Short:   "Switch many agents to another account, one at a time",
		Long: "A rollout saves each agent's profile on the new account, restarts the agent after its current turn and waits until it runs " +
			"on the new profile before it goes on to the next. At the first failure the agent gets its previous profile back and the " +
			"rollout pauses: resume, skip the agent, or cancel. Agents without a VM of their own or switched off only get the profile.",
		Example: "  hive rollout create --account agy-work --all --dry-run\n" +
			"  hive rollout create --account agy-work --team infra --exclude infrastructure-ops\n" +
			"  hive rollout status --follow\n" +
			"  hive rollout cancel",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var (
		req      client.AccountRolloutRequest
		async    bool
		confirm  bool
		agentIDs []string
	)
	createCmd := &cobra.Command{
		Use:   "create --account <account> (--all | --team <team> | --agent <agent>...)",
		Short: "Preview or start a rollout",
		Long: "Without --dry-run the rollout starts and its progress is shown until it is done, paused, failed or cancelled; the exit " +
			"status is 0 only when it is done. Ctrl-C stops watching, not the rollout. With --async the rollout ID is printed at once. " +
			"With --json the progress is JSON Lines: one rollout object per line, at each change; the last line is the final state.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			req.Agents = agentIDs
			req.ConfirmAllAgents = confirm
			res, err := c.CreateAccountRollout(cmd.Context(), req)
			if err != nil {
				if errors.Is(err, client.ErrUnprocessable) && strings.Contains(err.Error(), "confirm") {
					return fmt.Errorf("%w\nPreview it with --dry-run; to start it anyway, pass --i-understand-all-agents", err)
				}
				return err
			}
			if jsonOut && (req.DryRun || async) {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			out := cmd.OutOrStdout()
			if req.DryRun {
				printRolloutPreview(out, &res.Preview)
				return nil
			}
			r := res.Rollout
			if async {
				fmt.Fprintf(out, "Started rollout %s: %d agents to %s.\n", r.ID, r.Total, r.Account)
				fmt.Fprintf(out, "Watch it with: hive rollout status %s --follow\n", r.ID)
				return nil
			}
			if !jsonOut {
				fmt.Fprintf(out, "Started rollout %s: %d agents to %s.\n", r.ID, r.Total, r.Account)
			}
			return followRollout(cmd, c, r.ID, jsonOut)
		},
	}
	f := createCmd.Flags()
	f.StringVar(&req.Account, "account", "", "Provider account to switch to (required)")
	f.BoolVar(&req.All, "all", false, "Switch every agent")
	f.StringVar(&req.TeamID, "team", "", "Switch every agent of this team (ID or name)")
	f.StringArrayVar(&agentIDs, "agent", nil, "Switch this agent (ID or name); repeat for more")
	f.StringArrayVar(&req.Exclude, "exclude", nil, "Leave this agent out (ID or name); repeat for more")
	f.StringVar(&req.Model, "model", "", "Model for every agent (default: keep each agent's model when the account offers it, else the account's default model)")
	f.StringVar(&req.Preset, "preset", "", "Explicit preset for every agent (default: auto-match)")
	f.BoolVar(&req.DryRun, "dry-run", false, "Only show what would happen")
	f.BoolVar(&async, "async", false, "Start the rollout and return at once")
	f.BoolVar(&confirm, "i-understand-all-agents", false, "Start although no agent would be left on another account: if that account fails, every agent may stop answering")
	_ = createCmd.MarkFlagRequired("account")
	createCmd.MarkFlagsMutuallyExclusive("all", "team", "agent")
	createCmd.MarkFlagsOneRequired("all", "team", "agent")
	createCmd.MarkFlagsMutuallyExclusive("dry-run", "async")

	var follow bool
	statusCmd := &cobra.Command{
		Use:     "status [id]",
		Aliases: []string{"get"},
		Short:   "Show a rollout: N of M agents switched and each agent's status (default: the active rollout)",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			id := firstArg(args)
			if follow {
				r, err := c.GetAccountRollout(cmd.Context(), id)
				if err != nil {
					return err
				}
				return followRollout(cmd, c, r.ID, jsonOut)
			}
			r, err := c.GetAccountRollout(cmd.Context(), id)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			printRollout(cmd.OutOrStdout(), r)
			return nil
		},
	}
	statusCmd.Flags().BoolVar(&follow, "follow", false, "Show progress until the rollout is done, paused, failed or cancelled")

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List recent rollouts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			list, err := c.ListAccountRollouts(cmd.Context(), 20)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), list)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tSTATE\tACCOUNT\tSWITCHED\tCREATED\tBY")
			for _, r := range list {
				fmt.Fprintf(w, "%s\t%s\t%s\t%d of %d\t%s\t%s\n", r.ID, r.State, r.Account, r.Switched, r.Total, r.CreatedAt.Local().Format(time.DateTime), r.Actor)
			}
			return w.Flush()
		},
	}

	op := func(use, short string, do func(ctx context.Context, c *client.Client, id string) (*client.AccountRollout, error)) *cobra.Command {
		return &cobra.Command{
			Use:   use + " [id]",
			Short: short + " (default: the active rollout)",
			Args:  cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := newClient(cmd, &opts)
				if err != nil {
					return err
				}
				r, err := do(cmd.Context(), c, firstArg(args))
				if err != nil {
					return err
				}
				if jsonOut {
					return writeJSON(cmd.OutOrStdout(), r)
				}
				printRollout(cmd.OutOrStdout(), r)
				return nil
			},
		}
	}
	pauseCmd := op("pause", "Start no further agent; one that is switching finishes", func(ctx context.Context, c *client.Client, id string) (*client.AccountRollout, error) {
		return c.PauseAccountRollout(ctx, id)
	})
	resumeCmd := op("resume", "Continue a paused rollout and try failed agents again", func(ctx context.Context, c *client.Client, id string) (*client.AccountRollout, error) {
		return c.ResumeAccountRollout(ctx, id)
	})
	cancelCmd := op("cancel", "Cancel: switched agents stay switched, the rest are left unchanged", func(ctx context.Context, c *client.Client, id string) (*client.AccountRollout, error) {
		return c.CancelAccountRollout(ctx, id)
	})

	skipCmd := &cobra.Command{
		Use:   "skip <agent> [id]",
		Short: "Leave a waiting or failed agent unchanged (default: in the active rollout); resume to go on",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			r, err := c.SkipAccountRolloutAgent(cmd.Context(), firstArg(args[1:]), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), r)
			}
			printRollout(cmd.OutOrStdout(), r)
			return nil
		},
	}

	cmd.AddCommand(createCmd, statusCmd, listCmd, pauseCmd, resumeCmd, cancelCmd, skipCmd)
	return cmd
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func rolloutStatus(a client.RolloutAgent) string {
	label := rolloutStatusLabel[a.Status]
	if label == "" {
		label = a.Status
	}
	if a.HoldCheck == "unavailable" {
		label += " (hold lookup unavailable)"
	} else if a.HoldCheck != "" {
		label += " (held)"
	}
	if a.Status == "pending" && a.PendingSince != nil {
		label += fmt.Sprintf(" (pending for %s)", time.Since(*a.PendingSince).Round(time.Second))
	}
	if a.Reason != "" && (a.Status == "failed" || a.Status == "skipped" || a.Status == "updated" || a.Status == "cancelled") {
		label += ": " + a.Reason
	}
	return label
}

func printRolloutPreview(w io.Writer, p *client.RolloutPreview) {
	fmt.Fprintf(w, "Account %s (%s, runtime %s, harness %s)\n", p.Account, p.AccountKind, p.Runtime, p.Harness)
	if p.DefaultModel != "" {
		fmt.Fprintf(w, "Default model: %s\n", p.DefaultModel)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "AGENT\tTEAM\tFROM\tTO MODEL\tACTION\tNOTE")
	for _, a := range p.Agents {
		from := "-"
		if a.FromAccount != "" {
			from = a.FromAccount + " / " + a.FromModel
		}
		note := a.Reason
		if len(a.Warnings) > 0 {
			note = strings.TrimSpace(note + " " + strings.Join(a.Warnings, " "))
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", a.AgentName, orDash(a.TeamName), from, orDash(a.ToModel), a.Action, note)
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "%d to switch, %d profile only, %d skipped.\n", p.Switch, p.Update, p.Skip)
	for _, warn := range p.Warnings {
		fmt.Fprintf(w, "Warning: %s\n", warn)
	}
	if p.Danger != "" {
		fmt.Fprintf(w, "\nDANGER: %s\n", p.Danger)
		if len(p.FallbackCandidates) > 0 {
			fmt.Fprintf(w, "To keep one as a fallback, add --exclude %s\n", strings.Join(p.FallbackCandidates, " --exclude "))
		}
		fmt.Fprintln(w, "Starting it needs --i-understand-all-agents.")
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printRollout(w io.Writer, r *client.AccountRollout) {
	fmt.Fprintf(w, "Rollout %s to %s: %s, %d of %d agents switched\n", r.ID, r.Account, r.State, r.Switched, r.Total)
	if r.Message != "" {
		fmt.Fprintln(w, r.Message)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, a := range r.Agents {
		fmt.Fprintf(tw, "  %s\t%s\n", a.AgentName, rolloutStatus(a))
	}
	_ = tw.Flush()
}

// followRollout prints each change of an agent's status until the rollout
// stops moving. Ctrl-C only stops watching. With jsonOut it writes JSON Lines
// instead: the whole rollout, one compact object per line, at each change; the
// hints that are not data go to stderr.
func followRollout(cmd *cobra.Command, c *client.Client, id string, jsonOut bool) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	out, hints := cmd.OutOrStdout(), cmd.OutOrStdout()
	if jsonOut {
		hints = cmd.ErrOrStderr()
	}
	enc := json.NewEncoder(out)
	seen := map[string]string{}
	last := ""
	for {
		r, err := c.GetAccountRollout(ctx, id)
		if ctx.Err() != nil {
			return detached(hints, id)
		}
		if err != nil {
			return err
		}
		final := r.Final() || r.State == "paused"
		if jsonOut {
			key := r.State + "|" + r.Message
			for _, a := range r.Agents {
				key += "|" + a.AgentID + "=" + a.Status + ":" + a.Reason
			}
			if key != last {
				last = key
				if err := enc.Encode(r); err != nil {
					return err
				}
			}
		} else {
			for _, a := range r.Agents {
				if a.Status == "waiting" || seen[a.AgentID] == a.Status+a.Reason {
					continue
				}
				seen[a.AgentID] = a.Status + a.Reason
				fmt.Fprintf(out, "%d/%d %s: %s\n", r.Switched, r.Total, a.AgentName, rolloutStatus(a))
			}
			if final {
				fmt.Fprintf(out, "Rollout %s %s: %d of %d agents switched.\n", r.ID, r.State, r.Switched, r.Total)
				if r.Message != "" {
					fmt.Fprintln(out, r.Message)
				}
			}
		}
		if final {
			if r.State == "done" {
				return nil
			}
			if r.State == "paused" {
				fmt.Fprintf(hints, "Go on with: hive rollout resume %s | hive rollout skip <agent> %s | hive rollout cancel %s\n", r.ID, r.ID, r.ID)
			}
			return fmt.Errorf("rollout %s is %s", r.ID, r.State)
		}
		select {
		case <-ctx.Done():
			return detached(hints, id)
		case <-time.After(rolloutPoll):
		}
	}
}

func detached(w io.Writer, id string) error {
	fmt.Fprintf(w, "\nStopped watching; rollout %s goes on.\n", id)
	fmt.Fprintf(w, "Watch it: hive rollout status %s --follow\nCancel it: hive rollout cancel %s\n", id, id)
	return fmt.Errorf("detached from rollout %s", id)
}
