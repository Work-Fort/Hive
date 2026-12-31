// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Work-Fort/Hive/client/catalogwire"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"google.golang.org/protobuf/types/known/structpb"
)

// ResolvedProfile is the effective worker profile in a provisioning
// response (frozen Hive -> Adjutant contract). Runtimes should restart when
// RestartRequestedRevision exceeds the applied revision, otherwise switch at
// the next turn boundary when ProfileRevision exceeds it.
type ResolvedProfile struct {
	ModelContext             *hivev1.ModelContextMetadata `json:"model_context,omitempty"`
	Account                  string                       `json:"account"`
	AccountKind              string                       `json:"account_kind"`
	Runtime                  string                       `json:"runtime"`
	Harness                  string                       `json:"harness"`
	Provider                 string                       `json:"provider"`
	Model                    string                       `json:"model"`
	BaseURL                  string                       `json:"base_url,omitempty"`
	CredentialRef            string                       `json:"credential_ref,omitempty"`
	Settings                 map[string]any               `json:"settings"`
	ProfileRevision          int64                        `json:"profile_revision"`
	RestartRequestedRevision int64                        `json:"restart_requested_revision"`
	AllotProvider            string                       `json:"allot_provider,omitempty"`
	AllotAccount             string                       `json:"allot_account,omitempty"`
}

// ProviderAccount is a keyless provider account. BaseURL and CredentialRef
// are only returned to agent:manage holders.
type ProviderAccount struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	BaseURL       string `json:"base_url,omitempty"`
	CredentialRef string `json:"credential_ref,omitempty"`
	Runtime       string `json:"runtime"`
	Harness       string `json:"harness"`
	Provider      string `json:"provider"`
	Description   string `json:"description,omitempty"`
	// Tier is "subscription" or "overflow".
	Tier string `json:"tier"`
	// Routable reports whether the account is a dynamic routing candidate.
	Routable bool `json:"routable"`
	// AllotProvider and AllotAccount are the effective Allot identity.
	AllotProvider string `json:"allot_provider"`
	AllotAccount  string `json:"allot_account"`
	// Keeper is the sign-in keeper principal (admins only).
	Keeper    string    `json:"keeper,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Account tiers.
const (
	AccountTierSubscription = "subscription"
	AccountTierOverflow     = "overflow"
)

// CreateProviderAccountRequest is the body for CreateProviderAccount.
// Runtime/Harness/Provider are required only for custom kinds.
type CreateProviderAccountRequest struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	BaseURL       string `json:"base_url,omitempty"`
	CredentialRef string `json:"credential_ref,omitempty"`
	Runtime       string `json:"runtime,omitempty"`
	Harness       string `json:"harness,omitempty"`
	Provider      string `json:"provider,omitempty"`
	Description   string `json:"description,omitempty"`
	// Tier is "subscription" (default) or "overflow" ("api" is an alias).
	Tier string `json:"tier,omitempty"`
	// Routable defaults to true when nil.
	Routable      *bool  `json:"routable,omitempty"`
	AllotProvider string `json:"allot_provider,omitempty"`
	AllotAccount  string `json:"allot_account,omitempty"`
	// Keeper is the sign-in keeper principal (kinds with a sign-in, and claude-acp for models).
	Keeper string `json:"keeper,omitempty"`
}

// UpdateProviderAccountRequest is the PATCH body; nil fields are unchanged.
type UpdateProviderAccountRequest struct {
	Kind          *string `json:"kind,omitempty"`
	BaseURL       *string `json:"base_url,omitempty"`
	CredentialRef *string `json:"credential_ref,omitempty"`
	Runtime       *string `json:"runtime,omitempty"`
	Harness       *string `json:"harness,omitempty"`
	Provider      *string `json:"provider,omitempty"`
	Description   *string `json:"description,omitempty"`
	Tier          *string `json:"tier,omitempty"`
	Routable      *bool   `json:"routable,omitempty"`
	AllotProvider *string `json:"allot_provider,omitempty"`
	AllotAccount  *string `json:"allot_account,omitempty"`
	Keeper        *string `json:"keeper,omitempty"`
}

// ModelPreset is a curated settings bundle matched by provider/model globs.
type ModelPreset struct {
	Name            string         `json:"name"`
	ProviderPattern string         `json:"provider_pattern"`
	ModelPattern    string         `json:"model_pattern"`
	Priority        int            `json:"priority"`
	Settings        map[string]any `json:"settings"`
	Description     string         `json:"description,omitempty"`
	// Hidden hides the models the preset matches (an admin's choice).
	Hidden bool `json:"hidden"`
	// Tier is frontier, standard or basic ("" = not set, counts as standard).
	Tier      string    `json:"tier,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CreateModelPresetRequest is the body for CreateModelPreset (nil Priority = 100).
type CreateModelPresetRequest struct {
	Name            string         `json:"name"`
	ProviderPattern string         `json:"provider_pattern,omitempty"`
	ModelPattern    string         `json:"model_pattern,omitempty"`
	Priority        *int           `json:"priority,omitempty"`
	Settings        map[string]any `json:"settings,omitempty"`
	Description     string         `json:"description,omitempty"`
	Hidden          bool           `json:"hidden,omitempty"`
	// Tier is frontier, standard or basic; empty leaves it unset.
	Tier string `json:"tier,omitempty"`
}

// UpdateModelPresetRequest is the PATCH body; nil fields are unchanged and a
// non-nil Settings replaces the preset settings.
type UpdateModelPresetRequest struct {
	ProviderPattern *string        `json:"provider_pattern,omitempty"`
	ModelPattern    *string        `json:"model_pattern,omitempty"`
	Priority        *int           `json:"priority,omitempty"`
	Settings        map[string]any `json:"settings,omitempty"`
	Description     *string        `json:"description,omitempty"`
	Hidden          *bool          `json:"hidden,omitempty"`
	// Tier is frontier, standard or basic; a pointer to "" clears it.
	Tier *string `json:"tier,omitempty"`
}

// DiscoveredModel is a catalog entry with its auto-matched preset.
type DiscoveredModel struct {
	ID                            string         `json:"id"`
	DisplayName                   string         `json:"display_name,omitempty"`
	ContextWindow                 int64          `json:"context_window,omitempty"`
	ContextWindowKnown            bool           `json:"-"` // Distinguishes a reported zero from an absent default.
	MaxContextWindow              *int64         `json:"max_context_window,omitempty"`
	AutoCompactTokenLimit         *int64         `json:"auto_compact_token_limit,omitempty"`
	EffectiveContextWindowPercent *int32         `json:"effective_context_window_percent,omitempty"`
	DefaultSettings               map[string]any `json:"default_settings,omitempty"`
	Features                      []string       `json:"features,omitempty"`
	// CanonicalModel is the effective canonical model ID (the native ID when
	// no mapping is set).
	CanonicalModel string `json:"canonical_model,omitempty"`
	AllotGroup     string `json:"allot_group,omitempty"`
	Preset         string `json:"preset,omitempty"`
	// Tier is the model's tier from its matched preset (standard when none).
	Tier         string         `json:"tier,omitempty"`
	Settings     map[string]any `json:"settings"`
	DiscoveredAt time.Time      `json:"discovered_at"`
	LastSeenAt   time.Time      `json:"last_seen_at"`
	// UnavailableSince is set for a model a complete report left out.
	UnavailableSince *time.Time `json:"unavailable_since,omitempty"`
	// Hidden is set when a hidden preset matches the model.
	Hidden bool `json:"hidden,omitempty"`
}

// DiscoveredModelInput is one model reported to PutCatalogModels. It replaces
// the metadata of an already known ID: omitted fields are reset, except
// CanonicalModel and AllotGroup, which are kept when empty.
type DiscoveredModelInput struct {
	ID                            string         `json:"id"`
	DisplayName                   string         `json:"display_name,omitempty"`
	ContextWindow                 int64          `json:"context_window,omitempty"`
	ContextWindowKnown            bool           `json:"-"` // Distinguishes a reported zero from an absent default.
	MaxContextWindow              *int64         `json:"max_context_window,omitempty"`
	AutoCompactTokenLimit         *int64         `json:"auto_compact_token_limit,omitempty"`
	EffectiveContextWindowPercent *int32         `json:"effective_context_window_percent,omitempty"`
	DefaultSettings               map[string]any `json:"default_settings,omitempty"`
	Features                      []string       `json:"features,omitempty"`
	CanonicalModel                string         `json:"canonical_model,omitempty"`
	AllotGroup                    string         `json:"allot_group,omitempty"`
}

// CatalogModels lists an account's discovered models.
type CatalogModels struct {
	Kind    string            `json:"kind"`
	Account string            `json:"account"`
	Added   int               `json:"added"`
	Models  []DiscoveredModel `json:"models"`
}

// CredentialRef is the bare name of a credential available to the runtimes;
// it never carries the secret value. Source is "secret" or "auth_share".
type CredentialRef struct {
	Source     string    `json:"source"`
	Ref        string    `json:"ref"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// CredentialInventory is the inventory of one source after a replacement.
type CredentialInventory struct {
	Source      string          `json:"source"`
	Credentials []CredentialRef `json:"credentials"`
}

// RoutingPolicy is the optional multi-account routing policy of a profile.
// Unset fields inherit from the team default.
type RoutingPolicy struct {
	CanonicalModel string `json:"canonical_model,omitempty"`
	// Strategy is drain_soonest_reset (default), sequential or balance.
	Strategy        string   `json:"strategy,omitempty"`
	AvoidColdStart  *bool    `json:"avoid_cold_start,omitempty"`
	AllowedAccounts []string `json:"allowed_accounts,omitempty"`
	DeniedAccounts  []string `json:"denied_accounts,omitempty"`
	AllowOverflow   *bool    `json:"allow_overflow,omitempty"`
	// AutoSwitch is the auto switch setting (agent profiles only).
	AutoSwitch *AutoSwitch `json:"auto_switch,omitempty"`
}

// AutoSwitchAccount is one account of an auto switch list; Model is optional.
type AutoSwitchAccount struct {
	Account string `json:"account"`
	Model   string `json:"model,omitempty"`
}

// AutoSwitch lets Flow move an agent to another account by itself when an
// account resets. Accounts are best first.
type AutoSwitch struct {
	Enabled  bool                `json:"enabled"`
	Accounts []AutoSwitchAccount `json:"accounts,omitempty"`
}

// ProfileSpec is a stored agent or team profile.
type ProfileSpec struct {
	Account  string         `json:"account,omitempty"`
	Preset   string         `json:"preset,omitempty"`
	Model    string         `json:"model,omitempty"`
	Settings map[string]any `json:"settings"`
	RoutingPolicy
	UpdatedBy string    `json:"updated_by,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// EffectiveProfile is the resolved profile as shown by the profile API.
// BaseURL and CredentialRef are only returned to agent:manage holders.
type EffectiveProfile struct {
	ResolvedProfile
	Preset string `json:"preset,omitempty"`
	// AppliedProfileRevision is the revision the agent last reported (or
	// Hive last verified) running; nil when unknown.
	AppliedProfileRevision *int64     `json:"applied_profile_revision,omitempty"`
	AppliedRuntime         string     `json:"applied_runtime,omitempty"`
	AppliedHarness         string     `json:"applied_harness,omitempty"`
	AppliedModel           string     `json:"applied_model,omitempty"`
	AppliedAt              *time.Time `json:"applied_at,omitempty"`
}

// AgentProfile is returned by the agent profile endpoints.
type AgentProfile struct {
	AgentID     string            `json:"agent_id"`
	TeamID      string            `json:"team_id"`
	Profile     *ProfileSpec      `json:"profile,omitempty"`
	TeamDefault *ProfileSpec      `json:"team_default,omitempty"`
	Effective   *EffectiveProfile `json:"effective,omitempty"`
	// Warnings explain why a change saved without apply_immediately does not
	// reach the running agent (unmounted credential_ref, or a runtime or ACP
	// harness change Hive could not replace by itself).
	Warnings []string `json:"warnings,omitempty"`
	// AutoSwitchOffList is set when auto switch is on but the effective
	// account is not in auto_switch.accounts: a switch would move the agent
	// back to a listed account.
	AutoSwitchOffList bool `json:"auto_switch_off_list,omitempty"`
	// ReplacementQueued (save answers only) is set when the change needs a new
	// image and Hive queued a graceful replacement by itself.
	ReplacementQueued bool `json:"replacement_queued,omitempty"`
	// PendingReason (save answers only) says why a change that needs a new
	// image waits instead.
	PendingReason string `json:"pending_reason,omitempty"`
	// RuntimeSwitchable is set when Hive can replace the agent with a new
	// image (it has a nexus_vm_id and Nexus is configured), so it can switch
	// to any runtime. Otherwise only ServedRuntimes can take effect.
	RuntimeSwitchable bool `json:"runtime_switchable"`
	// ServedRuntimes are the runtimes the agent's running image serves, from
	// its last applied-profile report; empty when unknown.
	ServedRuntimes []string `json:"served_runtimes,omitempty"`
}

// AppliedProfileReport is what a runner reports it booted or reloaded with.
type AppliedProfileReport struct {
	AppliedProfileRevision int64  `json:"applied_profile_revision"`
	Runtime                string `json:"runtime,omitempty"`
	Harness                string `json:"harness,omitempty"`
	Model                  string `json:"model,omitempty"`
	// Runtimes optionally lists every runtime the runner's image serves;
	// missing means it serves only Runtime.
	Runtimes []string `json:"runtimes,omitempty"`
}

// AppliedProfile is the recorded applied state of the calling agent.
type AppliedProfile struct {
	AgentID                string    `json:"agent_id"`
	AppliedProfileRevision int64     `json:"applied_profile_revision"`
	AppliedRuntime         string    `json:"applied_runtime,omitempty"`
	AppliedHarness         string    `json:"applied_harness,omitempty"`
	AppliedModel           string    `json:"applied_model,omitempty"`
	AppliedAt              time.Time `json:"applied_at"`
	ProfileRevision        int64     `json:"profile_revision"`
	InSync                 bool      `json:"in_sync"`
}

// ReportAppliedProfile tells Hive which profile the calling agent runs
// (PUT /v1/agents/me/applied-profile). Agents only. Older Hive releases answer
// with ErrNotFound; callers should treat any error as non-fatal.
func (c *Client) ReportAppliedProfile(ctx context.Context, report AppliedProfileReport) (*AppliedProfile, error) {
	var out AppliedProfile
	return &out, c.do(ctx, http.MethodPut, "/v1/agents/me/applied-profile", report, &out)
}

// TeamProfile is returned by the team profile endpoints.
type TeamProfile struct {
	TeamID  string       `json:"team_id"`
	Profile *ProfileSpec `json:"profile,omitempty"`
	// HeldAgents lists the team agents that a change with apply_immediately
	// did not restart because of a hold.
	HeldAgents []HeldAgent `json:"held_agents,omitempty"`
}

// HeldAgent is an agent that a change fanning out to many agents left alone
// because of a hold. HoldCheck is held, nexus_held, paused or unavailable (the Flow
// hold lookup failed).
type HeldAgent struct {
	AgentID   string `json:"agent_id"`
	AgentName string `json:"agent_name,omitempty"`
	HoldCheck string `json:"hold_check"`
	HoldID    string `json:"hold_id,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// SetProfileRequest is the PUT body for agent and team profiles.
type SetProfileRequest struct {
	Account  string         `json:"account,omitempty"`
	Preset   string         `json:"preset,omitempty"`
	Model    string         `json:"model,omitempty"`
	Settings map[string]any `json:"settings,omitempty"`
	RoutingPolicy
	ApplyImmediately bool `json:"apply_immediately,omitempty"`
}

// ResolveCandidatesRequest is the body of ResolveCandidates.
type ResolveCandidatesRequest struct {
	// Agent is an agent ID or identity handle.
	Agent string `json:"agent"`
	// Model optionally overrides the profile's canonical model.
	Model string `json:"model,omitempty"`
}

// CandidateAllot identifies a candidate's Allot account and quota group.
type CandidateAllot struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Group    string `json:"group"`
}

// CandidateProfile is the dispatch profile of a candidate (ResolvedProfile
// without revisions).
type CandidateProfile struct {
	ModelContext  *hivev1.ModelContextMetadata `json:"model_context,omitempty"`
	Account       string                       `json:"account"`
	AccountKind   string                       `json:"account_kind"`
	Runtime       string                       `json:"runtime"`
	Harness       string                       `json:"harness"`
	Provider      string                       `json:"provider"`
	Model         string                       `json:"model"`
	BaseURL       string                       `json:"base_url"`
	CredentialRef string                       `json:"credential_ref"`
	Settings      map[string]any               `json:"settings"`
	AllotProvider string                       `json:"allot_provider,omitempty"`
	AllotAccount  string                       `json:"allot_account,omitempty"`
}

// RoutingCandidate is one account/model the agent's work may run on.
type RoutingCandidate struct {
	// ID is "<account>:<native model id>".
	ID               string           `json:"id"`
	Tier             string           `json:"tier"`
	CredentialSource string           `json:"credential_source"`
	CredentialShare  string           `json:"credential_share,omitempty"`
	Allot            CandidateAllot   `json:"allot"`
	Profile          CandidateProfile `json:"profile"`
}

// RoutingCandidates is the result of ResolveCandidates. AvoidColdStart is
// nil when the profile leaves it to Allot's default.
type RoutingCandidates struct {
	AgentID        string             `json:"agent_id"`
	CanonicalModel string             `json:"canonical_model"`
	Strategy       string             `json:"strategy"`
	AvoidColdStart *bool              `json:"avoid_cold_start,omitempty"`
	Candidates     []RoutingCandidate `json:"candidates"`
}

// AgentCardProfile is the public subset of a resolved profile.
type AgentCardProfile struct {
	AccountKind     string         `json:"account_kind"`
	Runtime         string         `json:"runtime"`
	Harness         string         `json:"harness"`
	Provider        string         `json:"provider"`
	Model           string         `json:"model"`
	Settings        map[string]any `json:"settings"`
	ProfileRevision int64          `json:"profile_revision"`
}

// AgentCard is public agent metadata (never includes base_url or credential_ref).
type AgentCard struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	TeamID  string            `json:"team_id"`
	LeadID  string            `json:"lead_id,omitempty"`
	Profile *AgentCardProfile `json:"profile,omitempty"`
}

// --- provider accounts ---

// ListProviderAccounts lists provider accounts.
func (c *Client) ListProviderAccounts(ctx context.Context) ([]ProviderAccount, error) {
	var out []ProviderAccount
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/catalog/accounts", url.Values{}, &out)
}

// CreateProviderAccount creates a provider account (agent:manage).
func (c *Client) CreateProviderAccount(ctx context.Context, req CreateProviderAccountRequest) (*ProviderAccount, error) {
	var out ProviderAccount
	return &out, c.do(ctx, http.MethodPost, "/v1/catalog/accounts", req, &out)
}

// GetProviderAccount returns the named account.
func (c *Client) GetProviderAccount(ctx context.Context, name string) (*ProviderAccount, error) {
	var out ProviderAccount
	return &out, c.do(ctx, http.MethodGet, "/v1/catalog/accounts/"+url.PathEscape(name), nil, &out)
}

// UpdateProviderAccount partially updates the named account (agent:manage).
func (c *Client) UpdateProviderAccount(ctx context.Context, name string, req UpdateProviderAccountRequest) (*ProviderAccount, error) {
	var out ProviderAccount
	return &out, c.do(ctx, http.MethodPatch, "/v1/catalog/accounts/"+url.PathEscape(name), req, &out)
}

// DeleteProviderAccount deletes the named account (agent:manage).
func (c *Client) DeleteProviderAccount(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/catalog/accounts/"+url.PathEscape(name), nil, nil)
}

// --- catalog models ---

// ListCatalogModels lists the discovered models of an account.
func (c *Client) ListCatalogModels(ctx context.Context, account string) (*CatalogModels, error) {
	return c.catalog(ctx, http.MethodGet, account, nil)
}

func (c *Client) catalog(ctx context.Context, method, account string, body any) (*CatalogModels, error) {
	var resp catalogwire.Response
	if err := c.do(ctx, method, "/v1/catalog/accounts/"+url.PathEscape(account)+"/models", body, &resp); err != nil {
		return nil, err
	}
	out := &CatalogModels{Account: resp.GetAccount(), Kind: resp.GetKind(), Added: int(resp.Added), Models: make([]DiscoveredModel, len(resp.Models))}
	for i, m := range resp.Models {
		d := &out.Models[i]
		d.ID, d.DisplayName, d.ContextWindow = m.GetId(), m.GetDisplayName(), m.GetContextWindow()
		d.CanonicalModel, d.AllotGroup, d.Features = m.GetCanonicalModel(), m.GetAllotGroup(), m.GetFeatures()
		d.Tier, d.Preset, d.Hidden = m.GetTier(), m.GetPreset(), m.GetHidden()
		if m.CatalogModel != nil {
			d.ContextWindowKnown = m.ContextWindow != nil
			d.MaxContextWindow, d.AutoCompactTokenLimit, d.EffectiveContextWindowPercent = m.MaxContextWindow, m.AutoCompactTokenLimit, m.EffectiveContextWindowPercent
		}
		if m.GetDefaultSettings() != nil {
			d.DefaultSettings = m.GetDefaultSettings().AsMap()
		}
		if m.GetSettings() != nil {
			d.Settings = m.GetSettings().AsMap()
		}
		if m.DiscoveredAt != nil {
			d.DiscoveredAt = *m.DiscoveredAt
		}
		if m.LastSeenAt != nil {
			d.LastSeenAt = *m.LastSeenAt
		}
		d.UnavailableSince = m.UnavailableSince
	}
	return out, nil
}

// PutCatalogModels adds discovered models to an account and replaces the
// metadata of those already known; it never removes a model.
func (c *Client) PutCatalogModels(ctx context.Context, account string, models []DiscoveredModelInput) (*CatalogModels, error) {
	return c.ReportCatalogModels(ctx, account, models, false)
}

// ReportCatalogModels is PutCatalogModels. With complete, models is the
// account's whole current list: every other model is marked unavailable (kept,
// not deleted). Only complete reports require a nonempty list.
func (c *Client) ReportCatalogModels(ctx context.Context, account string, models []DiscoveredModelInput, complete bool) (*CatalogModels, error) {
	body := &hivev1.PutCatalogModelsRequest{Complete: complete, Models: make([]*hivev1.DiscoveredModel, len(models))}
	for i, m := range models {
		d := &hivev1.DiscoveredModel{
			Id: m.ID, DisplayName: m.DisplayName, Features: m.Features,
			CanonicalModel: m.CanonicalModel, AllotGroup: m.AllotGroup,
			MaxContextWindow: m.MaxContextWindow, AutoCompactTokenLimit: m.AutoCompactTokenLimit,
			EffectiveContextWindowPercent: m.EffectiveContextWindowPercent,
		}
		if m.ContextWindowKnown || m.ContextWindow != 0 {
			d.ContextWindow = &m.ContextWindow
		}
		if len(m.DefaultSettings) > 0 {
			var err error
			d.DefaultSettings, err = structpb.NewStruct(m.DefaultSettings)
			if err != nil {
				return nil, err
			}
		}
		body.Models[i] = d
	}
	return c.catalog(ctx, http.MethodPut, account, catalogwire.Request{PutCatalogModelsRequest: body, Models: body.Models})
}

// --- credential inventory ---

// ListCredentials lists the available credential refs (agent:manage). An
// empty source lists every source.
func (c *Client) ListCredentials(ctx context.Context, source string) ([]CredentialRef, error) {
	params := url.Values{}
	if source != "" {
		params.Set("source", source)
	}
	var out struct {
		Credentials []CredentialRef `json:"credentials"`
	}
	err := c.doWithQuery(ctx, http.MethodGet, "/v1/catalog/credentials", params, &out)
	return out.Credentials, err
}

// ReplaceCredentials atomically replaces the credential refs of source
// (agent:manage). refs are bare names, never secret values; an empty refs
// clears the source.
func (c *Client) ReplaceCredentials(ctx context.Context, source string, refs []string) (*CredentialInventory, error) {
	if refs == nil {
		refs = []string{} // the API rejects null
	}
	body := struct {
		Source string   `json:"source"`
		Refs   []string `json:"refs"`
	}{source, refs}
	var out CredentialInventory
	return &out, c.do(ctx, http.MethodPut, "/v1/catalog/credentials", body, &out)
}

// --- presets ---

// ListModelPresets lists curated presets ordered by priority then name.
func (c *Client) ListModelPresets(ctx context.Context) ([]ModelPreset, error) {
	var out []ModelPreset
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/catalog/presets", url.Values{}, &out)
}

// CreateModelPreset creates a curated preset (agent:manage).
func (c *Client) CreateModelPreset(ctx context.Context, req CreateModelPresetRequest) (*ModelPreset, error) {
	var out ModelPreset
	return &out, c.do(ctx, http.MethodPost, "/v1/catalog/presets", req, &out)
}

// GetModelPreset returns the named preset.
func (c *Client) GetModelPreset(ctx context.Context, name string) (*ModelPreset, error) {
	var out ModelPreset
	return &out, c.do(ctx, http.MethodGet, "/v1/catalog/presets/"+url.PathEscape(name), nil, &out)
}

// UpdateModelPreset partially updates the named preset (agent:manage).
func (c *Client) UpdateModelPreset(ctx context.Context, name string, req UpdateModelPresetRequest) (*ModelPreset, error) {
	var out ModelPreset
	return &out, c.do(ctx, http.MethodPatch, "/v1/catalog/presets/"+url.PathEscape(name), req, &out)
}

// DeleteModelPreset deletes the named preset (agent:manage).
func (c *Client) DeleteModelPreset(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, "/v1/catalog/presets/"+url.PathEscape(name), nil, nil)
}

// --- profiles ---

// GetAgentProfile returns an agent's profile, team default and effective profile.
func (c *Client) GetAgentProfile(ctx context.Context, agentID string) (*AgentProfile, error) {
	var out AgentProfile
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agentID)+"/profile", nil, &out)
}

// ListAgentProfiles returns the profile of every agent the caller may read,
// optionally only those of teamID, in one request.
func (c *Client) ListAgentProfiles(ctx context.Context, teamID string) ([]AgentProfile, error) {
	params := url.Values{}
	if teamID != "" {
		params.Set("team_id", teamID)
	}
	var out []AgentProfile
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/agent-profiles", params, &out)
}

// SetAgentProfile replaces an agent's own profile.
func (c *Client) SetAgentProfile(ctx context.Context, agentID string, req SetProfileRequest) (*AgentProfile, error) {
	var out AgentProfile
	return &out, c.do(ctx, http.MethodPut, "/v1/agents/"+url.PathEscape(agentID)+"/profile", req, &out)
}

// DeleteAgentProfile removes an agent's own profile.
func (c *Client) DeleteAgentProfile(ctx context.Context, agentID string, applyImmediately bool) (*AgentProfile, error) {
	var out AgentProfile
	path := "/v1/agents/" + url.PathEscape(agentID) + "/profile?apply_immediately=" + strconv.FormatBool(applyImmediately)
	return &out, c.do(ctx, http.MethodDelete, path, nil, &out)
}

// GetTeamProfile returns a team's default profile.
func (c *Client) GetTeamProfile(ctx context.Context, teamID string) (*TeamProfile, error) {
	var out TeamProfile
	return &out, c.do(ctx, http.MethodGet, "/v1/teams/"+url.PathEscape(teamID)+"/profile", nil, &out)
}

// SetTeamProfile replaces a team's default profile (agent:manage).
func (c *Client) SetTeamProfile(ctx context.Context, teamID string, req SetProfileRequest) (*TeamProfile, error) {
	var out TeamProfile
	return &out, c.do(ctx, http.MethodPut, "/v1/teams/"+url.PathEscape(teamID)+"/profile", req, &out)
}

// DeleteTeamProfile removes a team's default profile (agent:manage).
func (c *Client) DeleteTeamProfile(ctx context.Context, teamID string, applyImmediately bool) (*TeamProfile, error) {
	var out TeamProfile
	path := "/v1/teams/" + url.PathEscape(teamID) + "/profile?apply_immediately=" + strconv.FormatBool(applyImmediately)
	return &out, c.do(ctx, http.MethodDelete, path, nil, &out)
}

// ResolveCandidates returns the policy-filtered, ordered routing candidates
// of an agent (profile:resolve or agent:manage).
func (c *Client) ResolveCandidates(ctx context.Context, req ResolveCandidatesRequest) (*RoutingCandidates, error) {
	var out RoutingCandidates
	return &out, c.do(ctx, http.MethodPost, "/v1/profiles/resolve-candidates", req, &out)
}

// GetAgentCard returns the public card of the agent with the given ID or name.
func (c *Client) GetAgentCard(ctx context.Context, handle string) (*AgentCard, error) {
	var out AgentCard
	return &out, c.do(ctx, http.MethodGet, "/v1/agents/by-identity/"+url.PathEscape(handle)+"/card", nil, &out)
}

// ModelIssue is a model that is no longer offered on an account and that an
// agent or a team uses.
type ModelIssue struct {
	ID          string `json:"id"`
	Account     string `json:"account"`
	Model       string `json:"model"`
	DisplayName string `json:"display_name,omitempty"`
	// Reason is "unavailable" (gone from the provider's list) or "hidden" (by
	// an admin).
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
	// URL is the filtered list in Hive's pages (only when Hive knows its
	// public address).
	URL    string            `json:"url,omitempty"`
	Teams  []ModelIssueTeam  `json:"teams"`
	Agents []ModelIssueAgent `json:"agents"`
}

// ModelIssueTeam is a team whose default profile uses the model.
type ModelIssueTeam struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	InheritingAgents int    `json:"inheriting_agents"`
}

// ModelIssueAgent is an agent whose own profile selects the model.
type ModelIssueAgent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	TeamID string `json:"team_id"`
}

// ListModelIssues returns the models in use that are no longer offered, for
// the teams the caller may read.
func (c *Client) ListModelIssues(ctx context.Context) ([]ModelIssue, error) {
	var out struct {
		Issues []ModelIssue `json:"issues"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/model-issues", nil, &out); err != nil {
		return nil, err
	}
	return out.Issues, nil
}
