// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/cliclient"
)

// pauseModes are the values of --mode.
var pauseModes = map[string]hivev1.AgentPauseMode{
	"after-turn": hivev1.AgentPauseMode_AGENT_PAUSE_MODE_AFTER_TURN,
	"immediate":  hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE,
}

func pauseModeName(m hivev1.AgentPauseMode) string {
	for name, mode := range pauseModes {
		if mode == m {
			return name
		}
	}
	return m.String()
}

// pauseTarget has the flags that pause and resume share.
type pauseTarget struct {
	all           bool
	teams, agents []string
	reason        string
	expected      uint64
}

func (t *pauseTarget) bind(cmd *cobra.Command) {
	f := cmd.Flags()
	f.BoolVar(&t.all, "all", false, "The whole Fort")
	f.StringArrayVar(&t.teams, "team", nil, "Team ID; repeat for more")
	f.StringArrayVar(&t.agents, "agent", nil, "Agent ID; repeat for more")
	f.StringVar(&t.reason, "reason", "", "Why, for people")
	f.Uint64Var(&t.expected, "expected-revision", 0, "Refuse the change unless this is the current revision (see pause-status)")
	cmd.MarkFlagsOneRequired("all", "team", "agent")
	cmd.MarkFlagsMutuallyExclusive("all", "team")
	cmd.MarkFlagsMutuallyExclusive("all", "agent")
}

// expectedRevision is nil without the flag: 0 is a revision too.
func (t *pauseTarget) expectedRevision(cmd *cobra.Command) *uint64 {
	if !cmd.Flags().Changed("expected-revision") {
		return nil
	}
	return &t.expected
}

func newFleetCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "fleet",
		Short: "Pause, stop and resume agents: all, by team or one by one",
		Long: "The pauses of the Fort, of teams and of agents are independent: an agent is paused while any of the three is,\n" +
			"and a resume clears only the pauses it names. A pause stays until it is resumed.",
		Example: "  hive fleet pause-status\n" +
			"  hive fleet pause --team tm_1 --mode after-turn --reason \"Maintenance\"\n" +
			"  hive fleet pause --all --mode immediate --reason \"Emergency stop\"\n" +
			"  hive fleet resume --all",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	show := func(cmd *cobra.Command, s *hivev1.FleetPauseSnapshot) error {
		if !jsonOut {
			printFleetPause(cmd.OutOrStdout(), s)
			return nil
		}
		raw, err := wire.Marshal(s)
		if err != nil {
			return err
		}
		return writeJSON(cmd.OutOrStdout(), json.RawMessage(raw))
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "pause-status",
		Short: "Show the active pauses",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			s, err := c.GetFleetPause(cmd.Context())
			if err != nil {
				return err
			}
			return show(cmd, s)
		},
	})

	var pause pauseTarget
	var mode string
	pauseCmd := &cobra.Command{
		Use:   "pause (--all | --team <id>... | --agent <id>...) --mode after-turn|immediate",
		Short: "Pause agents, or stop them at once",
		Long: "With --mode after-turn the running turns finish and no new ones start. --mode immediate is an emergency stop:\n" +
			"it cancels the running turns and kills their tools. --team and --agent may be combined.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, ok := pauseModes[mode]
			if !ok {
				return fmt.Errorf("--mode must be after-turn or immediate, not %q", mode)
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			s, err := c.PauseFleet(cmd.Context(), &hivev1.PauseAgentsRequest{
				Mode: m, Reason: pause.reason, ExpectedRevision: pause.expectedRevision(cmd),
				All: pause.all, TeamIds: pause.teams, AgentIds: pause.agents,
			})
			if err != nil {
				return err
			}
			return show(cmd, s)
		},
	}
	pause.bind(pauseCmd)
	pauseCmd.Flags().StringVar(&mode, "mode", "", "after-turn or immediate (required)")
	_ = pauseCmd.MarkFlagRequired("mode")

	var resume pauseTarget
	resumeCmd := &cobra.Command{
		Use:   "resume (--all | --team <id>... | --agent <id>...)",
		Short: "Clear the pauses of the Fort, teams or agents",
		Long:  "--all clears only the pause of the whole Fort: teams and agents that were paused on their own stay paused.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			s, err := c.ResumeFleet(cmd.Context(), &hivev1.ResumeAgentsRequest{
				Reason: resume.reason, ExpectedRevision: resume.expectedRevision(cmd),
				All: resume.all, TeamIds: resume.teams, AgentIds: resume.agents,
			})
			if err != nil {
				return err
			}
			return show(cmd, s)
		},
	}
	resume.bind(resumeCmd)
	cmd.AddCommand(pauseCmd, resumeCmd)
	return cmd
}

func printFleetPause(w io.Writer, s *hivev1.FleetPauseSnapshot) {
	line := func(scope string, p *hivev1.AgentPauseState) {
		if !p.GetPaused() {
			fmt.Fprintf(w, "%s\trunning\n", scope)
			return
		}
		fmt.Fprintf(w, "%s\tpaused\tmode=%s", scope, pauseModeName(p.GetMode()))
		if p.GetPausedAt() != nil {
			fmt.Fprintf(w, "\tsince=%s", p.GetPausedAt().AsTime().Format(time.RFC3339))
		}
		if p.GetUpdatedBy() != "" {
			fmt.Fprintf(w, "\tby=%s", p.GetUpdatedBy())
		}
		if p.GetReason() != "" {
			fmt.Fprintf(w, "\treason=%q", p.GetReason())
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "revision\t%d\n", s.GetRevision())
	line("fort", s.GetFort())
	for _, t := range s.GetTeams() {
		line("team "+t.GetTargetId(), t.GetState())
	}
	for _, a := range s.GetAgents() {
		line("agent "+a.GetTargetId(), a.GetState())
	}
}
