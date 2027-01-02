// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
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
	if r := s.RoutingPolicy; r.CanonicalModel != "" || r.Strategy != "" || r.AvoidColdStart != nil ||
		len(r.AllowedAccounts) > 0 || len(r.DeniedAccounts) > 0 || r.AllowOverflow != nil || r.AutoSwitch != nil {
		routing, _ := json.Marshal(r)
		fmt.Fprintf(w, "%s routing: %s\n", label, routing)
	}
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
				fmt.Fprintf(cmd.OutOrStdout(), "%s\tkind=%s\truntime=%s harness=%s provider=%s\tcredential_ref=%s base_url=%s\ttier=%s routable=%t allot=%s/%s\n",
					a.Name, a.Kind, a.Runtime, a.Harness, a.Provider, a.CredentialRef, a.BaseURL,
					a.Tier, a.Routable, a.AllotProvider, a.AllotAccount)
			}
			return nil
		},
	})
	var acctReq client.CreateProviderAccountRequest
	var acctRoutable bool
	createAcct := &cobra.Command{
		Use: "create <name>", Short: "Create a provider account (agent:manage)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			acctReq.Name = args[0]
			if cmd.Flags().Changed("routable") {
				acctReq.Routable = &acctRoutable
			}
			a, err := c.CreateProviderAccount(cmd.Context(), acctReq)
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), a)
		},
	}
	createAcct.Flags().StringVar(&acctReq.Kind, "kind", "", "Account kind (claude-acp, agy-acp, github-copilot, grok-acp, anthropic-api, google-api, xai-api, openai-compatible, openai-chatgpt, or custom)")
	createAcct.Flags().StringVar(&acctReq.BaseURL, "base-url", "", "http(s) base URL")
	createAcct.Flags().StringVar(&acctReq.CredentialRef, "credential-ref", "", "Bare credential name, never a raw key (openai-chatgpt default: the account name)")
	createAcct.Flags().StringVar(&acctReq.Runtime, "runtime", "", "Runtime override (custom kinds)")
	createAcct.Flags().StringVar(&acctReq.Harness, "harness", "", "Harness override (custom kinds)")
	createAcct.Flags().StringVar(&acctReq.Provider, "provider", "", "Provider override (custom kinds)")
	createAcct.Flags().StringVar(&acctReq.Description, "description", "", "Description")
	createAcct.Flags().StringVar(&acctReq.Tier, "tier", "", "Routing tier: subscription (default) or overflow (alias: api)")
	createAcct.Flags().BoolVar(&acctRoutable, "routable", true, "Candidate in dynamic multi-account routing")
	createAcct.Flags().StringVar(&acctReq.AllotProvider, "allot-provider", "", "Allot provider slug (default derived from the kind)")
	createAcct.Flags().StringVar(&acctReq.AllotAccount, "allot-account", "", "Allot fleet account slug (default: the account name)")
	createAcct.Flags().StringVar(&acctReq.Keeper, "keeper", "", "Sign-in keeper principal (openai-chatgpt, anthropic-api, google-api, xai-api, openai-compatible, claude-acp, agy-acp, github-copilot, grok-acp; default for openai-chatgpt only: the daemon's --default-keeper; never defaulted for the others, see --default-login-keeper)")
	_ = createAcct.MarkFlagRequired("kind")

	var upd struct {
		kind, baseURL, credRef, description, tier, allotProvider, allotAccount, keeper string
		routable                                                                       bool
	}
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
			if cmd.Flags().Changed("tier") {
				req.Tier = &upd.tier
			}
			if cmd.Flags().Changed("routable") {
				req.Routable = &upd.routable
			}
			if cmd.Flags().Changed("allot-provider") {
				req.AllotProvider = &upd.allotProvider
			}
			if cmd.Flags().Changed("allot-account") {
				req.AllotAccount = &upd.allotAccount
			}
			if cmd.Flags().Changed("keeper") {
				req.Keeper = &upd.keeper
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
	updateAcct.Flags().StringVar(&upd.tier, "tier", "", "Routing tier: subscription or overflow (alias: api)")
	updateAcct.Flags().BoolVar(&upd.routable, "routable", true, "Candidate in dynamic multi-account routing (--routable=false excludes it)")
	updateAcct.Flags().StringVar(&upd.allotProvider, "allot-provider", "", "Allot provider slug (empty restores the kind default)")
	updateAcct.Flags().StringVar(&upd.allotAccount, "allot-account", "", "Allot fleet account slug (empty restores the account name)")
	updateAcct.Flags().StringVar(&upd.keeper, "keeper", "", "Sign-in keeper principal (openai-chatgpt, anthropic-api, google-api, xai-api, openai-compatible, claude-acp, agy-acp, github-copilot, grok-acp; empty clears; deletes the sign-in)")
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
				name := p.Name
				if p.Hidden {
					name += "\t[hidden]"
				}
				if p.Tier != "" {
					name += "\ttier=" + p.Tier
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\tpriority=%d\tprovider=%q model=%q\t%s\n",
					name, p.Priority, p.ProviderPattern, p.ModelPattern, settings)
			}
			return nil
		},
	})
	var presetReq client.CreateModelPresetRequest
	var presetSettings string
	var presetPriority int
	var presetHidden bool
	var presetTier string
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
			presetReq.Hidden = presetHidden
			presetReq.Tier = presetTier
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
	createPreset.Flags().BoolVar(&presetHidden, "hidden", false, "Hide the models this preset matches: not offered, resolved or newly selectable")
	createPreset.Flags().StringVar(&presetTier, "tier", "", "Tier of the models the preset matches: frontier, standard or basic (default: unset, counts as standard)")
	var presetUpdateTier string
	updatePreset := &cobra.Command{
		Use: "update <name>", Short: "Change the tier of a curated preset (agent:manage)", Args: cobra.ExactArgs(1),
		Long: "Sets the tier of the models a preset matches: frontier models get scaffold memory as reference,\n" +
			"standard and basic models get it loaded at start within their memory budget. --tier \"\" clears it.",
		Example: "  hive catalog presets update kimi --tier basic",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("tier") {
				return fmt.Errorf("specify --tier")
			}
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			p, err := c.UpdateModelPreset(cmd.Context(), args[0], client.UpdateModelPresetRequest{Tier: &presetUpdateTier})
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), p)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: tier=%s\n", p.Name, p.Tier)
			return nil
		},
	}
	updatePreset.Flags().StringVar(&presetUpdateTier, "tier", "", "frontier, standard or basic; empty clears it")
	presets.AddCommand(createPreset, updatePreset, &cobra.Command{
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
	printModels := func(w io.Writer, m *client.CatalogModels, all bool) error {
		if jsonOut {
			return writeJSON(w, m)
		}
		for _, d := range m.Models {
			if !all && (d.UnavailableSince != nil || d.Hidden) {
				continue
			}
			settings, _ := json.Marshal(d.Settings)
			id := d.ID
			if d.UnavailableSince != nil {
				id += "\t[unavailable since " + d.UnavailableSince.Format(time.RFC3339) + "]"
			}
			if d.Hidden {
				id += "\t[hidden]"
			}
			fmt.Fprintf(w, "%s\tcanonical=%s group=%s\tpreset=%s tier=%s\t%s\tfeatures=%s\n",
				id, d.CanonicalModel, d.AllotGroup, d.Preset, d.Tier, settings, strings.Join(d.Features, ","))
		}
		return nil
	}
	var modelIn client.DiscoveredModelInput
	var modelSettings string
	var modelComplete bool
	addModels := &cobra.Command{
		Use: "add <account> <model-id>...", Short: "Add discovered model IDs (additive)", Args: cobra.MinimumNArgs(2),
		Long: "Add discovered model IDs. Models are never removed (with --complete the listed IDs are the\n" +
			"account's whole current list and every other model is marked unavailable, not deleted), but the metadata of an ID that is\n" +
			"already known is replaced: flags left out reset it (with --complete, flags left out keep the stored value).\n" +
			"Flags apply to every listed ID.",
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
			m, err := c.ReportCatalogModels(cmd.Context(), args[0], in, modelComplete)
			if err != nil {
				return err
			}
			return printModels(cmd.OutOrStdout(), m, true)
		},
	}
	models.AddCommand(addModels)
	addModels.Flags().BoolVar(&modelComplete, "complete", false, "The listed IDs are the account's whole current list: mark every other model unavailable")
	addModels.Flags().Int64Var(&modelIn.ContextWindow, "context-window", 0, "Context window in tokens")
	addModels.Flags().StringVar(&modelSettings, "default-settings", "", "Default settings JSON object")
	addModels.Flags().StringSliceVar(&modelIn.Features, "features", nil, "Capability slugs (comma-separated)")
	addModels.Flags().StringVar(&modelIn.CanonicalModel, "canonical-model", "", "Canonical (logical) model ID these native IDs serve (kept when omitted)")
	addModels.Flags().StringVar(&modelIn.AllotGroup, "allot-group", "", "Allot quota group, e.g. 3p or gemini (kept when omitted)")
	var listAll bool
	listModels := &cobra.Command{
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
			return printModels(cmd.OutOrStdout(), m, listAll)
		},
	}
	listModels.Flags().BoolVar(&listAll, "all", false, "Also list unavailable and hidden models")
	models.AddCommand(listModels)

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
			"  hive profile card hive-dev\n" +
			"  hive profile set flow-dev --account claude-work --model claude-opus-5-5 --canonical-model claude-opus-5-5 --allowed-accounts claude-work,claude-home\n" +
			"  hive profiles resolve-candidates flow-dev --model claude-opus-5-5",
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
		if !p.RuntimeSwitchable && len(p.ServedRuntimes) > 0 {
			fmt.Fprintf(w, "runtimes: only %s (no VM Hive can replace)\n", strings.Join(p.ServedRuntimes, ", "))
		}
		if p.ReplacementQueued {
			fmt.Fprintln(w, "replacement: queued (new image: an awake agent restarts after its current turn, a sleeping one switches at its next wake)")
		}
		if p.PendingReason != "" {
			fmt.Fprintf(w, "pending: %s\n", p.PendingReason)
		}
		for _, warn := range p.Warnings {
			fmt.Fprintf(w, "warning: %s\n", warn)
		}
		return nil
	}

	var req client.SetProfileRequest
	var settings string
	var avoidColdStart, allowOverflow bool
	bindSet := func(c *cobra.Command) {
		c.Flags().StringVar(&req.Account, "account", "", "Provider account name")
		c.Flags().StringVar(&req.Model, "model", "", "Model ID (free text)")
		c.Flags().StringVar(&req.Preset, "preset", "", "Explicit preset (default: auto-match)")
		c.Flags().StringVar(&settings, "settings", "", "Settings JSON object (context_window, temperature, top_p, echo_reasoning_content, reasoning_effort, extra_body, ...)")
		c.Flags().BoolVar(&req.ApplyImmediately, "apply-now", false, "Request an immediate runtime restart")
		c.Flags().StringVar(&req.CanonicalModel, "canonical-model", "", "Canonical model for dynamic multi-account routing")
		c.Flags().StringVar(&req.Strategy, "strategy", "", "Allot strategy: drain_soonest_reset (default), sequential or balance")
		c.Flags().BoolVar(&avoidColdStart, "avoid-cold-start", false, "Passed to Allot (unset: Allot's default)")
		c.Flags().StringSliceVar(&req.AllowedAccounts, "allowed-accounts", nil, "Ordered allowlist of routable accounts (comma-separated)")
		c.Flags().StringSliceVar(&req.DeniedAccounts, "denied-accounts", nil, "Accounts never routed to (comma-separated)")
		c.Flags().BoolVar(&allowOverflow, "allow-overflow", false, "Admit overflow-tier accounts as candidates")
	}
	var autoSwitch string
	var autoSwitchAccounts []string
	bindAutoSwitch := func(c *cobra.Command) {
		c.Flags().StringArrayVar(&autoSwitchAccounts, "auto-switch-account", nil, "Auto switch: an account Flow may move the agent to, as account or account:model; repeat, best first")
		c.Flags().StringVar(&autoSwitch, "auto-switch", "", "Auto switch (agent profiles): on or off. Omitted: the setting stays")
	}
	// applyAutoSwitch sets req.AutoSwitch from the flags; it reports whether
	// any auto switch flag was given.
	applyAutoSwitch := func(cmd *cobra.Command) (bool, error) {
		if !cmd.Flags().Changed("auto-switch") && !cmd.Flags().Changed("auto-switch-account") {
			return false, nil
		}
		as := &client.AutoSwitch{}
		for _, e := range autoSwitchAccounts {
			acct, model, _ := strings.Cut(e, ":")
			as.Accounts = append(as.Accounts, client.AutoSwitchAccount{Account: acct, Model: model})
		}
		switch autoSwitch {
		case "on":
			as.Enabled = true
		case "off", "":
		default:
			return false, fmt.Errorf("--auto-switch must be on or off")
		}
		if autoSwitch == "" && len(as.Accounts) > 0 {
			as.Enabled = true
		}
		req.AutoSwitch = as
		return true, nil
	}
	// applyRoutingFlags sets the optional booleans only when given.
	applyRoutingFlags := func(cmd *cobra.Command) {
		if cmd.Flags().Changed("avoid-cold-start") {
			req.AvoidColdStart = &avoidColdStart
		}
		if cmd.Flags().Changed("allow-overflow") {
			req.AllowOverflow = &allowOverflow
		}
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
		Use: "set <agent-id>", Short: "Replace an agent's profile, or set only its auto switch", Args: cobra.ExactArgs(1),
		Long: "Replaces the agent's own profile. With only --auto-switch and/or --auto-switch-account the\n" +
			"rest of the profile is kept as it is, and saving it neither restarts the agent nor\n" +
			"changes its profile revision. Auto switch lets Flow move the agent to one of the listed\n" +
			"accounts (best first) when an account resets; it is off by default.",
		Example: "  hive profile set hive-lead --auto-switch-account claude-work:claude-opus-5-5 --auto-switch-account claude-personal\n" +
			"  hive profile set hive-lead --auto-switch off",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			if req.Settings, err = parseSettingsFlag(settings); err != nil {
				return err
			}
			hasAS, err := applyAutoSwitch(cmd)
			if err != nil {
				return err
			}
			if hasAS && !cmd.Flags().Changed("account") && !cmd.Flags().Changed("model") && !cmd.Flags().Changed("preset") &&
				!cmd.Flags().Changed("settings") && !cmd.Flags().Changed("canonical-model") && !cmd.Flags().Changed("strategy") &&
				!cmd.Flags().Changed("avoid-cold-start") && !cmd.Flags().Changed("allowed-accounts") &&
				!cmd.Flags().Changed("denied-accounts") && !cmd.Flags().Changed("allow-overflow") && !cmd.Flags().Changed("apply-now") {
				cur, err := c.GetAgentProfile(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				if cur.Profile == nil {
					return fmt.Errorf("agent %s has no profile of its own; set account and model first", args[0])
				}
				req = autoSwitchOnlyRequest(cur, req.AutoSwitch)
			}
			applyRoutingFlags(cmd)
			p, err := c.SetAgentProfile(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			if err := printAgent(cmd.OutOrStdout(), p); err != nil {
				return err
			}
			if !p.AutoSwitchOffList || jsonOut || !stdinIsTerminal() {
				return nil
			}
			fixed, err := offerOffListFix(cmd.InOrStdin(), cmd.OutOrStdout(), p)
			if err != nil || fixed == nil {
				return err
			}
			p, err = c.SetAgentProfile(cmd.Context(), args[0], autoSwitchOnlyRequest(p, fixed))
			if err != nil {
				return err
			}
			return printAgent(cmd.OutOrStdout(), p)
		},
	}
	bindSet(setCmd)
	bindAutoSwitch(setCmd)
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
			applyRoutingFlags(cmd)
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
	var resolveModel string
	resolveCmd := &cobra.Command{
		Use:   "resolve-candidates <agent-id-or-name>",
		Short: "List the routing candidates of an agent (profile:resolve or agent:manage)",
		Long: "Lists the account/model candidates the agent's work may be dispatched to, filtered by\n" +
			"the routing policy and ordered subscription before overflow, then by allowed_accounts,\n" +
			"then by account name. Without a canonical model the pinned profile is the only candidate.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			res, err := c.ResolveCandidates(cmd.Context(), client.ResolveCandidatesRequest{Agent: args[0], Model: resolveModel})
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			w := cmd.OutOrStdout()
			avoid := "default"
			if res.AvoidColdStart != nil {
				avoid = fmt.Sprint(*res.AvoidColdStart)
			}
			fmt.Fprintf(w, "agent: %s canonical_model=%s strategy=%s avoid_cold_start=%s\n",
				res.AgentID, res.CanonicalModel, res.Strategy, avoid)
			for _, cand := range res.Candidates {
				fmt.Fprintf(w, "%s\ttier=%s\tallot=%s/%s group=%s\tkind=%s runtime=%s harness=%s model=%s\tcredential=%s:%s share=%s\n",
					cand.ID, cand.Tier, cand.Allot.Provider, cand.Allot.Account, cand.Allot.Group,
					cand.Profile.AccountKind, cand.Profile.Runtime, cand.Profile.Harness, cand.Profile.Model,
					cand.CredentialSource, cand.Profile.CredentialRef, cand.CredentialShare)
			}
			return nil
		},
	}
	resolveCmd.Flags().StringVar(&resolveModel, "model", "", "Canonical model override (default: the profile's canonical_model)")
	issuesCmd := &cobra.Command{
		Use:   "issues",
		Short: "List models in use that are no longer offered",
		Long: "Lists every account and model that is no longer offered (gone from the provider's list, or\n" +
			"hidden by an admin) and that an agent's own profile or a team's default profile uses.\n" +
			"Agents that inherit the model are counted on their team.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := newClient(cmd, &opts)
			if err != nil {
				return err
			}
			issues, err := c.ListModelIssues(cmd.Context())
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if jsonOut {
				return writeJSON(w, map[string]any{"issues": issues})
			}
			if len(issues) == 0 {
				fmt.Fprintln(w, "no model in use is out of offer")
				return nil
			}
			for _, is := range issues {
				why := "gone from the provider's list"
				if is.Reason == "hidden" {
					why = "hidden by an admin"
				}
				fmt.Fprintf(w, "%s %s/%s no longer offered (%s) since %s\n", is.ID, is.Account, is.Model, why, is.Since.Format(time.RFC3339))
				for _, t := range is.Teams {
					fmt.Fprintf(w, "  team %s (%s): default model, inherited by %d agents\n", t.Name, t.ID, t.InheritingAgents)
				}
				for _, a := range is.Agents {
					fmt.Fprintf(w, "  agent %s (team %s)\n", a.Name, a.TeamID)
				}
				if is.URL != "" {
					fmt.Fprintf(w, "  %s\n", is.URL)
				}
			}
			return nil
		},
	}
	cmd.AddCommand(getCmd, setCmd, clearCmd, teamGet, teamSet, cardCmd, resolveCmd, issuesCmd)
	return cmd
}

// autoSwitchOnlyRequest keeps the agent's own profile as it is and sets only
// its auto switch (as.Accounts empty: the current list stays).
func autoSwitchOnlyRequest(cur *client.AgentProfile, as *client.AutoSwitch) client.SetProfileRequest {
	req := client.SetProfileRequest{
		Account: cur.Profile.Account, Preset: cur.Profile.Preset, Model: cur.Profile.Model,
		Settings: cur.Profile.Settings, RoutingPolicy: cur.Profile.RoutingPolicy,
	}
	req.AutoSwitch = as
	if len(req.AutoSwitch.Accounts) == 0 && cur.Profile.AutoSwitch != nil {
		req.AutoSwitch.Accounts = cur.Profile.AutoSwitch.Accounts
	}
	return req
}

// stdinIsTerminal reports whether stdin is an interactive terminal.
func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// offerOffListFix asks, after a save that left the agent on an account
// outside its auto switch list, whether to turn auto switch off or add the
// account. It returns the auto switch setting to save, or nil to keep it.
func offerOffListFix(in io.Reader, out io.Writer, p *client.AgentProfile) (*client.AutoSwitch, error) {
	if p.Profile == nil || p.Profile.AutoSwitch == nil || p.Effective == nil {
		return nil, nil
	}
	acct := p.Effective.Account
	fmt.Fprintf(out, "Auto switch: [o] turn it off, [a] add %s to the list, [Enter] keep it as it is? ", acct)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(out)
		return nil, nil
	}
	cur := p.Profile.AutoSwitch
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "o", "off":
		return &client.AutoSwitch{Enabled: false, Accounts: slices.Clone(cur.Accounts)}, nil
	case "a", "add":
		accts := append(slices.Clone(cur.Accounts), client.AutoSwitchAccount{Account: acct})
		return &client.AutoSwitch{Enabled: true, Accounts: accts}, nil
	default:
		return nil, nil
	}
}
