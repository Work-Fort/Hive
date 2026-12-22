// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"path"
	"slices"
	"sort"
	"strings"
	"time"
)

// BasePrompt is a DB-driven guardrail/instruction profile that Hive
// prepends to an agent's provisioning when the agent's provider, runtime
// and model match the profile's patterns. Base prompts are independent of
// role assignment, so they apply to free and claimed agents alike.
//
// Each pattern is a case-insensitive glob (path.Match syntax: `*`, `?`,
// `[...]`). A pattern may list alternatives separated by `|`, for example
// `agy|antigravity*`. An empty pattern matches anything, including an
// empty value.
type BasePrompt struct {
	ID              string
	Name            string
	ProviderPattern string
	RuntimePattern  string
	ModelPattern    string
	// Priority orders matching profiles: lower values are emitted first.
	// Ties are broken by Name so the order is deterministic.
	Priority int
	Enabled  bool
	Content  string
	// TeamID limits the prompt to members of one team; empty = system-level.
	TeamID    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Matches reports whether the profile is enabled and every pattern
// matches the corresponding agent attribute. A runtime also matches the
// patterns written for its alias (see PairedRuntime).
func (b *BasePrompt) Matches(provider, runtime, model string) bool {
	return b.Enabled &&
		MatchPromptPattern(b.ProviderPattern, provider) &&
		MatchAnyPromptPattern(b.RuntimePattern, ExpandRuntimeAliases(runtime)...) &&
		MatchPromptPattern(b.ModelPattern, model)
}

// BasePromptTarget is the set of agent attributes base prompt patterns
// are matched against. Runtimes lists every runtime-like candidate (for
// a profile-managed agent: the profile's harness, runtime and account
// kind plus the agent's legacy runtime); RuntimePattern matches when it
// matches any non-empty candidate. An empty RuntimePattern matches even
// when Runtimes is empty.
type BasePromptTarget struct {
	Provider string
	Runtimes []string
	Model    string
}

// MatchesTarget reports whether the profile is enabled and every pattern
// matches the target. Each runtime candidate also matches the patterns
// written for its alias (see PairedRuntime).
func (b *BasePrompt) MatchesTarget(t BasePromptTarget) bool {
	return b.Enabled &&
		MatchPromptPattern(b.ProviderPattern, t.Provider) &&
		MatchAnyPromptPattern(b.RuntimePattern, ExpandRuntimeAliases(t.Runtimes...)...) &&
		MatchPromptPattern(b.ModelPattern, t.Model)
}

// MatchAnyPromptPattern reports whether pattern matches any non-empty
// value. An empty pattern matches everything, including no values. When
// every value is empty, the pattern is matched against "" (as
// MatchPromptPattern would for a single empty value).
func MatchAnyPromptPattern(pattern string, values ...string) bool {
	if strings.TrimSpace(pattern) == "" {
		return true
	}
	seen := false
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			continue
		}
		seen = true
		if MatchPromptPattern(pattern, v) {
			return true
		}
	}
	return !seen && MatchPromptPattern(pattern, "")
}

// ProfileBasePromptTarget builds the match target for an agent: the
// resolved profile's provider, model and harness/runtime/account kind win,
// falling back to the agent's legacy model and runtime (and a provider
// inferred from the effective model). A nil profile yields exactly the
// legacy target (inferred provider, agent runtime, agent model).
func ProfileBasePromptTarget(profile *ResolvedProfile, agentRuntime, agentModel string) BasePromptTarget {
	if profile == nil {
		return BasePromptTarget{Provider: InferProvider(agentModel), Runtimes: []string{agentRuntime}, Model: agentModel}
	}
	model := agentModel
	if profile.Model != "" {
		model = profile.Model
	}
	provider := profile.Provider
	if provider == "" {
		provider = InferProvider(model)
	}
	return BasePromptTarget{
		Provider: provider,
		Runtimes: []string{profile.Harness, profile.Runtime, profile.AccountKind, agentRuntime},
		Model:    model,
	}
}

// WithReportedModel returns the target matched against the model the runtime
// reports it actually runs. An empty report leaves the target unchanged. When
// the reported model belongs to another provider family than the target's
// model (both inferred with InferProvider), the provider is inferred from the
// reported model, so provider-matched prompts follow the model; a reported
// model of the same or an unknown family keeps the target's provider.
func (t BasePromptTarget) WithReportedModel(model string) BasePromptTarget {
	model = strings.TrimSpace(model)
	if model == "" {
		return t
	}
	if p := InferProvider(model); p != "" && p != InferProvider(t.Model) {
		t.Provider = p
	}
	t.Model = model
	return t
}

// MatchPromptPattern matches value against a `|`-separated list of
// case-insensitive globs. An empty pattern matches everything. Malformed
// globs never match.
func MatchPromptPattern(pattern, value string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return true
	}
	value = strings.ToLower(strings.TrimSpace(value))
	for _, alt := range strings.Split(pattern, "|") {
		alt = strings.ToLower(strings.TrimSpace(alt))
		if alt == "" {
			continue
		}
		if ok, err := path.Match(alt, value); err == nil && ok {
			return true
		}
	}
	return false
}

// ValidatePromptPattern returns an error if any alternative in pattern
// is a malformed glob.
func ValidatePromptPattern(pattern string) error {
	for _, alt := range strings.Split(pattern, "|") {
		alt = strings.ToLower(strings.TrimSpace(alt))
		if alt == "" {
			continue
		}
		if _, err := path.Match(alt, ""); err != nil {
			return err
		}
	}
	return nil
}

// InferProvider derives the model provider from a free-form model ID.
// Hive agents record model and runtime but not provider, so provider
// patterns are matched against this inferred value. Unknown models yield
// an empty string (matched only by an empty provider pattern).
func InferProvider(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	// Strip a vendor prefix such as "anthropic/claude-..." or
	// "us.anthropic.claude-...".
	if i := strings.LastIndex(m, "/"); i >= 0 {
		vendor := m[:i]
		switch {
		case strings.Contains(vendor, "anthropic"):
			return "anthropic"
		case strings.Contains(vendor, "google"), strings.Contains(vendor, "gemini"):
			return "google"
		case strings.Contains(vendor, "openai"):
			return "openai"
		}
		m = m[i+1:]
	}
	switch {
	case m == "":
		return ""
	case strings.Contains(m, "claude"), strings.Contains(m, "anthropic"):
		return "anthropic"
	case strings.HasPrefix(m, "gemini"), strings.HasPrefix(m, "gemma"):
		return "google"
	case strings.HasPrefix(m, "gpt"), strings.HasPrefix(m, "o1"), strings.HasPrefix(m, "o3"),
		strings.HasPrefix(m, "o4"), strings.HasPrefix(m, "codex"):
		return "openai"
	}
	return ""
}

// SelectBasePrompts returns the enabled profiles matching the agent
// attributes: system-level ones first, then those of teamIDs, each group
// ordered by (Priority, Name, ID). The shutdown handoff prompt is
// always excluded: it is delivered separately, not at boot.
func SelectBasePrompts(all []*BasePrompt, provider, runtime, model string, teamIDs ...string) []*BasePrompt {
	return SelectBasePromptsFor(all, BasePromptTarget{Provider: provider, Runtimes: []string{runtime}, Model: model}, teamIDs...)
}

// SelectBasePromptsFor is SelectBasePrompts for a multi-candidate target.
func SelectBasePromptsFor(all []*BasePrompt, t BasePromptTarget, teamIDs ...string) []*BasePrompt {
	out := make([]*BasePrompt, 0, len(all))
	for _, b := range all {
		if b != nil && b.ID != ShutdownHandoffPromptID && b.MatchesTarget(t) &&
			(b.TeamID == "" || slices.Contains(teamIDs, b.TeamID)) {
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if iTeam, jTeam := out[i].TeamID != "", out[j].TeamID != ""; iTeam != jTeam {
			return jTeam
		}
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ProvisioningBasePrompt is a matched base prompt as surfaced in a
// provisioning response.
type ProvisioningBasePrompt struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Priority int    `json:"priority"`
	Content  string `json:"content"`
}

// ComposeBasePrompts renders SelectBasePrompts for a provisioning response.
// Runtimes sort prompts by priority, so team prompts are renumbered to come
// after every system prompt while keeping their relative order.
func ComposeBasePrompts(all []*BasePrompt, provider, runtime, model string, teamIDs ...string) []ProvisioningBasePrompt {
	return ComposeBasePromptsFor(all, BasePromptTarget{Provider: provider, Runtimes: []string{runtime}, Model: model}, teamIDs...)
}

// ComposeBasePromptsFor is ComposeBasePrompts for a multi-candidate target.
func ComposeBasePromptsFor(all []*BasePrompt, t BasePromptTarget, teamIDs ...string) []ProvisioningBasePrompt {
	matched := SelectBasePromptsFor(all, t, teamIDs...)
	out := make([]ProvisioningBasePrompt, len(matched))
	last := 0
	for i, b := range matched {
		priority := b.Priority
		if b.TeamID != "" {
			priority = last + 1
		}
		last = max(last, priority)
		out[i] = ProvisioningBasePrompt{ID: b.ID, Name: b.Name, Priority: priority, Content: b.Content}
	}
	return out
}
