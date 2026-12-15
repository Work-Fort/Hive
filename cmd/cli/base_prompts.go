// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func printBasePromptLine(w io.Writer, b *client.BasePrompt) {
	state := "enabled"
	if !b.Enabled {
		state = "disabled"
	}
	team := ""
	if b.TeamID != "" {
		team = " team=" + b.TeamID
	}
	fmt.Fprintf(w, "%s\t%s\tpriority=%d\t%s\tprovider=%q runtime=%q model=%q%s\n",
		b.ID, b.Name, b.Priority, state, b.ProviderPattern, b.RuntimePattern, b.ModelPattern, team)
}

func newBasePromptsCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool

	cmd := &cobra.Command{
		Use:     "base-prompts",
		Aliases: []string{"base-prompt"},
		Short:   "Manage provider/runtime/model-matched base prompt profiles",
		Long: "Base prompts are guardrail profiles prepended to every matching agent's\n" +
			"provisioning (free or claimed). With --team they apply only to members of that\n" +
			"team and always come after the system-level ones. Patterns are case-insensitive globs; separate\n" +
			"alternatives with '|'; an empty pattern matches everything. Provider is inferred\n" +
			"from the agent model (anthropic, google, openai).",
		Example: "  hive base-prompts list\n" +
			"  hive base-prompts create opus-workers --model 'claude-opus-*' --priority 50 --content-file ./opus.md\n" +
			"  hive base-prompts update bp_team_lead_neon --runtime 'agy|antigravity*'\n" +
			"  hive base-prompts update bp_team_lead_neon --disable\n" +
			"  hive base-prompts create eng-rules --team tm_abc123 --content-file ./rules.md",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	var listTeam string
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List base prompt profiles",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			var all []client.BasePrompt
			if cmd.Flags().Changed("team") {
				if listTeam == "" {
					return fmt.Errorf("--team must not be empty")
				}
				teamID, err := resolveTeam(cmd.Context(), c, listTeam)
				if err != nil {
					return err
				}
				all, err = c.ListTeamBasePrompts(cmd.Context(), teamID)
				if err != nil {
					return err
				}
			} else if all, err = c.ListBasePrompts(cmd.Context()); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), all)
			}
			for i := range all {
				printBasePromptLine(cmd.OutOrStdout(), &all[i])
			}
			return nil
		},
	}

	listCmd.Flags().StringVar(&listTeam, "team", "", "Only profiles of this team (\"me\" = your own team)")

	getCmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Show a base prompt profile including content",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			b, err := c.GetBasePrompt(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), b)
			}
			printBasePromptLine(cmd.OutOrStdout(), b)
			fmt.Fprintf(cmd.OutOrStdout(), "\n%s\n", b.Content)
			return nil
		},
	}

	var (
		provider, runtime, model, content, contentFile, team string
		priority                                             int
		disabled                                             bool
	)
	createCmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a base prompt profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text, ok, err := readTextInput(content, contentFile,
				cmd.Flags().Changed("content"), cmd.Flags().Changed("content-file"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("--content or --content-file is required")
			}
			req := client.CreateBasePromptRequest{
				Name: args[0], ProviderPattern: provider, RuntimePattern: runtime, ModelPattern: model,
				Content: text,
			}
			if cmd.Flags().Changed("priority") {
				req.Priority = &priority
			}
			if disabled {
				f := false
				req.Enabled = &f
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("team") {
				if team == "" {
					return fmt.Errorf("--team must not be empty")
				}
				if req.TeamID, err = resolveTeam(cmd.Context(), c, team); err != nil {
					return err
				}
			}
			b, err := c.CreateBasePrompt(cmd.Context(), req)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), b)
			}
			printBasePromptLine(cmd.OutOrStdout(), b)
			return nil
		},
	}
	createCmd.Flags().StringVar(&team, "team", "", "Limit the profile to members of this team (\"me\" = your own team)")
	createCmd.Flags().StringVar(&provider, "provider", "", "Provider glob(s), e.g. anthropic|google")
	createCmd.Flags().StringVar(&runtime, "runtime", "", "Runtime glob(s), e.g. agy|antigravity*")
	createCmd.Flags().StringVar(&model, "model", "", "Model glob(s), e.g. claude-opus-*")
	createCmd.Flags().IntVar(&priority, "priority", 100, "Ordering priority (lower first)")
	createCmd.Flags().BoolVar(&disabled, "disabled", false, "Create the profile disabled")
	createCmd.Flags().StringVar(&content, "content", "", "Markdown content")
	createCmd.Flags().StringVar(&contentFile, "content-file", "", "Read Markdown content from file path (or - for stdin)")

	var (
		uName, uProvider, uRuntime, uModel, uContent, uContentFile, uTeam string
		uPriority                                                         int
		uEnable, uDisable                                                 bool
	)
	updateCmd := &cobra.Command{
		Use:   "update <id>",
		Short: "Update a base prompt profile (only flags given are changed)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if uEnable && uDisable {
				return fmt.Errorf("specify --enable or --disable, not both")
			}
			var req client.UpdateBasePromptRequest
			f := cmd.Flags()
			if f.Changed("name") {
				req.Name = &uName
			}
			if f.Changed("provider") {
				req.ProviderPattern = &uProvider
			}
			if f.Changed("runtime") {
				req.RuntimePattern = &uRuntime
			}
			if f.Changed("model") {
				req.ModelPattern = &uModel
			}
			if f.Changed("priority") {
				req.Priority = &uPriority
			}
			if uEnable || uDisable {
				v := uEnable
				req.Enabled = &v
			}
			text, ok, err := readTextInput(uContent, uContentFile,
				f.Changed("content"), f.Changed("content-file"), cmd.InOrStdin())
			if err != nil {
				return err
			}
			if ok {
				req.Content = &text
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if f.Changed("team") {
				teamID, err := resolveTeam(cmd.Context(), c, uTeam)
				if err != nil {
					return err
				}
				req.TeamID = &teamID
			}
			b, err := c.UpdateBasePrompt(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), b)
			}
			printBasePromptLine(cmd.OutOrStdout(), b)
			return nil
		},
	}
	updateCmd.Flags().StringVar(&uTeam, "team", "", "Move the profile to this team (\"me\" = your own team); pass '' to make it system-level")
	updateCmd.Flags().StringVar(&uName, "name", "", "New profile name")
	updateCmd.Flags().StringVar(&uProvider, "provider", "", "Provider glob(s); pass '' to match all")
	updateCmd.Flags().StringVar(&uRuntime, "runtime", "", "Runtime glob(s); pass '' to match all")
	updateCmd.Flags().StringVar(&uModel, "model", "", "Model glob(s); pass '' to match all")
	updateCmd.Flags().IntVar(&uPriority, "priority", 0, "Ordering priority (lower first)")
	updateCmd.Flags().BoolVar(&uEnable, "enable", false, "Enable the profile")
	updateCmd.Flags().BoolVar(&uDisable, "disable", false, "Disable the profile")
	updateCmd.Flags().StringVar(&uContent, "content", "", "New Markdown content")
	updateCmd.Flags().StringVar(&uContentFile, "content-file", "", "Read new content from file path (or - for stdin)")

	deleteCmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a base prompt profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if err := c.DeleteBasePrompt(cmd.Context(), args[0]); err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"id": args[0], "status": "deleted"})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted base prompt %s\n", args[0])
			return nil
		},
	}

	cmd.AddCommand(listCmd, getCmd, createCmd, updateCmd, deleteCmd)
	return cmd
}
