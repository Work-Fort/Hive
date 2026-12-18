// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

func parseSettingsFlag(raw string) (map[string]any, error) {
	if raw == "" {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("settings must be a JSON object: %w", err)
	}
	return m, nil
}

func printEffective(w io.Writer, e *client.EffectiveProfile) {
	if e == nil {
		fmt.Fprintln(w, "effective: (none)")
		return
	}
	settings, _ := json.Marshal(e.Settings)
	fmt.Fprintf(w, "effective: account=%s kind=%s runtime=%s harness=%s provider=%s model=%s preset=%s revision=%d restart_requested=%d settings=%s\n",
		e.Account, e.AccountKind, e.Runtime, e.Harness, e.Provider, e.Model, e.Preset,
		e.ProfileRevision, e.RestartRequestedRevision, settings)
}

func printSpec(w io.Writer, label string, s *client.ProfileSpec) {
	if s == nil {
		return
	}
	settings, _ := json.Marshal(s.Settings)
	fmt.Fprintf(w, "%s: account=%s model=%s preset=%s settings=%s updated_by=%s\n",
		label, s.Account, s.Model, s.Preset, settings, s.UpdatedBy)
}

// newCatalogCmd manages provider accounts, curated presets and discovered models.
func newCatalogCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Manage provider accounts, curated model presets, discovered models and credential refs",
		Long: "Provider accounts are keyless: --credential-ref is the bare name of a secret the\n" +
			"runtime resolves locally; Hive never stores raw keys. Creating or editing accounts\n" +
			"and presets requires agent:manage.",
		Example: "  hive catalog accounts create claude-work --kind claude-acp --credential-ref claude-work\n" +
			"  hive catalog accounts create local --kind openai-compatible --base-url http://127.0.0.1:8000/v1\n" +
			"  hive catalog accounts create chatgpt --kind openai-chatgpt --credential-ref chatgpt\n" +
			"  hive catalog accounts create copilot --kind github-copilot --credential-ref copilot-token\n" +
			"  hive catalog presets create kimi --provider openai-compatible --model '*kimi*' --settings '{\"echo_reasoning_content\":true}'\n" +
			"  hive catalog models add local moonshot/kimi-k3 deepseek-v4\n" +
			"  hive catalog credentials sync --source secret gemini-api-key",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	accounts := &cobra.Command{Use: "accounts", Aliases: []string{"account"}, Short: "Manage provider accounts"}
	accounts.AddCommand(&cobra.Command{
		Use: "list", Short: "List provider accounts", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			all, err := c.ListProviderAccounts(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), all)
			}
			for _, a := range all {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\tkind=%s\truntime=%s harness=%s provider=%s\tcredential_ref=%s base_url=%s\n",
					a.Name, a.Kind, a.Runtime, a.Harness, a.Provider, a.CredentialRef, a.BaseURL)
			}
			return nil
		},
	})
	var acctReq client.CreateProviderAccountRequest
	createAcct := &cobra.Command{
		Use: "create <name>", Short: "Create a provider account (agent:manage)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			acctReq.Name = args[0]
			a, err := c.CreateProviderAccount(cmd.Context(), acctReq)
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), a)
		},
	}
	createAcct.Flags().StringVar(&acctReq.Kind, "kind", "", "Account kind (claude-acp, agy-acp, github-copilot, anthropic-api, google-api, openai-compatible, openai-chatgpt, or custom)")
	createAcct.Flags().StringVar(&acctReq.BaseURL, "base-url", "", "http(s) base URL")
	createAcct.Flags().StringVar(&acctReq.CredentialRef, "credential-ref", "", "Bare credential name (never a raw key)")
	createAcct.Flags().StringVar(&acctReq.Runtime, "runtime", "", "Runtime override (custom kinds)")
	createAcct.Flags().StringVar(&acctReq.Harness, "harness", "", "Harness override (custom kinds)")
	createAcct.Flags().StringVar(&acctReq.Provider, "provider", "", "Provider override (custom kinds)")
	createAcct.Flags().StringVar(&acctReq.Description, "description", "", "Description")
	_ = createAcct.MarkFlagRequired("kind")

	var upd struct{ kind, baseURL, credRef, description string }
	updateAcct := &cobra.Command{
		Use: "update <name>", Short: "Update a provider account (agent:manage)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			var req client.UpdateProviderAccountRequest
			if cmd.Flags().Changed("kind") {
				req.Kind = &upd.kind
			}
			if cmd.Flags().Changed("base-url") {
				req.BaseURL = &upd.baseURL
			}
			if cmd.Flags().Changed("credential-ref") {
				req.CredentialRef = &upd.credRef
			}
			if cmd.Flags().Changed("description") {
				req.Description = &upd.description
			}
			a, err := c.UpdateProviderAccount(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), a)
		},
	}
	updateAcct.Flags().StringVar(&upd.kind, "kind", "", "Account kind")
	updateAcct.Flags().StringVar(&upd.baseURL, "base-url", "", "http(s) base URL (empty clears)")
	updateAcct.Flags().StringVar(&upd.credRef, "credential-ref", "", "Bare credential name (empty clears)")
	updateAcct.Flags().StringVar(&upd.description, "description", "", "Description")
	accounts.AddCommand(createAcct, updateAcct, &cobra.Command{
		Use: "delete <name>", Short: "Delete a provider account (agent:manage)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			return c.DeleteProviderAccount(cmd.Context(), args[0])
		},
	})

	presets := &cobra.Command{Use: "presets", Aliases: []string{"preset"}, Short: "Manage curated model presets"}
	presets.AddCommand(&cobra.Command{
		Use: "list", Short: "List curated presets", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			all, err := c.ListModelPresets(cmd.Context())
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), all)
			}
			for _, p := range all {
				settings, _ := json.Marshal(p.Settings)
				fmt.Fprintf(cmd.OutOrStdout(), "%s\tpriority=%d\tprovider=%q model=%q\t%s\n",
					p.Name, p.Priority, p.ProviderPattern, p.ModelPattern, settings)
			}
			return nil
		},
	})
	var presetReq client.CreateModelPresetRequest
	var presetSettings string
	var presetPriority int
	createPreset := &cobra.Command{
		Use: "create <name>", Short: "Create a curated preset (agent:manage)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			presetReq.Name = args[0]
			if presetReq.Settings, err = parseSettingsFlag(presetSettings); err != nil {
				return err
			}
			if cmd.Flags().Changed("priority") {
				presetReq.Priority = &presetPriority
			}
			p, err := c.CreateModelPreset(cmd.Context(), presetReq)
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), p)
		},
	}
	createPreset.Flags().StringVar(&presetReq.ProviderPattern, "provider", "", "Provider glob(s)")
	createPreset.Flags().StringVar(&presetReq.ModelPattern, "model", "", "Model glob(s)")
	createPreset.Flags().IntVar(&presetPriority, "priority", 100, "Match priority (lower wins)")
	createPreset.Flags().StringVar(&presetSettings, "settings", "", "Settings JSON object")
	createPreset.Flags().StringVar(&presetReq.Description, "description", "", "Description")
	presets.AddCommand(createPreset, &cobra.Command{
		Use: "delete <name>", Short: "Delete a curated preset (agent:manage)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			return c.DeleteModelPreset(cmd.Context(), args[0])
		},
	})

	models := &cobra.Command{Use: "models", Short: "List or add discovered models for an account"}
	printModels := func(w io.Writer, m *client.CatalogModels) error {
		if jsonOut {
			return writeJSON(w, m)
		}
		for _, d := range m.Models {
			settings, _ := json.Marshal(d.Settings)
			fmt.Fprintf(w, "%s\tpreset=%s\t%s\tfeatures=%s\n", d.ID, d.Preset, settings, strings.Join(d.Features, ","))
		}
		return nil
	}
	var modelIn client.DiscoveredModelInput
	var modelSettings string
	addModels := &cobra.Command{
		Use: "add <account> <model-id>...", Short: "Add discovered model IDs (additive)", Args: cobra.MinimumNArgs(2),
		Long: "Add discovered model IDs. Models are never removed, but the metadata of an ID that is\n" +
			"already known is replaced: flags left out reset it. Flags apply to every listed ID.",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if modelIn.DefaultSettings, err = parseSettingsFlag(modelSettings); err != nil {
				return err
			}
			in := make([]client.DiscoveredModelInput, 0, len(args)-1)
			for _, id := range args[1:] {
				m := modelIn
				m.ID = id
				in = append(in, m)
			}
			m, err := c.PutCatalogModels(cmd.Context(), args[0], in)
			if err != nil {
				return err
			}
			return printModels(cmd.OutOrStdout(), m)
		},
	}
	addModels.Flags().Int64Var(&modelIn.ContextWindow, "context-window", 0, "Context window in tokens")
	addModels.Flags().StringVar(&modelSettings, "default-settings", "", "Default settings JSON object")
	addModels.Flags().StringSliceVar(&modelIn.Features, "features", nil, "Capability slugs (comma-separated)")
	models.AddCommand(addModels, &cobra.Command{
		Use: "list <account>", Short: "List discovered models", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			m, err := c.ListCatalogModels(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return printModels(cmd.OutOrStdout(), m)
		},
	})

	credentials := &cobra.Command{
		Use: "credentials", Aliases: []string{"credential"},
		Short: "List or sync the keyless inventory of credential refs (agent:manage)",
	}
	printCredentials := func(w io.Writer, refs []client.CredentialRef) {
		for _, r := range refs {
			fmt.Fprintf(w, "%s\t%s\tlast_seen_at=%s\n", r.Source, r.Ref, r.LastSeenAt.Format(time.RFC3339))
		}
	}
	var listSource string
	listCreds := &cobra.Command{
		Use: "list", Short: "List available credential refs", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			refs, err := c.ListCredentials(cmd.Context(), listSource)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), refs)
			}
			printCredentials(cmd.OutOrStdout(), refs)
			return nil
		},
	}
	listCreds.Flags().StringVar(&listSource, "source", "", "Only this source: secret or auth_share (default: all)")

	var syncSource string
	var refsStdin bool
	syncCreds := &cobra.Command{
		Use: "sync --source secret|auth_share [<ref>...]", Short: "Replace every credential ref of a source",
		Long: "Replaces the whole inventory of --source with the given refs; without refs the source\n" +
			"is cleared. Refs are bare names (the file name under /run/secrets or the directory name\n" +
			"under /run/workfort-auth), never secret values.",
		Example: "  hive catalog credentials sync --source secret gemini-api-key openai-api-key\n" +
			"  ls /run/workfort-auth | hive catalog credentials sync --source auth_share --refs-stdin",
		RunE: func(cmd *cobra.Command, refs []string) error {
			if refsStdin {
				if len(refs) > 0 {
					return errors.New("pass refs as arguments or with --refs-stdin, not both")
				}
				data, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return fmt.Errorf("read refs from stdin: %w", err)
				}
				refs = strings.Fields(string(data))
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			inv, err := c.ReplaceCredentials(cmd.Context(), syncSource, refs)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), inv)
			}
			printCredentials(cmd.OutOrStdout(), inv.Credentials)
			return nil
		},
	}
	syncCreds.Flags().StringVar(&syncSource, "source", "", "Source to replace: secret or auth_share")
	syncCreds.Flags().BoolVar(&refsStdin, "refs-stdin", false, "Read whitespace-separated refs from stdin (empty input clears the source)")
	_ = syncCreds.MarkFlagRequired("source")
	credentials.AddCommand(listCreds, syncCreds)

	cmd.AddCommand(accounts, presets, models, credentials)
	return cmd
}

// newProfileCmd manages agent and team worker profiles.
func newProfileCmd() *cobra.Command {
	var opts cliclient.Options
	var jsonOut bool
	cmd := &cobra.Command{
		Use:     "profile",
		Aliases: []string{"profiles"},
		Short:   "View and set agent/team worker profiles",
		Long: "An agent's profile selects a provider account, model and settings. The profile of a\n" +
			"<project>-dev agent is that project's default worker profile. Team Leads with\n" +
			"agent:configure may set profiles of agents whose lead is the caller; team defaults\n" +
			"require agent:manage. --apply-now requests a runtime restart.",
		Example: "  hive profile get hive-dev\n" +
			"  hive profile set hive-dev --account claude-work --model claude-opus-5-5 --settings '{\"temperature\":0.7}' --apply-now\n" +
			"  hive profile clear hive-dev\n" +
			"  hive profile team-set <team-id> --account claude-work --model claude-sonnet-5-5\n" +
			"  hive profile card hive-dev",
	}
	bindClientFlags(cmd, &opts, &jsonOut)

	printAgent := func(w io.Writer, p *client.AgentProfile) error {
		if jsonOut {
			return writeJSON(w, p)
		}
		fmt.Fprintf(w, "agent: %s (team %s)\n", p.AgentID, p.TeamID)
		printSpec(w, "profile", p.Profile)
		printSpec(w, "team_default", p.TeamDefault)
		printEffective(w, p.Effective)
		return nil
	}

	var req client.SetProfileRequest
	var settings string
	bindSet := func(c *cobra.Command) {
		c.Flags().StringVar(&req.Account, "account", "", "Provider account name")
		c.Flags().StringVar(&req.Model, "model", "", "Model ID (free text)")
		c.Flags().StringVar(&req.Preset, "preset", "", "Explicit preset (default: auto-match)")
		c.Flags().StringVar(&settings, "settings", "", "Settings JSON object (context_window, temperature, top_p, echo_reasoning_content, reasoning_effort, extra_body, ...)")
		c.Flags().BoolVar(&req.ApplyImmediately, "apply-now", false, "Request an immediate runtime restart")
	}
	var applyNow bool

	getCmd := &cobra.Command{
		Use: "get <agent-id>", Short: "Show an agent's profile and effective profile", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			p, err := c.GetAgentProfile(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return printAgent(cmd.OutOrStdout(), p)
		},
	}
	setCmd := &cobra.Command{
		Use: "set <agent-id>", Short: "Replace an agent's profile", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if req.Settings, err = parseSettingsFlag(settings); err != nil {
				return err
			}
			p, err := c.SetAgentProfile(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return printAgent(cmd.OutOrStdout(), p)
		},
	}
	bindSet(setCmd)
	clearCmd := &cobra.Command{
		Use: "clear <agent-id>", Short: "Remove an agent's own profile (team default applies)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			p, err := c.DeleteAgentProfile(cmd.Context(), args[0], applyNow)
			if err != nil {
				return err
			}
			return printAgent(cmd.OutOrStdout(), p)
		},
	}
	clearCmd.Flags().BoolVar(&applyNow, "apply-now", false, "Request an immediate runtime restart")

	teamGet := &cobra.Command{
		Use: "team-get <team-id>", Short: "Show a team's default profile", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			p, err := c.GetTeamProfile(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), p)
			}
			printSpec(cmd.OutOrStdout(), "team_default", p.Profile)
			return nil
		},
	}
	teamSet := &cobra.Command{
		Use: "team-set <team-id>", Short: "Replace a team's default profile (agent:manage)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if req.Settings, err = parseSettingsFlag(settings); err != nil {
				return err
			}
			p, err := c.SetTeamProfile(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), p)
		},
	}
	bindSet(teamSet)
	cardCmd := &cobra.Command{
		Use: "card <agent-id-or-name>", Short: "Show an agent's public card", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			card, err := c.GetAgentCard(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), card)
		},
	}
	cmd.AddCommand(getCmd, setCmd, clearCmd, teamGet, teamSet, cardCmd)
	return cmd
}
