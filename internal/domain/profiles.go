// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// ErrInvalidProfile is returned when a provider account, preset or worker
// profile fails validation (mapped to HTTP 422).
var ErrInvalidProfile = errors.New("invalid profile")

// Well-known provider account kinds. Kind is an open-ended string: unknown
// kinds are accepted as long as the account supplies explicit runtime,
// harness and provider values, so new kinds (e.g. mistral-api) need no
// schema migration.
const (
	AccountKindClaudeACP        = "claude-acp"
	AccountKindAgyACP           = "agy-acp"
	AccountKindAnthropicAPI     = "anthropic-api"
	AccountKindGoogleAPI        = "google-api"
	AccountKindOpenAICompatible = "openai-compatible"
	// AccountKindOpenAIChatGPT is a ChatGPT subscription.
	AccountKindOpenAIChatGPT = "openai-chatgpt"
	// AccountKindGitHubCopilot drives the GitHub Copilot CLI over ACP. Its
	// credential_ref is optional: a PAT secret (/run/secrets/<ref>), a shared
	// device-flow login (/run/workfort-auth/<ref>), or none.
	AccountKindGitHubCopilot = "github-copilot"
	// AccountKindGrokACP is a Grok subscription, driven by xAI's Grok Build CLI
	// over ACP. It never uses an API key: that is AccountKindXAIAPI.
	AccountKindGrokACP = "grok-acp"
	// AccountKindXAIAPI is a pay-as-you-go API key from the xAI Console.
	AccountKindXAIAPI = "xai-api"
)

// AccountKindDefaults is the provisioning mapping for a well-known kind.
type AccountKindDefaults struct {
	Runtime  string
	Harness  string
	Provider string
	// CredentialRequired reports whether credential_ref is mandatory.
	CredentialRequired bool
	// BaseURLRequired reports whether base_url is mandatory.
	BaseURLRequired bool
	// Fixed reports whether base_url, runtime, harness and provider must be
	// empty on the account.
	Fixed bool
	// PinnedEndpoint reports whether base_url must be empty and provider may
	// not be overridden, so that the key only goes to the provider's own host.
	PinnedEndpoint bool
	// UnsupportedSettings are refused in a profile's own settings and dropped
	// when inherited.
	UnsupportedSettings []string
}

// SupportedSettings returns settings without the keys the kind does not
// support.
func (d AccountKindDefaults) SupportedSettings(settings map[string]any) map[string]any {
	out := maps.Clone(settings)
	for _, k := range d.UnsupportedSettings {
		delete(out, k)
	}
	return out
}

// KnownAccountKinds maps well-known account kinds to their runtime, harness
// and provider.
var KnownAccountKinds = map[string]AccountKindDefaults{
	AccountKindClaudeACP:        {Runtime: "adjutant-acp", Harness: "claude-agent-acp", Provider: "anthropic", CredentialRequired: true},
	AccountKindAgyACP:           {Runtime: "adjutant-acp", Harness: "agy", Provider: "google"},
	AccountKindGitHubCopilot:    {Runtime: "adjutant-acp", Harness: "copilot", Provider: "github-copilot"},
	AccountKindGrokACP:          {Runtime: "adjutant-acp", Harness: "grok", Provider: "xai"},
	AccountKindAnthropicAPI:     {Runtime: "adjutant-native", Harness: "anthropic-loop", Provider: "anthropic", CredentialRequired: true},
	AccountKindGoogleAPI:        {Runtime: "adjutant-native", Harness: "openai-loop", Provider: "google", CredentialRequired: true},
	AccountKindXAIAPI:           {Runtime: "adjutant-native", Harness: "responses-loop", Provider: "xai", CredentialRequired: true, PinnedEndpoint: true},
	AccountKindOpenAICompatible: {Runtime: "adjutant-native", Harness: "openai-loop", Provider: "openai-compatible", BaseURLRequired: true},
	AccountKindOpenAIChatGPT: {Runtime: "adjutant-native", Harness: "responses-loop", Provider: "openai-chatgpt", CredentialRequired: true, Fixed: true,
		UnsupportedSettings: []string{"temperature", "top_p", "max_output_tokens", "echo_reasoning_content", "extra_body"}},
}

// ProviderAccount is a keyless reference to model-provider credentials.
// Hive never stores raw keys and never contacts the provider: CredentialRef
// is the bare name of a secret the runtime resolves locally.
type ProviderAccount struct {
	Name          string // unique, immutable handle (e.g. "claude-work")
	Kind          string
	BaseURL       string
	CredentialRef string
	// Runtime, Harness and Provider override the kind defaults. Required
	// for kinds not in KnownAccountKinds.
	Runtime     string
	Harness     string
	Provider    string
	Description string
	// Tier is AccountTierSubscription or AccountTierOverflow ("" =
	// subscription).
	Tier string
	// Routable false excludes the account from dynamic candidate resolution;
	// profiles that pin it still work.
	Routable bool
	// AllotProvider overrides the Allot provider slug derived from Kind.
	AllotProvider string
	// AllotAccount overrides the Allot fleet account slug (default: Name).
	AllotAccount string
	// Keeper is the canonical name of the one principal that may act as the
	// keeper of the account (kind openai-chatgpt and, when set, the API key
	// kinds, where it keeps the sign-in; claude-acp, where it only reports and
	// reads the models; "" = none).
	Keeper    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Effective returns the runtime, harness and provider for the account.
func (a *ProviderAccount) Effective() (runtime, harness, provider string) {
	d := KnownAccountKinds[a.Kind]
	runtime, harness, provider = d.Runtime, d.Harness, d.Provider
	if a.Runtime != "" {
		runtime = a.Runtime
	}
	if a.Harness != "" {
		harness = a.Harness
	}
	if a.Provider != "" {
		provider = a.Provider
	}
	return runtime, harness, provider
}

// ModelPreset is a curated settings bundle matched to models by provider
// and model glob (see MatchPromptPattern). Presets are kept separate from
// discovered models and are applied to them at read time.
type ModelPreset struct {
	Name            string
	ProviderPattern string
	ModelPattern    string
	// Priority orders auto-matching: the lowest-priority matching preset
	// wins; ties break by Name.
	Priority    int
	Settings    map[string]any
	Description string
	// Hidden hides every model the preset matches (an admin's choice): the
	// model is not offered, resolved or newly selectable. Any matching hidden
	// preset hides, whatever the priorities.
	Hidden bool
	// Tier is the tier of the models the preset matches (empty = not set,
	// treated as standard). It decides how much memory loads at start.
	Tier ModelTier
	// HiddenSince is when Hidden was switched on (nil when not hidden): set
	// then, cleared when switched off, and left alone by other edits.
	HiddenSince *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Matches reports whether the preset applies to provider/model. Unlike
// path globs, `*` also matches `/` so "*kimi*" matches "moonshot/kimi-k3".
func (p *ModelPreset) Matches(provider, model string) bool {
	return MatchPromptPattern(slashless(p.ProviderPattern), slashless(provider)) &&
		MatchPromptPattern(slashless(p.ModelPattern), slashless(model))
}

func slashless(s string) string { return strings.ReplaceAll(s, "/", "\x1f") }

// MatchPreset returns the first preset matching provider/model ordered by
// (Priority, Name), or nil.
func MatchPreset(presets []*ModelPreset, provider, model string) *ModelPreset {
	sorted := make([]*ModelPreset, 0, len(presets))
	for _, p := range presets {
		if p != nil && p.Matches(provider, model) {
			sorted = append(sorted, p)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority < sorted[j].Priority
		}
		return sorted[i].Name < sorted[j].Name
	})
	if len(sorted) == 0 {
		return nil
	}
	return sorted[0]
}

// ModelHidden reports whether any preset matching provider/model is hidden.
func ModelHidden(presets []*ModelPreset, provider, model string) bool {
	for _, p := range presets {
		if p != nil && p.Hidden && p.Matches(provider, model) {
			return true
		}
	}
	return false
}

// DiscoveredModel is a model ID reported as available on an account. Entries
// are inserted or refreshed and never removed through the discovery API; a
// complete report marks the models it leaves out as unavailable.
type DiscoveredModel struct {
	Account                       string
	ModelID                       string
	DisplayName                   string
	ContextWindow                 int64 // Legacy zero means unknown unless explicitly reported.
	ContextWindowKnown            bool
	MaxContextWindow              *int64 `json:"max_context_window,omitempty"`
	AutoCompactTokenLimit         *int64 `json:"auto_compact_token_limit,omitempty"`
	EffectiveContextWindowPercent *int32 `json:"effective_context_window_percent,omitempty"`
	// DefaultSettings are the provider-reported defaults, the lowest
	// settings layer (max_output_tokens lives here, context_window does not).
	DefaultSettings map[string]any
	// Features are provider-reported capability slugs (e.g. "vision").
	Features []string
	// CanonicalModel is the logical model ID this native ID serves (e.g.
	// claude-opus-5-5); "" means the native ID is canonical.
	CanonicalModel string
	// AllotGroup is the Allot quota group / model family filter ("" = none).
	AllotGroup   string
	DiscoveredAt time.Time
	LastSeenAt   time.Time
	// UnavailableSince is set when a complete report left the model out: it
	// is retired. Nothing is deleted, and a later report clears it.
	UnavailableSince *time.Time
}

// Unavailable reports whether the model was retired. Safe on nil.
func (m *DiscoveredModel) Unavailable() bool { return m != nil && m.UnavailableSince != nil }

// MaxModelFeatures caps the features of one discovered model.
const MaxModelFeatures = 32

// ModelContextMetadata is what the provider reports about a model's context
// window; nil fields are not known. Its JSON is part of the provisioning
// response and must stay that of the workfort.hive.v1 ModelContextMetadata.
type ModelContextMetadata struct {
	ContextWindow                 *int64 `json:"context_window,omitempty"`
	MaxContextWindow              *int64 `json:"max_context_window,omitempty"`
	AutoCompactTokenLimit         *int64 `json:"auto_compact_token_limit,omitempty"`
	EffectiveContextWindowPercent *int32 `json:"effective_context_window_percent,omitempty"`
}

// GetContextWindow returns the default window, 0 when unknown. Safe on nil.
func (c *ModelContextMetadata) GetContextWindow() int64 {
	if c == nil || c.ContextWindow == nil {
		return 0
	}
	return *c.ContextWindow
}

// GetMaxContextWindow returns the largest window, 0 when unknown. Safe on nil.
func (c *ModelContextMetadata) GetMaxContextWindow() int64 {
	if c == nil || c.MaxContextWindow == nil {
		return 0
	}
	return *c.MaxContextWindow
}

// ModelContext keeps provider facts separate from the selected window.
func (m *DiscoveredModel) ModelContext() *ModelContextMetadata {
	if m == nil {
		return nil
	}
	c := &ModelContextMetadata{MaxContextWindow: m.MaxContextWindow, AutoCompactTokenLimit: m.AutoCompactTokenLimit, EffectiveContextWindowPercent: m.EffectiveContextWindowPercent}
	if m.ContextWindowKnown || m.ContextWindow > 0 {
		c.ContextWindow = &m.ContextWindow
	}
	if c.ContextWindow == nil && c.MaxContextWindow == nil && c.AutoCompactTokenLimit == nil && c.EffectiveContextWindowPercent == nil {
		return nil
	}
	return c
}

// ClampContext limits the selected setting, never promoting a ceiling to a default.
func (m *DiscoveredModel) ClampContext(settings map[string]any) {
	if m == nil || m.MaxContextWindow == nil {
		return
	}
	limit := *m.MaxContextWindow
	if n, ok := settings["context_window"].(int64); ok {
		if n > limit {
			settings["context_window"] = limit
		}
	} else if f, ok := asNumber(settings["context_window"]); ok && f > float64(limit) {
		settings["context_window"] = limit
	}
}

// SettingsLayers returns the model's contribution to the settings merge,
// lowest first. It is safe to call on nil.
func (m *DiscoveredModel) SettingsLayers() []map[string]any {
	if m == nil {
		return nil
	}
	layers := []map[string]any{m.DefaultSettings}
	if m.ContextWindow > 0 {
		layers = append(layers, map[string]any{"context_window": m.ContextWindow})
	}
	return layers
}

// Credential inventory sources: where a runtime resolves a credential_ref.
const (
	// CredentialSourceSecret is an API key file, /run/secrets/<ref>.
	CredentialSourceSecret = "secret"
	// CredentialSourceAuthShare is an ACP/OAuth directory,
	// /run/workfort-auth/<ref>.
	CredentialSourceAuthShare = "auth_share"
)

// ErrCredentialNotMounted is returned when the credential a profile needs is
// not mounted in the agent's running VM (mapped to HTTP 422).
var ErrCredentialNotMounted = errors.New("credential not mounted")

// ErrRuntimeNotSwitchable is returned when a profile change applied
// immediately changes the runtime or the ACP harness of an agent that cannot
// switch: Hive cannot replace it with a new image (no nexus_vm_id or no Nexus,
// and no local runtime of Flow) and its running image does not serve the new
// runtime (mapped to HTTP 422).
var ErrRuntimeNotSwitchable = errors.New("runtime cannot be switched")

// ErrAgentRestartFailed is returned when a profile change was saved, but
// Flow's local agent runtime did not carry out the restart it asked for
// (mapped to HTTP 502). The message says what state the agent is in.
var ErrAgentRestartFailed = errors.New("agent restart failed")

// AccountKindCopilotToken is a GitHub Copilot personal access token, a secret
// file resolved by the adjutant-acp runtime.
const AccountKindCopilotToken = "copilot-token"

// credentialSourceByKind is where the runtime of each well-known account kind
// resolves credential_ref.
var credentialSourceByKind = map[string]string{
	AccountKindClaudeACP:        CredentialSourceAuthShare,
	AccountKindAgyACP:           CredentialSourceAuthShare,
	AccountKindGrokACP:          CredentialSourceAuthShare,
	AccountKindOpenAIChatGPT:    CredentialSourceAuthShare,
	AccountKindAnthropicAPI:     CredentialSourceSecret,
	AccountKindGoogleAPI:        CredentialSourceSecret,
	AccountKindXAIAPI:           CredentialSourceSecret,
	AccountKindOpenAICompatible: CredentialSourceSecret,
	AccountKindCopilotToken:     CredentialSourceSecret,
}

// CredentialSourceOfKind returns the credential source (CredentialSourceSecret
// or CredentialSourceAuthShare) of an account kind, or "" when the kind does
// not tell.
func CredentialSourceOfKind(kind string) string {
	return credentialSourceByKind[kind]
}

// CredentialPath returns the default path at which a runtime finds ref from
// source. For an unknown source it lists both.
func CredentialPath(source, ref string) string {
	switch source {
	case CredentialSourceAuthShare:
		return "/run/workfort-auth/" + ref
	case CredentialSourceSecret:
		return "/run/secrets/" + ref
	}
	return "/run/workfort-auth/" + ref + " or /run/secrets/" + ref
}

// MaxCredentialRefsPerSource caps the inventory of one source.
const MaxCredentialRefsPerSource = 500

// CredentialRefEntry is the bare name of a credential reported as available
// to the runtimes. It never carries the secret value.
type CredentialRefEntry struct {
	Source     string
	Ref        string
	LastSeenAt time.Time
}

// ProfileSpec is the stored (unresolved) worker profile attached to an
// agent or a team. Empty fields inherit from the next layer.
type ProfileSpec struct {
	Account  string
	Preset   string // explicit preset; empty = auto-match
	Model    string
	Settings map[string]any
	// Routing is the optional multi-account routing policy. It does not
	// affect the resolved (pinned) profile.
	Routing   RoutingPolicy
	UpdatedBy string
	UpdatedAt time.Time
}

// AgentProfile is the per-agent profile. The profile attached to a
// `<project>-dev` agent is that project's default worker profile.
type AgentProfile struct {
	AgentID string
	ProfileSpec
}

// TeamProfile is the optional team-wide fallback profile.
type TeamProfile struct {
	TeamID string
	ProfileSpec
}

// ProfileRevision is the per-agent revision state of the resolved profile.
type ProfileRevision struct {
	AgentID                  string
	ProfileRevision          int64
	RestartRequestedRevision int64
	ResolvedHash             string
}

// AppliedProfile is what an agent's runtime last reported (or Hive last
// verified) it runs with: the profile revision and the effective runtime,
// harness and model.
type AppliedProfile struct {
	AgentID  string
	Revision int64
	Runtime  string
	Harness  string
	Model    string
	// Runtimes are the runtimes the agent's running image serves, as it
	// reported them; nil when not reported (older runners), when the agent
	// serves only Runtime.
	Runtimes  []string
	AppliedAt time.Time
}

// ResolvedProfile is the effective profile delivered to a runtime in the
// provisioning response (frozen contract, #adjutant#237).
type ResolvedProfile struct {
	ModelContext  *ModelContextMetadata `json:"model_context,omitempty"`
	Account       string                `json:"account"`
	AccountKind   string                `json:"account_kind"`
	Runtime       string                `json:"runtime"`
	Harness       string                `json:"harness"`
	Provider      string                `json:"provider"`
	Model         string                `json:"model"`
	BaseURL       string                `json:"base_url,omitempty"`
	CredentialRef string                `json:"credential_ref,omitempty"`
	// CredentialSource is where the account's credential_ref is resolved
	// (CredentialSourceOfAccount); internal, not delivered.
	CredentialSource         string         `json:"-"`
	Settings                 map[string]any `json:"settings"`
	ProfileRevision          int64          `json:"profile_revision"`
	RestartRequestedRevision int64          `json:"restart_requested_revision"`
	// AllotProvider and AllotAccount are the account's effective Allot
	// provider and fleet account slugs (additive, #workfort#1582).
	AllotProvider string `json:"allot_provider,omitempty"`
	AllotAccount  string `json:"allot_account,omitempty"`

	// Preset is the applied preset name (not part of the provisioning
	// contract; surfaced by the profile API only).
	Preset string `json:"-"`
}

// Hash returns a stable digest of the resolved content (revisions
// excluded). A nil profile hashes to "".
func (r *ResolvedProfile) Hash() string {
	if r == nil {
		return ""
	}
	c := *r
	c.ProfileRevision, c.RestartRequestedRevision = 0, 0
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append(b, []byte("\x00preset="+r.Preset)...))
	return hex.EncodeToString(sum[:])
}

// ComputeProfile resolves the effective profile from the layers. agent and
// team may be nil; acct is the provider account named by the merged
// account (nil when none). It returns nil when no account/model resolves.
// Settings merge order (lowest first): discovered model defaults and
// context window, preset, team default, agent override. Settings the account's
// kind does not support are dropped from the result.
func ComputeProfile(agent, team *ProfileSpec, acct *ProviderAccount, presets []*ModelPreset, discovered *DiscoveredModel) (*ResolvedProfile, error) {
	if agent == nil && team == nil {
		return nil, nil
	}
	account, model, presetName := MergedSelection(agent, team)
	if account == "" || model == "" || acct == nil {
		return nil, nil
	}
	runtime, harness, provider := acct.Effective()

	var preset *ModelPreset
	if presetName != "" {
		for _, p := range presets {
			if p != nil && p.Name == presetName {
				preset = p
				break
			}
		}
		if preset == nil {
			return nil, fmt.Errorf("%w: preset %q", ErrNotFound, presetName)
		}
	} else {
		preset = MatchPreset(presets, provider, model)
	}

	layers := discovered.SettingsLayers()
	if preset != nil {
		layers = append(layers, preset.Settings)
	}
	if team != nil {
		layers = append(layers, team.Settings)
	}
	if agent != nil {
		layers = append(layers, agent.Settings)
	}
	settings := KnownAccountKinds[acct.Kind].SupportedSettings(MergeSettings(layers...))
	if err := ValidateSettings(settings); err != nil {
		return nil, err
	}

	discovered.ClampContext(settings)
	r := &ResolvedProfile{
		ModelContext:     discovered.ModelContext(),
		Account:          acct.Name,
		AccountKind:      acct.Kind,
		Runtime:          runtime,
		Harness:          harness,
		Provider:         provider,
		Model:            model,
		BaseURL:          acct.BaseURL,
		CredentialRef:    acct.CredentialRef,
		CredentialSource: acct.CredentialSource(),
		Settings:         settings,
		AllotProvider:    acct.EffectiveAllotProvider(),
		AllotAccount:     acct.EffectiveAllotAccount(),
	}
	if preset != nil {
		r.Preset = preset.Name
	}
	return r, nil
}

// MergedSelection returns the account, model and explicit preset after
// layering agent over team.
func MergedSelection(agent, team *ProfileSpec) (account, model, preset string) {
	for _, l := range []*ProfileSpec{team, agent} {
		if l == nil {
			continue
		}
		if l.Account != "" {
			account = l.Account
		}
		if l.Model != "" {
			model = l.Model
		}
		if l.Preset != "" {
			preset = l.Preset
		}
	}
	return account, model, preset
}

// MergeSettings merges settings layers (later wins). extra_body is merged
// key-by-key. A JSON null in a later layer removes the key.
func MergeSettings(layers ...map[string]any) map[string]any {
	out := map[string]any{}
	extra := map[string]any{}
	for _, l := range layers {
		for k, v := range l {
			if k == "extra_body" {
				if v == nil {
					extra = map[string]any{}
					continue
				}
				if m, ok := v.(map[string]any); ok {
					for ek, ev := range m {
						if ev == nil {
							delete(extra, ek)
						} else {
							extra[ek] = ev
						}
					}
				}
				continue
			}
			if v == nil {
				delete(out, k)
				continue
			}
			out[k] = v
		}
	}
	if len(extra) > 0 {
		out["extra_body"] = extra
	}
	return out
}

// --- validation ---

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// MaxSettingsBytes bounds the serialized size of a settings object.
const MaxSettingsBytes = 16 * 1024

// ReservedExtraBodyKeys may not be overridden through extra_body.
var ReservedExtraBodyKeys = []string{"model", "messages", "tools"}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidProfile, fmt.Sprintf(format, args...))
}

// ValidateSlug validates account, preset and credential_ref names.
func ValidateSlug(field, v string, maxLen int) error {
	if len(v) > maxLen {
		return invalid("%s must be at most %d characters", field, maxLen)
	}
	if !slugRe.MatchString(v) {
		return invalid("%s %q must match ^[a-z0-9][a-z0-9._-]*$", field, v)
	}
	return nil
}

// ValidateCredentialSource validates a credential inventory source.
func ValidateCredentialSource(source string) error {
	switch source {
	case CredentialSourceSecret, CredentialSourceAuthShare:
		return nil
	}
	return invalid("source must be %q or %q", CredentialSourceSecret, CredentialSourceAuthShare)
}

// NormalizeCredentialRefs validates refs and returns them sorted and
// deduplicated. Errors identify a bad ref by index only: a rejected value
// may be a raw key passed by mistake and must not reach logs.
func NormalizeCredentialRefs(refs []string) ([]string, error) {
	if len(refs) > MaxCredentialRefsPerSource {
		return nil, invalid("at most %d refs per source", MaxCredentialRefsPerSource)
	}
	for i, ref := range refs {
		if ValidateSlug("ref", ref, 128) != nil {
			return nil, invalid("refs[%d] must be a bare credential name of at most 128 characters matching ^[a-z0-9][a-z0-9._-]*$", i)
		}
	}
	out := slices.Clone(refs)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// ValidateBaseURL accepts any http(s) URL with a host. There is no
// host/port allowlist. Embedded credentials (user:pass@) are rejected.
func ValidateBaseURL(raw string) error {
	if len(raw) > 2048 {
		return invalid("base_url too long")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return invalid("base_url: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return invalid("base_url must use http or https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return invalid("base_url must include a host")
	}
	if u.User != nil {
		return invalid("base_url must not embed credentials")
	}
	return nil
}

// ValidateModelID validates a free-text model ID (custom IDs allowed).
func ValidateModelID(id string) error {
	if id == "" {
		return invalid("model id must not be empty")
	}
	if len(id) > 256 {
		return invalid("model id must be at most 256 characters")
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return invalid("model id %q must not contain whitespace or control characters", id)
		}
	}
	return nil
}

// ValidateDiscoveredModel validates a model reported to the catalog.
func ValidateDiscoveredModel(m *DiscoveredModel) error {
	if err := ValidateModelID(m.ModelID); err != nil {
		return err
	}
	if m.ContextWindow < 0 {
		return invalid("model %q: context_window must be >= 0", m.ModelID)
	}
	if m.MaxContextWindow != nil && *m.MaxContextWindow <= 0 {
		return invalid("max_context_window must be positive")
	}
	if m.AutoCompactTokenLimit != nil && *m.AutoCompactTokenLimit < 0 {
		return invalid("auto_compact_token_limit must be nonnegative")
	}
	if p := m.EffectiveContextWindowPercent; p != nil && (*p < 1 || *p > 100) {
		return invalid("effective_context_window_percent must be in [1,100]")
	}
	if _, ok := m.DefaultSettings["context_window"]; ok {
		return invalid("model %q: report context_window as a top-level field, not in default_settings", m.ModelID)
	}
	if err := ValidateSettings(m.DefaultSettings); err != nil {
		return fmt.Errorf("model %q default_settings: %w", m.ModelID, err)
	}
	if m.CanonicalModel != "" {
		if err := ValidateModelID(m.CanonicalModel); err != nil {
			return fmt.Errorf("model %q canonical_model: %w", m.ModelID, err)
		}
	}
	if m.AllotGroup != "" {
		if err := ValidateSlug("allot_group", m.AllotGroup, 64); err != nil {
			return fmt.Errorf("model %q: %w", m.ModelID, err)
		}
	}
	if len(m.Features) > MaxModelFeatures {
		return invalid("model %q: at most %d features", m.ModelID, MaxModelFeatures)
	}
	for i, f := range m.Features {
		if err := ValidateSlug(fmt.Sprintf("features[%d]", i), f, 64); err != nil {
			return fmt.Errorf("model %q: %w", m.ModelID, err)
		}
	}
	return nil
}

// ValidateProviderAccount validates an account (kind rules included) and
// normalizes its tier.
func ValidateProviderAccount(a *ProviderAccount) error {
	if err := ValidateSlug("name", a.Name, 64); err != nil {
		return err
	}
	if err := ValidateSlug("kind", a.Kind, 64); err != nil {
		return err
	}
	d, known := KnownAccountKinds[a.Kind]
	if !known && (a.Runtime == "" || a.Harness == "" || a.Provider == "") {
		return invalid("kind %q is not a well-known kind: runtime, harness and provider are required", a.Kind)
	}
	if a.CredentialRef != "" {
		if err := ValidateSlug("credential_ref", a.CredentialRef, 128); err != nil {
			return err
		}
	} else if d.CredentialRequired {
		return invalid("credential_ref is required for kind %q", a.Kind)
	}
	if a.BaseURL != "" {
		if err := ValidateBaseURL(a.BaseURL); err != nil {
			return err
		}
	} else if d.BaseURLRequired {
		return invalid("base_url is required for kind %q", a.Kind)
	}
	if (d.Fixed || d.PinnedEndpoint) && a.BaseURL != "" {
		return invalid("base_url must be empty for kind %q", a.Kind)
	}
	if d.PinnedEndpoint && a.Provider != "" && a.Provider != d.Provider {
		return invalid("provider must be empty or %q for kind %q", d.Provider, a.Kind)
	}
	for field, v := range map[string]string{"runtime": a.Runtime, "harness": a.Harness, "provider": a.Provider} {
		if v != "" {
			if d.Fixed {
				return invalid("%s must be empty for kind %q", field, a.Kind)
			}
			if err := ValidateSlug(field, v, 64); err != nil {
				return err
			}
		}
	}
	if len(a.Description) > 1024 {
		return invalid("description must be at most 1024 characters")
	}
	if a.Keeper != "" {
		if !KindHasSignIn(a.Kind) {
			return invalid("keeper is only supported for kinds %q, %q, %q, %q, %q, %q, %q, %q and %q", AccountKindOpenAIChatGPT,
				AccountKindAnthropicAPI, AccountKindGoogleAPI, AccountKindXAIAPI, AccountKindOpenAICompatible,
				AccountKindClaudeACP, AccountKindAgyACP, AccountKindGitHubCopilot, AccountKindGrokACP)
		}
		if err := ValidatePrincipalName("keeper", a.Keeper); err != nil {
			return err
		}
	}
	a.Tier = NormalizeAccountTier(a.Tier)
	if a.Tier != AccountTierSubscription && a.Tier != AccountTierOverflow {
		return invalid("tier must be %q or %q (or the alias %q)", AccountTierSubscription, AccountTierOverflow, accountTierAPIAlias)
	}
	for field, v := range map[string]string{"allot_provider": a.AllotProvider, "allot_account": a.AllotAccount} {
		if v != "" {
			if err := ValidateSlug(field, v, 64); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateModelPreset validates a preset.
func ValidateModelPreset(p *ModelPreset) error {
	if err := ValidateSlug("name", p.Name, 64); err != nil {
		return err
	}
	for field, pat := range map[string]string{"provider_pattern": p.ProviderPattern, "model_pattern": p.ModelPattern} {
		if err := ValidatePromptPattern(pat); err != nil {
			return invalid("%s %q: %v", field, pat, err)
		}
	}
	if len(p.Description) > 1024 {
		return invalid("description must be at most 1024 characters")
	}
	if _, err := ParseModelTier(string(p.Tier)); err != nil {
		return err
	}
	return ValidateSettings(p.Settings)
}

// ValidateProfileSpec validates the stored fields of an agent/team profile
// (references are checked by the caller).
func ValidateProfileSpec(s *ProfileSpec) error {
	if s.Account != "" {
		if err := ValidateSlug("account", s.Account, 64); err != nil {
			return err
		}
	}
	if s.Preset != "" {
		if err := ValidateSlug("preset", s.Preset, 64); err != nil {
			return err
		}
	}
	if s.Model != "" {
		if err := ValidateModelID(s.Model); err != nil {
			return err
		}
	}
	if err := ValidateRoutingPolicy(&s.Routing); err != nil {
		return err
	}
	return ValidateSettings(s.Settings)
}

// ValidateOwnSettings refuses values in a profile's own settings that the kind
// of its resolved account does not support. JSON null is allowed.
func ValidateOwnSettings(kind string, s map[string]any) error {
	for _, k := range KnownAccountKinds[kind].UnsupportedSettings {
		if s[k] != nil {
			return invalid("settings.%s is not supported by account kind %q", k, kind)
		}
	}
	return nil
}

// ValidateSettings checks the known knobs' types and the extra_body
// restrictions. Unknown keys are passed through opaquely. JSON null values
// are allowed (they clear an inherited key).
func ValidateSettings(s map[string]any) error {
	if s == nil {
		return nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return invalid("settings: %v", err)
	}
	if len(b) > MaxSettingsBytes {
		return invalid("settings must be at most %d bytes", MaxSettingsBytes)
	}
	for k, v := range s {
		if v == nil {
			continue
		}
		switch k {
		case "max_context_window", "auto_compact_token_limit", "effective_context_window_percent", "model_context":
			return invalid("settings.%s is provider metadata", k)
		case "context_window", "max_output_tokens":
			f, ok := asNumber(v)
			if !ok || f <= 0 || f != math.Trunc(f) {
				return invalid("settings.%s must be a positive integer", k)
			}
		case "compact_threshold":
			f, ok := asNumber(v)
			if !ok || f <= 0 || f > 1 {
				return invalid("settings.compact_threshold must be a number above 0, up to 1")
			}
		case "temperature":
			f, ok := asNumber(v)
			if !ok || f < 0 || f > 2 {
				return invalid("settings.temperature must be a number in [0, 2]")
			}
		case "top_p":
			f, ok := asNumber(v)
			if !ok || f < 0 || f > 1 {
				return invalid("settings.top_p must be a number in [0, 1]")
			}
		case "echo_reasoning_content":
			if _, ok := v.(bool); !ok {
				return invalid("settings.echo_reasoning_content must be a boolean")
			}
		case "reasoning_effort", "compact_reasoning_effort":
			// The accepted values depend on the model, so any slug passes.
			e, ok := v.(string)
			if !ok {
				return invalid("settings.%s must be a string", k)
			}
			if err := ValidateSlug("settings."+k, e, 32); err != nil {
				return err
			}
		case "extra_body":
			m, ok := v.(map[string]any)
			if !ok {
				return invalid("settings.extra_body must be an object")
			}
			for _, r := range ReservedExtraBodyKeys {
				if _, bad := m[r]; bad {
					return invalid("settings.extra_body must not set %q", r)
				}
			}
		}
	}
	return nil
}

func asNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

// EncodeSettings serializes settings for storage ("{}" for nil).
func EncodeSettings(s map[string]any) (string, error) {
	if s == nil {
		return "{}", nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// DecodeSettings parses stored settings ("" or "{}" yield an empty map).
// Integral numbers decode as int64 so context_window round-trips exactly.
func DecodeSettings(raw string) (map[string]any, error) {
	out := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return normalizeNumbers(out).(map[string]any), nil
}

// EncodeFeatures serializes model features for storage ("[]" for none).
func EncodeFeatures(features []string) (string, error) {
	if len(features) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(features)
	return string(b), err
}

// DecodeFeatures parses stored model features ("" yields none).
func DecodeFeatures(raw string) ([]string, error) {
	out := []string{}
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	err := json.Unmarshal([]byte(raw), &out)
	return out, err
}

func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			t[k] = normalizeNumbers(e)
		}
		return t
	case []any:
		for i, e := range t {
			t[i] = normalizeNumbers(e)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	}
	return v
}
