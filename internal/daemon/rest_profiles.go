// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/client/catalogwire"
	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Catalog bounds.
const (
	// MaxDiscoveredModelsPerRequest caps one PUT .../models body.
	MaxDiscoveredModelsPerRequest = 200
	// MaxDiscoveredModelsPerAccount caps the catalog size of one account.
	MaxDiscoveredModelsPerAccount = 1000
	defaultModelPresetPriority    = 100
)

// --- types ---

type providerAccountResponse struct {
	Name          string    `json:"name" doc:"Unique account handle"`
	Kind          string    `json:"kind" doc:"Account kind (claude-acp, agy-acp, github-copilot, anthropic-api, google-api, openai-compatible, openai-chatgpt, or a custom kind)"`
	BaseURL       string    `json:"base_url,omitempty" doc:"Provider base URL (admins only)"`
	CredentialRef string    `json:"credential_ref,omitempty" doc:"Bare credential name resolved by the runtime (admins only)"`
	Runtime       string    `json:"runtime" doc:"Effective runtime"`
	Harness       string    `json:"harness" doc:"Effective harness"`
	Provider      string    `json:"provider" doc:"Effective provider"`
	Description   string    `json:"description,omitempty" doc:"Free-form description"`
	Tier          string    `json:"tier" doc:"Routing tier: subscription or overflow" enum:"subscription,overflow"`
	Routable      bool      `json:"routable" doc:"Whether the account is a candidate in dynamic routing (pinned profiles work either way)"`
	AllotProvider string    `json:"allot_provider" doc:"Effective Allot provider slug (explicit, or derived from the kind)"`
	AllotAccount  string    `json:"allot_account" doc:"Effective Allot fleet account slug (explicit, or the account name)"`
	Keeper        string    `json:"keeper,omitempty" doc:"Principal that may act as the sign-in keeper (openai-chatgpt, anthropic-api, google-api, openai-compatible: keeps the sign-in; claude-acp: reports and reads the models; admins only)"`
	CreatedAt     time.Time `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt     time.Time `json:"updated_at" doc:"Last update timestamp"`
}

type ProviderAccountOutput struct {
	Body providerAccountResponse
}

type ProviderAccountListOutput struct {
	Body []providerAccountResponse
}

type AccountPathInput struct {
	Account string `path:"account" doc:"Provider account name"`
}

type CreateProviderAccountInput struct {
	Body struct {
		Name          string `json:"name" doc:"Unique account handle (^[a-z0-9][a-z0-9._-]*$)" minLength:"1" maxLength:"64"`
		Kind          string `json:"kind" doc:"Account kind" minLength:"1" maxLength:"64"`
		BaseURL       string `json:"base_url,omitempty" doc:"http(s) base URL; required for openai-compatible, refused for openai-chatgpt"`
		CredentialRef string `json:"credential_ref,omitempty" doc:"Bare credential name (never a raw key); optional for agy-acp, github-copilot and openai-compatible; default for openai-chatgpt: the account name"`
		Runtime       string `json:"runtime,omitempty" doc:"Runtime override (required for custom kinds, refused for openai-chatgpt)"`
		Harness       string `json:"harness,omitempty" doc:"Harness override (required for custom kinds, refused for openai-chatgpt)"`
		Provider      string `json:"provider,omitempty" doc:"Provider override (required for custom kinds, refused for openai-chatgpt)"`
		Description   string `json:"description,omitempty" doc:"Free-form description"`
		Tier          string `json:"tier,omitempty" doc:"Routing tier: subscription (default) or overflow (alias: api)"`
		Routable      *bool  `json:"routable,omitempty" doc:"Candidate in dynamic routing (default true)"`
		AllotProvider string `json:"allot_provider,omitempty" doc:"Allot provider slug (default derived from the kind: claude-acp -> claude, agy-acp -> agy, otherwise the kind)"`
		AllotAccount  string `json:"allot_account,omitempty" doc:"Allot fleet account slug (default: the account name)"`
		Keeper        string `json:"keeper,omitempty" doc:"Canonical name of the one principal that may act as the sign-in keeper (openai-chatgpt, anthropic-api, google-api, openai-compatible; only openai-chatgpt defaults to the configured default keeper)" maxLength:"256"`
	}
}

type UpdateProviderAccountInput struct {
	Account string `path:"account" doc:"Provider account name"`
	Body    struct {
		Kind          *string `json:"kind,omitempty" doc:"Account kind"`
		BaseURL       *string `json:"base_url,omitempty" doc:"http(s) base URL (empty clears)"`
		CredentialRef *string `json:"credential_ref,omitempty" doc:"Bare credential name (empty clears)"`
		Runtime       *string `json:"runtime,omitempty" doc:"Runtime override"`
		Harness       *string `json:"harness,omitempty" doc:"Harness override"`
		Provider      *string `json:"provider,omitempty" doc:"Provider override"`
		Description   *string `json:"description,omitempty" doc:"Free-form description"`
		Tier          *string `json:"tier,omitempty" doc:"Routing tier: subscription or overflow (alias: api)"`
		Routable      *bool   `json:"routable,omitempty" doc:"Candidate in dynamic routing"`
		AllotProvider *string `json:"allot_provider,omitempty" doc:"Allot provider slug (empty restores the kind default)"`
		AllotAccount  *string `json:"allot_account,omitempty" doc:"Allot fleet account slug (empty restores the account name)"`
		Keeper        *string `json:"keeper,omitempty" doc:"Keeper principal (openai-chatgpt, anthropic-api, google-api, openai-compatible, claude-acp; empty clears). Changing the keeper or the kind deletes the sign-in" maxLength:"256"`
	}
}

type modelPresetResponse struct {
	Name            string         `json:"name" doc:"Unique preset name"`
	ProviderPattern string         `json:"provider_pattern" doc:"Provider glob(s), | separated"`
	ModelPattern    string         `json:"model_pattern" doc:"Model glob(s), | separated"`
	Priority        int            `json:"priority" doc:"Match priority (lower wins)"`
	Settings        map[string]any `json:"settings" doc:"Settings applied to matching models"`
	Description     string         `json:"description,omitempty" doc:"Free-form description"`
	Hidden          bool           `json:"hidden" doc:"Models this preset matches are hidden: not offered, resolved or newly selectable (any matching hidden preset hides, whatever the priorities)"`
	Tier            string         `json:"tier,omitempty" enum:"frontier,standard,basic" doc:"Tier of the models this preset matches; unset counts as standard"`
	CreatedAt       time.Time      `json:"created_at" doc:"Creation timestamp"`
	UpdatedAt       time.Time      `json:"updated_at" doc:"Last update timestamp"`
}

type ModelPresetOutput struct {
	Body modelPresetResponse
}

type ModelPresetListOutput struct {
	Body []modelPresetResponse
}

type PresetPathInput struct {
	Name string `path:"name" doc:"Model preset name"`
}

type CreateModelPresetInput struct {
	Body struct {
		Name            string         `json:"name" doc:"Unique preset name" minLength:"1" maxLength:"64"`
		ProviderPattern string         `json:"provider_pattern,omitempty" doc:"Provider glob(s)"`
		ModelPattern    string         `json:"model_pattern,omitempty" doc:"Model glob(s)"`
		Priority        *int           `json:"priority,omitempty" doc:"Match priority (default 100)"`
		Settings        map[string]any `json:"settings,omitempty" doc:"Settings (context_window, temperature, top_p, echo_reasoning_content, extra_body, ...)"`
		Description     string         `json:"description,omitempty" doc:"Free-form description"`
		Hidden          bool           `json:"hidden,omitempty" doc:"Hide the models this preset matches"`
		Tier            string         `json:"tier,omitempty" enum:"frontier,standard,basic" doc:"Tier of the models this preset matches (default: unset, counts as standard). Decides how much memory loads at start."`
	}
}

type UpdateModelPresetInput struct {
	Name string `path:"name" doc:"Model preset name"`
	Body struct {
		ProviderPattern *string        `json:"provider_pattern,omitempty" doc:"Provider glob(s)"`
		ModelPattern    *string        `json:"model_pattern,omitempty" doc:"Model glob(s)"`
		Priority        *int           `json:"priority,omitempty" doc:"Match priority"`
		Settings        map[string]any `json:"settings,omitempty" doc:"Replacement settings"`
		Description     *string        `json:"description,omitempty" doc:"Free-form description"`
		Hidden          *bool          `json:"hidden,omitempty" doc:"Hide (or show again) the models this preset matches"`
		Tier            *string        `json:"tier,omitempty" doc:"Tier (frontier, standard or basic) of the models this preset matches; empty clears it (counts as standard)"`
	}
}

type catalogResponse struct{ catalogwire.Response }

func (catalogResponse) Schema(r huma.Registry) *huma.Schema {
	return huma.SchemaFromType(r, reflect.TypeFor[client.CatalogModels]())
}

type CatalogModelsOutput struct{ Body catalogResponse }

// Keep Huma's bounds and open settings schema; the actual body decodes
// directly into the generated request (including google.protobuf.Struct).
type catalogRequest hivev1.PutCatalogModelsRequest

func (*catalogRequest) Schema(r huma.Registry) *huma.Schema {
	return huma.SchemaFromType(r, reflect.TypeFor[catalogRequestSchema]())
}

type discoveredModelInput struct {
	ID                            string         `json:"id" doc:"Model ID" minLength:"1" maxLength:"256"`
	DisplayName                   string         `json:"display_name,omitempty" doc:"Display name" maxLength:"256"`
	ContextWindow                 *int64         `json:"context_window,omitempty" minimum:"0"`
	MaxContextWindow              *int64         `json:"max_context_window,omitempty" minimum:"1"`
	AutoCompactTokenLimit         *int64         `json:"auto_compact_token_limit,omitempty" minimum:"0"`
	EffectiveContextWindowPercent *int32         `json:"effective_context_window_percent,omitempty" minimum:"1" maximum:"100"`
	DefaultSettings               map[string]any `json:"default_settings,omitempty" doc:"Provider-reported defaults, e.g. max_output_tokens, temperature, extra_body. context_window is top-level only."`
	Features                      []string       `json:"features,omitempty" doc:"Capability slugs, e.g. vision" maxItems:"32"`
	CanonicalModel                string         `json:"canonical_model,omitempty" doc:"Canonical (logical) model ID served by this native ID; kept when omitted on refresh" maxLength:"256"`
	AllotGroup                    string         `json:"allot_group,omitempty" doc:"Allot quota group (e.g. 3p, gemini); kept when omitted on refresh" maxLength:"64"`
}

type PutCatalogModelsInput struct {
	Account string `path:"account" doc:"Provider account name"`
	Body    catalogRequest
}

type catalogRequestSchema struct {
	Models   []discoveredModelInput `json:"models" doc:"Models to report (metadata of existing IDs is replaced)" maxItems:"200"`
	Complete bool                   `json:"complete,omitempty" doc:"The models are the account's whole current list: every other model of the account is marked unavailable (kept, not deleted). Refused (422) with an empty list"`
}

type credentialRefResponse struct {
	Source     string    `json:"source" doc:"Where runtimes resolve the ref" enum:"secret,auth_share"`
	Ref        string    `json:"ref" doc:"Bare credential name (usable as credential_ref)"`
	LastSeenAt time.Time `json:"last_seen_at" doc:"Last sync that reported the ref"`
}

type ListCredentialsInput struct {
	Source string `query:"source" doc:"Only this source (default: all)" enum:"secret,auth_share"`
}

type CredentialListOutput struct {
	Body struct {
		Credentials []credentialRefResponse `json:"credentials" doc:"Entries ordered by source, then ref"`
	}
}

type PutCredentialsInput struct {
	Body struct {
		Source string `json:"source" doc:"secret (API key files) or auth_share (ACP/OAuth directories)" enum:"secret,auth_share"`
		// The item limit and format are checked in the domain layer, not by
		// the schema, whose errors echo the offending values.
		Refs []string `json:"refs" nullable:"false" doc:"Complete list of bare credential names (^[a-z0-9][a-z0-9._-]*$, at most 500), never secret values; empty clears the source"`
	}
}

type PutCredentialsOutput struct {
	Body struct {
		Source      string                  `json:"source" doc:"Replaced source"`
		Credentials []credentialRefResponse `json:"credentials" doc:"New entries of the source, ordered by ref"`
	}
}

type effectiveProfileResponse struct {
	ModelContext             *hivev1.ModelContextMetadata `json:"model_context,omitempty"`
	ModelUnavailable         bool                         `json:"model_unavailable,omitempty" doc:"The model was retired on the account (a complete report left it out): choose another"`
	Account                  string                       `json:"account"`
	AccountKind              string                       `json:"account_kind"`
	Runtime                  string                       `json:"runtime"`
	Harness                  string                       `json:"harness"`
	Provider                 string                       `json:"provider"`
	Model                    string                       `json:"model"`
	Preset                   string                       `json:"preset,omitempty" doc:"Applied curated preset"`
	BaseURL                  string                       `json:"base_url,omitempty" doc:"Admins only"`
	CredentialRef            string                       `json:"credential_ref,omitempty" doc:"Admins only"`
	Settings                 map[string]any               `json:"settings"`
	ProfileRevision          int64                        `json:"profile_revision"`
	RestartRequestedRevision int64                        `json:"restart_requested_revision"`
	AllotProvider            string                       `json:"allot_provider,omitempty" doc:"Effective Allot provider slug of the account"`
	AllotAccount             string                       `json:"allot_account,omitempty" doc:"Effective Allot fleet account slug of the account"`
	AppliedProfileRevision   *int64                       `json:"applied_profile_revision,omitempty" doc:"Profile revision the agent's runtime last reported (or Hive last verified) running; absent when unknown. Below profile_revision the agent has not picked up the latest change yet"`
	AppliedRuntime           string                       `json:"applied_runtime,omitempty" doc:"Runtime the agent last reported running"`
	AppliedHarness           string                       `json:"applied_harness,omitempty" doc:"ACP harness the agent last reported running"`
	AppliedModel             string                       `json:"applied_model,omitempty" doc:"Model the agent last reported running"`
	AppliedAt                *time.Time                   `json:"applied_at,omitempty" doc:"When the applied state was last recorded"`
}

type profileSpecResponse struct {
	Account  string         `json:"account,omitempty" doc:"Selected provider account"`
	Preset   string         `json:"preset,omitempty" doc:"Explicit preset (empty = auto-match)"`
	Model    string         `json:"model,omitempty" doc:"Model ID (free text)"`
	Settings map[string]any `json:"settings" doc:"Setting overrides"`
	RoutingFields
	UpdatedBy string    `json:"updated_by,omitempty" doc:"Principal of the last save"`
	UpdatedAt time.Time `json:"updated_at" doc:"Last save"`
}

type agentProfileResponse struct {
	AgentID           string                    `json:"agent_id"`
	TeamID            string                    `json:"team_id"`
	Profile           *profileSpecResponse      `json:"profile,omitempty" doc:"The agent's own profile; absent when it only inherits"`
	TeamDefault       *profileSpecResponse      `json:"team_default,omitempty" doc:"The team default profile, if any"`
	Effective         *effectiveProfileResponse `json:"effective,omitempty" doc:"Resolved effective profile; absent when none resolves"`
	Warnings          []string                  `json:"warnings,omitempty" doc:"Advisory notes on a change saved without apply_immediately that the running agent cannot pick up at its next turn (runtime or ACP harness change Hive could not replace by itself, unmounted credential_ref)"`
	AutoSwitchOffList bool                      `json:"auto_switch_off_list,omitempty" doc:"Auto switch is on, but the effective account is not in auto_switch.accounts: a switch would move the agent back to a listed account. Turn auto switch off or add the account"`
	// ReplacementQueued and PendingReason answer saves only.
	ReplacementQueued bool     `json:"replacement_queued,omitempty" doc:"Save answers only: the change needs a new image (runtime or ACP harness change) and Hive queued a graceful replacement by itself. An awake agent restarts on the new image after its current turn; a sleeping one is switched without waking and starts on it at its next wake (not verified until it reports). Follow it in GET /v1/agents/{id}/replacements"`
	PendingReason     string   `json:"pending_reason,omitempty" doc:"Save answers only: the change needs a new image, but Hive did not queue a replacement; why it waits (no VM of its own, switched off, no Nexus, run by Flow's local runtime, or the queueing failed). With apply_immediately, for an agent that Flow's local runtime runs: why it was not restarted, or why the restart could not be confirmed. Absent when the agent cannot switch at all: warnings then name its host limit"`
	RuntimeSwitchable bool     `json:"runtime_switchable" doc:"Hive can replace the agent with a new image (it has a nexus_vm_id and Nexus is configured, or Flow's local runtime runs it), so it can switch to any runtime. When false, only the runtimes in served_runtimes can take effect; a change to another runtime is refused with apply_immediately (422) and warned about otherwise. An agent that never reported what it runs (no served_runtimes) is not refused: its first start picks the profile up"`
	ServedRuntimes    []string `json:"served_runtimes,omitempty" doc:"Runtimes the agent's running image serves, from its last applied-profile report (runtimes, or only its runtime for older runners); absent when unknown"`
}

type AgentProfileOutput struct {
	Body agentProfileResponse
}

type GetAgentProfileInput struct {
	ID             string `path:"id" doc:"Agent ID"`
	ObserveApplied bool   `query:"observe_applied" doc:"When the stored applied_profile_revision is missing or below profile_revision, ask the agent's running VM once (adjutant drain --status, bounded) and record what it reports. For single-agent inspection of older Adjutant releases; needs Nexus and a nexus_vm_id, else ignored"`
}

type ListAgentProfilesInput struct {
	TeamID string `query:"team_id" doc:"Only the agents of this team"`
}

type AgentProfileListOutput struct {
	Body []agentProfileResponse
}

type teamProfileResponse struct {
	TeamID  string               `json:"team_id"`
	Profile *profileSpecResponse `json:"profile,omitempty"`
	// ModelUnavailable is set when the default profile's model is no longer
	// offered on its account (a complete report left it out, or it is hidden).
	ModelUnavailable bool     `json:"model_unavailable,omitempty" doc:"The default profile's model is no longer offered on its account: choose another"`
	Warnings         []string `json:"warnings,omitempty" doc:"Advisory warnings of the save; with apply_immediately also the agents that Flow's local runtime could not restart, and why"`
	// HeldAgents lists the agents that a change with apply_immediately did
	// not restart because of a hold.
	HeldAgents []heldAgentResponse `json:"held_agents,omitempty" doc:"With apply_immediately: team agents that were not restarted because Flow or Nexus holds them, or because the Flow hold lookup failed. Their profile revision moved, but nothing was queued for them; a later change or their next start picks the profile up"`
}

// heldAgentResponse is an agent that a change fanning out to many agents left
// alone because of a hold.
type heldAgentResponse struct {
	AgentID   string `json:"agent_id"`
	AgentName string `json:"agent_name,omitempty"`
	HoldCheck string `json:"hold_check" enum:"held,nexus_held,unavailable" doc:"held (Flow), nexus_held (Nexus) or unavailable (the Flow hold lookup failed, so Hive could not tell)"`
	HoldID    string `json:"hold_id,omitempty" doc:"The hold's ID, when known"`
	Detail    string `json:"detail,omitempty"`
}

func heldAgentsToResponse(skips []domain.HoldSkip) []heldAgentResponse {
	var out []heldAgentResponse
	for _, sk := range skips {
		out = append(out, heldAgentResponse{AgentID: sk.AgentID, AgentName: sk.AgentName, HoldCheck: sk.Check, HoldID: sk.HoldID, Detail: sk.Detail})
	}
	return out
}

type TeamProfileOutput struct {
	Body teamProfileResponse
}

type profileSpecInput struct {
	Account  string         `json:"account,omitempty" doc:"Existing provider account name"`
	Preset   string         `json:"preset,omitempty" doc:"Existing preset name (empty = auto-match)"`
	Model    string         `json:"model,omitempty" doc:"Model ID; free text allowed"`
	Settings map[string]any `json:"settings,omitempty" doc:"Setting overrides; null clears an inherited key. A value that the resolved account's kind does not support is refused"`
	RoutingFields
	ApplyImmediately bool `json:"apply_immediately,omitempty" doc:"Request a runtime restart (bumps restart_requested_revision) and, when the agent has a nexus_vm_id and Nexus is configured, queue its replacement. Refused (422) when the agent's running VM reports that the resolved credential_ref is not mounted, unless Hive can attach the login folder during the restart (--nexus-auth-share). Without it the change is staged: running agents pick up compatible same-runtime model, settings and mounted-credential changes at their next turn. A runtime change or a different ACP harness needs a new image: for an agent with a VM of its own Hive then queues a graceful replacement by itself (replacement_queued; a sleeping agent is switched while asleep), otherwise the change waits (pending_reason). An unmounted credential_ref still returns warnings"`
}

type PutAgentProfileInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body profileSpecInput
}

type PutTeamProfileInput struct {
	ID   string `path:"id" doc:"Team ID"`
	Body profileSpecInput
}

type DeleteProfileInput struct {
	ID               string `path:"id" doc:"Agent or team ID"`
	ApplyImmediately bool   `query:"apply_immediately" doc:"Request a runtime restart. Without it the change is staged for the agent's next turn (see PUT)"`
}

type appliedProfileResponse struct {
	AgentID                string    `json:"agent_id"`
	AppliedProfileRevision int64     `json:"applied_profile_revision" doc:"Recorded applied profile revision"`
	AppliedRuntime         string    `json:"applied_runtime,omitempty"`
	AppliedHarness         string    `json:"applied_harness,omitempty"`
	AppliedModel           string    `json:"applied_model,omitempty"`
	AppliedAt              time.Time `json:"applied_at"`
	ProfileRevision        int64     `json:"profile_revision" doc:"The agent's current profile revision in Hive"`
	InSync                 bool      `json:"in_sync" doc:"applied_profile_revision >= profile_revision"`
}

// PutAppliedProfileInput reads a workfort.hive.v1 ReportAppliedProfileRequest.
type PutAppliedProfileInput struct {
	Body appliedProfileBody
}

type appliedProfileBody struct {
	protoBody[hivev1.ReportAppliedProfileRequest, *hivev1.ReportAppliedProfileRequest]
	// Runtimes is the optional runtimes list (#infrastructure#6728), read
	// beside the Proto message until workfort.hive.v1 carries it.
	Runtimes []string
}

// MaxReportedRuntimes bounds the runtimes an applied-profile report lists.
const MaxReportedRuntimes = 16

func (b *appliedProfileBody) UnmarshalJSON(data []byte) error {
	if err := b.protoBody.UnmarshalJSON(data); err != nil {
		return err
	}
	var extra struct {
		Runtimes []string `json:"runtimes"`
	}
	if err := json.Unmarshal(data, &extra); err != nil {
		return fmt.Errorf("runtimes: %w", err)
	}
	b.Runtimes = extra.Runtimes
	return nil
}

// validRuntimes checks the reported runtimes and drops duplicates.
func validRuntimes(in []string) ([]string, error) {
	if len(in) > MaxReportedRuntimes {
		return nil, fmt.Errorf("at most %d runtimes", MaxReportedRuntimes)
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range in {
		if !runtimeNameRe.MatchString(r) {
			return nil, fmt.Errorf("runtime names are 1 to 128 lowercase letters, digits, '.', '_' and '-'")
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out, nil
}

var runtimeNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

func (appliedProfileBody) Schema(huma.Registry) *huma.Schema {
	s := maxLengths(protoSchema(&hivev1.ReportAppliedProfileRequest{}), map[string]int{"runtime": 128, "harness": 128, "model": 256})
	s.Required = []string{"applied_profile_revision"}
	s.Properties["applied_profile_revision"].Description = "Profile revision the runtime booted or reloaded with (0: no profile)"
	s.Properties["runtime"].Description = "Runtime the runner actually runs"
	s.Properties["harness"].Description = "ACP harness the runner actually runs"
	s.Properties["model"].Description = "Model the runner actually uses"
	maxName, maxItems := 128, MaxReportedRuntimes
	s.Properties["runtimes"] = &huma.Schema{
		Type: huma.TypeArray, Items: &huma.Schema{Type: huma.TypeString, MaxLength: &maxName}, MaxItems: &maxItems,
		Description: "Optional: every runtime the runner's image serves (adjutant-acp, adjutant-native). Missing: it serves only runtime. Hive lets an agent without a replacement route switch only to these",
	}
	return s
}

type AppliedProfileOutput struct {
	Body appliedProfileResponse
}

type cardProfileResponse struct {
	AccountKind     string         `json:"account_kind"`
	Runtime         string         `json:"runtime"`
	Harness         string         `json:"harness"`
	Provider        string         `json:"provider"`
	Model           string         `json:"model"`
	Settings        map[string]any `json:"settings"`
	ProfileRevision int64          `json:"profile_revision"`
}

type agentCardResponse struct {
	ID      string               `json:"id"`
	Name    string               `json:"name"`
	TeamID  string               `json:"team_id"`
	LeadID  string               `json:"lead_id,omitempty"`
	Profile *cardProfileResponse `json:"profile,omitempty" doc:"Resolved effective profile (never includes base_url or credential_ref)"`
}

type AgentCardOutput struct {
	Body agentCardResponse
}

type HandlePathInput struct {
	Handle string `path:"handle" doc:"Agent ID or name"`
}

// RoutingFields is the optional routing policy of a profile. Unset fields
// inherit from the team default.
type RoutingFields struct {
	CanonicalModel  string   `json:"canonical_model,omitempty" doc:"Canonical model to route to dynamically (enables multi-account candidate resolution)"`
	Strategy        string   `json:"strategy,omitempty" doc:"Allot strategy: drain_soonest_reset (default), sequential or balance"`
	AvoidColdStart  *bool    `json:"avoid_cold_start,omitempty" doc:"Passed to Allot verbatim; unset lets Allot apply its default"`
	AllowedAccounts []string `json:"allowed_accounts,omitempty" doc:"Ordered allowlist of account names (also the preference order)" maxItems:"64"`
	DeniedAccounts  []string `json:"denied_accounts,omitempty" doc:"Accounts that are never candidates" maxItems:"64"`
	AllowOverflow   *bool    `json:"allow_overflow,omitempty" doc:"Admit overflow-tier accounts (default false)"`
	// AutoSwitch is agent profiles only; a team default with it is refused.
	AutoSwitch *domain.AutoSwitch `json:"auto_switch,omitempty" doc:"Auto switch (agent profile only): lets Flow move the agent to another account by itself when an account resets. {enabled, accounts: [{account, model?}]}, best first. Default off. Saving it never restarts the agent and does not change profile_revision. Omitted on a PUT: the current setting stays; send enabled=false to turn it off"`
}

func routingToFields(p domain.RoutingPolicy) RoutingFields {
	return RoutingFields{
		CanonicalModel: p.CanonicalModel, Strategy: p.Strategy, AvoidColdStart: p.AvoidColdStart,
		AllowedAccounts: p.AllowedAccounts, DeniedAccounts: p.DeniedAccounts, AllowOverflow: p.AllowOverflow,
		AutoSwitch: p.AutoSwitch.Clone(),
	}
}

func (f RoutingFields) policy() domain.RoutingPolicy {
	return domain.RoutingPolicy{
		CanonicalModel: f.CanonicalModel, Strategy: f.Strategy, AvoidColdStart: f.AvoidColdStart,
		AllowedAccounts: f.AllowedAccounts, DeniedAccounts: f.DeniedAccounts, AllowOverflow: f.AllowOverflow,
		AutoSwitch: f.AutoSwitch.Clone(),
	}
}

// ResolveCandidatesInput reads a workfort.hive.v1 ResolveCandidatesRequest.
type ResolveCandidatesInput struct {
	Body resolveCandidatesBody
}

type resolveCandidatesBody struct {
	protoBody[hivev1.ResolveCandidatesRequest, *hivev1.ResolveCandidatesRequest]
}

func (resolveCandidatesBody) Schema(huma.Registry) *huma.Schema {
	s := maxLengths(requireProps(protoSchema(&hivev1.ResolveCandidatesRequest{}), "agent"), map[string]int{"model": 256})
	s.Properties["agent"].Description = "Agent ID or identity handle"
	s.Properties["model"].Description = "Canonical model override (e.g. per work item); default: the profile's canonical_model"
	return s
}

type candidateAllotResponse struct {
	Provider string `json:"provider" doc:"Allot provider slug"`
	Account  string `json:"account" doc:"Allot fleet account slug"`
	Group    string `json:"group" doc:"Allot quota group (empty = none)"`
}

// candidateProfileResponse is the ResolvedProfile provisioning shape without
// revisions, passed verbatim as the dispatch profile.
type candidateProfileResponse struct {
	ModelContext  *hivev1.ModelContextMetadata `json:"model_context,omitempty"`
	Account       string                       `json:"account"`
	AccountKind   string                       `json:"account_kind"`
	Runtime       string                       `json:"runtime"`
	Harness       string                       `json:"harness"`
	Provider      string                       `json:"provider"`
	Model         string                       `json:"model" doc:"Native model ID on the account"`
	BaseURL       string                       `json:"base_url"`
	CredentialRef string                       `json:"credential_ref"`
	Settings      map[string]any               `json:"settings"`
	AllotProvider string                       `json:"allot_provider,omitempty" doc:"Effective Allot provider slug of the account"`
	AllotAccount  string                       `json:"allot_account,omitempty" doc:"Effective Allot fleet account slug of the account"`
}

type routingCandidateResponse struct {
	ID               string                   `json:"id" doc:"Stable opaque ID: <account>:<native model id>"`
	Tier             string                   `json:"tier" enum:"subscription,overflow"`
	CredentialSource string                   `json:"credential_source" doc:"auth_share, secret, or empty when the kind does not tell"`
	CredentialShare  string                   `json:"credential_share" doc:"Nexus share the runtime mounts for this account's credential: <nexus-auth-share>/<credential_ref> for auth_share accounts (the share named credential_ref when Hive has no --nexus-auth-share); empty for secret and unknown sources"`
	Allot            candidateAllotResponse   `json:"allot"`
	Profile          candidateProfileResponse `json:"profile"`
}

type ResolveCandidatesOutput struct {
	Body struct {
		AgentID        string                     `json:"agent_id"`
		CanonicalModel string                     `json:"canonical_model" doc:"Routed canonical model (the pinned model when no routing policy applies)"`
		Strategy       string                     `json:"strategy"`
		AvoidColdStart *bool                      `json:"avoid_cold_start,omitempty" doc:"Present only when the profile sets it"`
		Candidates     []routingCandidateResponse `json:"candidates" doc:"Policy-filtered candidates: subscription before overflow, then allowed_accounts order, then account name"`
	}
}

// --- converters ---

func accountToResponse(a *domain.ProviderAccount, reveal bool) providerAccountResponse {
	runtime, harness, provider := a.Effective()
	r := providerAccountResponse{
		Name: a.Name, Kind: a.Kind, Runtime: runtime, Harness: harness, Provider: provider,
		Description: a.Description, Tier: a.EffectiveTier(), Routable: a.Routable,
		AllotProvider: a.EffectiveAllotProvider(), AllotAccount: a.EffectiveAllotAccount(),
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
	if reveal {
		r.BaseURL, r.CredentialRef, r.Keeper = a.BaseURL, a.CredentialRef, a.Keeper
	}
	return r
}

func credentialsToResponse(entries []*domain.CredentialRefEntry) []credentialRefResponse {
	out := make([]credentialRefResponse, len(entries))
	for i, e := range entries {
		out[i] = credentialRefResponse{Source: e.Source, Ref: e.Ref, LastSeenAt: e.LastSeenAt}
	}
	return out
}

func presetToResponse(p *domain.ModelPreset) modelPresetResponse {
	settings := p.Settings
	if settings == nil {
		settings = map[string]any{}
	}
	return modelPresetResponse{
		Name: p.Name, ProviderPattern: p.ProviderPattern, ModelPattern: p.ModelPattern,
		Priority: p.Priority, Settings: settings, Description: p.Description, Hidden: p.Hidden, Tier: string(p.Tier),
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

func specToResponse(s *domain.ProfileSpec) *profileSpecResponse {
	if s == nil {
		return nil
	}
	settings := s.Settings
	if settings == nil {
		settings = map[string]any{}
	}
	return &profileSpecResponse{
		Account: s.Account, Preset: s.Preset, Model: s.Model, Settings: settings,
		RoutingFields: routingToFields(s.Routing),
		UpdatedBy:     s.UpdatedBy, UpdatedAt: s.UpdatedAt,
	}
}

func effectiveToResponse(r *domain.ResolvedProfile, reveal bool) *effectiveProfileResponse {
	if r == nil {
		return nil
	}
	out := &effectiveProfileResponse{
		Account: r.Account, AccountKind: r.AccountKind, Runtime: r.Runtime, Harness: r.Harness,
		ModelContext: modelContextProto(r.ModelContext), Provider: r.Provider, Model: r.Model, Preset: r.Preset, Settings: r.Settings,
		ProfileRevision: r.ProfileRevision, RestartRequestedRevision: r.RestartRequestedRevision,
		AllotProvider: r.AllotProvider, AllotAccount: r.AllotAccount,
	}
	if reveal {
		out.BaseURL, out.CredentialRef = r.BaseURL, r.CredentialRef
	}
	return out
}

// withApplied adds the applied state a (nil: unknown) to out.
func withApplied(out *effectiveProfileResponse, a *domain.AppliedProfile) {
	if out == nil || a == nil {
		return
	}
	rev := a.Revision
	out.AppliedProfileRevision = &rev
	out.AppliedRuntime, out.AppliedHarness, out.AppliedModel = a.Runtime, a.Harness, a.Model
	out.AppliedAt = timePtr(a.AppliedAt)
}

func specFromInput(in profileSpecInput, updatedBy string) domain.ProfileSpec {
	return domain.ProfileSpec{
		Account: in.Account, Preset: in.Preset, Model: in.Model,
		Settings: in.Settings, Routing: in.policy(), UpdatedBy: updatedBy,
	}
}

// --- authz helpers ---

// callerName returns the canonical name of the authenticated caller.
func callerName(ctx context.Context) string {
	if id, ok := hiveauth.IdentityFromContext(ctx); ok {
		return id.CanonicalName()
	}
	return ""
}

// callerActor is the authenticated caller, as recorded in document revisions.
func callerActor(ctx context.Context) domain.Actor {
	return domain.ActorNamed(callerName(ctx))
}

// callerAgent returns the agent record of the authenticated caller, or nil
// when the caller is not a registered agent.
// OIDC callers are humans and never resolve to an agent row, even when an
// agent shares their name.
func callerAgent(ctx context.Context, store domain.Store) *domain.Agent {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || id.AuthMethod == "oidc" {
		return nil
	}
	name := id.CanonicalName()
	if name == "" {
		return nil
	}
	a, err := store.GetAgent(ctx, name)
	if err != nil {
		return nil
	}
	return a
}

// authorizeAnyTeam checks capabilities globally first, then against the
// caller's own team so team:"self" rules apply to non-team-specific reads.
func authorizeAnyTeam(ctx context.Context, store domain.Store, authz *AuthzService, caps ...string) error {
	err := authz.AuthorizeRESTAny(ctx, "", caps...)
	if err == nil {
		return nil
	}
	if a := callerAgent(ctx, store); a != nil && a.TeamID != "" {
		if err2 := authz.AuthorizeRESTAny(ctx, a.TeamID, caps...); err2 == nil {
			return nil
		}
	}
	return err
}

// isProfileAdmin reports whether the caller holds agent:manage on teamID
// (or globally when teamID is empty).
func isProfileAdmin(ctx context.Context, authz *AuthzService, teamID string) bool {
	return authz.AuthorizeREST(ctx, "agent:manage", teamID) == nil
}

// refuseSelf refuses when the caller is the target agent, whatever its
// permissions: an agent must not change or restart its own container. It
// compares resolved agent IDs; callers that are not agents are not affected.
func refuseSelf(ctx context.Context, store domain.Store, target *domain.Agent, what string) error {
	if caller := callerAgent(ctx, store); caller != nil && caller.ID == target.ID {
		return fmt.Errorf("%w: an agent cannot %s itself; another agent or a person has to do it", domain.ErrPermissionDenied, what)
	}
	return nil
}

// authorizeConfigureAgent allows agent:manage on the target's team, or
// agent:configure on the target's team when target.lead_id is the caller.
// Nobody may configure, replace or switch itself.
func authorizeConfigureAgent(ctx context.Context, store domain.Store, authz *AuthzService, target *domain.Agent) error {
	if err := refuseSelf(ctx, store, target, "change or restart"); err != nil {
		return err
	}
	if isProfileAdmin(ctx, authz, target.TeamID) {
		return nil
	}
	if err := authz.AuthorizeREST(ctx, "agent:configure", target.TeamID); err != nil {
		return err
	}
	caller := callerAgent(ctx, store)
	if caller == nil || target.LeadID == "" || target.LeadID != caller.ID {
		return fmt.Errorf("%w: agent:configure covers only agents whose lead_id is the caller", domain.ErrPermissionDenied)
	}
	return nil
}

// authorizeCallerProject enforces that project, when set, is the project of
// the caller's lead (lead_id == "<project>-lead").
func authorizeCallerProject(ctx context.Context, store domain.Store, caller *domain.Agent, project string) error {
	if project == "" {
		return nil
	}
	want := project + "-lead"
	if caller.LeadID == "" {
		return fmt.Errorf("%w: caller has no lead; cannot act for project %q", domain.ErrPermissionDenied, project)
	}
	if caller.LeadID == want {
		return nil
	}
	lead, err := store.GetAgent(ctx, caller.LeadID)
	if err == nil && lead.Name == want {
		return nil
	}
	return fmt.Errorf("%w: project %q does not match the caller's lead", domain.ErrPermissionDenied, project)
}

func lookupAgentByHandle(ctx context.Context, store domain.Store, handle string) (*domain.Agent, error) {
	a, err := store.GetAgent(ctx, handle)
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	return store.LookupAgentByName(ctx, handle)
}

// --- routes ---

// checkSignInCredential runs domain.CheckSignInCredential when a is a sign-in
// account whose credential name is new: just created (old is nil), changed to
// this kind, or renamed. Anything else keeps the name it has.
func checkSignInCredential(ctx context.Context, store domain.Store, a, old *domain.ProviderAccount) error {
	if !a.HasSignIn() ||
		(old != nil && old.HasSignIn() && old.CredentialRef == a.CredentialRef) {
		return nil
	}
	accounts, err := store.ListProviderAccounts(ctx)
	if err != nil {
		return err
	}
	shared, err := store.ListCredentialInventory(ctx, domain.CredentialSourceAuthShare)
	if err != nil {
		return err
	}
	// An account of kind claude-acp or agy-acp already has its login folder,
	// which is in the inventory under its own credential_ref. github-copilot
	// does not: without a keeper its credential_ref names a secret file.
	ownFolder := old != nil && domain.KindHasLoginFolder(old.Kind) && domain.KindHasLoginFolder(a.Kind) &&
		old.CredentialRef == a.CredentialRef
	return domain.CheckSignInCredential(a, accounts, shared, ownFolder)
}

// authorizeCatalogReport allows the callers holding one of caps (on any
// team, as authorizeAnyTeam), and the holders of a global catalog:report.
// catalog:report covers only the account list and the account models; a
// team-scoped grant of it allows nothing. The denial of caps is returned.
func authorizeCatalogReport(ctx context.Context, store domain.Store, authz *AuthzService, caps ...string) error {
	err := authorizeAnyTeam(ctx, store, authz, caps...)
	if !errors.Is(err, domain.ErrPermissionDenied) {
		return err
	}
	if authz.AuthorizeREST(ctx, "catalog:report", "") == nil {
		return nil
	}
	return err
}

// authorizeModelReport allows the callers that may read the catalog, and the
// keeper of the account.
func authorizeModelReport(ctx context.Context, store domain.Store, authz *AuthzService, account string, caps ...string) error {
	err := authorizeCatalogReport(ctx, store, authz, caps...)
	if !errors.Is(err, domain.ErrPermissionDenied) {
		return err
	}
	keeperErr := authorizeModelKeeper(ctx, store, account)
	if errors.Is(keeperErr, domain.ErrPermissionDenied) {
		return err
	}
	return keeperErr
}

// registerCatalogRoutes registers the provider catalog. defaultKeeper keeps
// the sign-in of new openai-chatgpt accounts that name no keeper ("" = none).
func registerCatalogRoutes(api huma.API, store domain.Store, authz *AuthzService, defaultKeeper string) {
	tags := []string{"Catalog"}
	readCaps := []string{"agent:manage", "agent:configure"}

	huma.Register(api, huma.Operation{
		OperationID: "list-provider-accounts",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/accounts",
		Summary:     "List provider accounts",
		Description: "base_url and credential_ref are returned to agent:manage holders only. Besides agent:manage and agent:configure, a global catalog:report may list the accounts.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*ProviderAccountListOutput, error) {
		if err := authorizeCatalogReport(ctx, store, authz, readCaps...); err != nil {
			return nil, mapDomainErr(err)
		}
		all, err := store.ListProviderAccounts(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		reveal := isProfileAdmin(ctx, authz, "")
		resp := make([]providerAccountResponse, len(all))
		for i, a := range all {
			resp[i] = accountToResponse(a, reveal)
		}
		return &ProviderAccountListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "create-provider-account",
		Method:      http.MethodPost,
		Path:        "/v1/catalog/accounts",
		Summary:     "Create a provider account (admin)",
		Description: "Stores a keyless account: credential_ref is a bare secret name resolved by the runtime; Hive never stores raw keys or contacts the provider. " +
			"For openai-chatgpt an empty credential_ref becomes the account name and an empty keeper becomes the configured default keeper; anthropic-api, google-api and openai-compatible get no default keeper, but with a keeper an empty credential_ref becomes the account name; 409 when another account or the auth_share inventory already has that credential_ref.",
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *CreateProviderAccountInput) (*ProviderAccountOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		in := input.Body
		a := &domain.ProviderAccount{
			Name: in.Name, Kind: in.Kind, BaseURL: in.BaseURL, CredentialRef: in.CredentialRef,
			Runtime: in.Runtime, Harness: in.Harness, Provider: in.Provider, Description: in.Description,
			Tier: in.Tier, Routable: in.Routable == nil || *in.Routable,
			AllotProvider: in.AllotProvider, AllotAccount: in.AllotAccount, Keeper: in.Keeper,
		}
		domain.ApplySignInDefaults(a, defaultKeeper)
		if err := domain.ValidateProviderAccount(a); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := checkSignInCredential(ctx, store, a, nil); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.CreateProviderAccount(ctx, a); err != nil {
			return nil, mapDomainErr(err)
		}
		created, err := store.GetProviderAccount(ctx, a.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ProviderAccountOutput{Body: accountToResponse(created, true)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-provider-account",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/accounts/{account}",
		Summary:     "Get a provider account",
		Tags:        tags,
	}, func(ctx context.Context, input *AccountPathInput) (*ProviderAccountOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, readCaps...); err != nil {
			return nil, mapDomainErr(err)
		}
		a, err := store.GetProviderAccount(ctx, input.Account)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ProviderAccountOutput{Body: accountToResponse(a, isProfileAdmin(ctx, authz, ""))}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-provider-account",
		Method:      http.MethodPatch,
		Path:        "/v1/catalog/accounts/{account}",
		Summary:     "Update a provider account (admin)",
		Description: "Partial update; omitted fields are unchanged. The name is immutable. Changing the kind or the keeper deletes the account's sign-in. " +
			"Changing the kind to openai-chatgpt fills an empty credential_ref and keeper as on creation. An empty credential_ref of an account with a sign-in becomes the account name when the keeper is set later or, for a kind where credential_ref is optional (openai-compatible), when it is cleared; kinds that require it refuse a cleared value (422). A new credential_ref of an account with a sign-in (openai-chatgpt, or an API key kind with a keeper, also when the keeper is set later) is refused (409) like on creation.",
		Tags: tags,
	}, func(ctx context.Context, input *UpdateProviderAccountInput) (*ProviderAccountOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		a, err := store.GetProviderAccount(ctx, input.Account)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		in := input.Body
		old := *a
		for dst, src := range map[*string]*string{
			&a.Kind: in.Kind, &a.BaseURL: in.BaseURL, &a.CredentialRef: in.CredentialRef,
			&a.Runtime: in.Runtime, &a.Harness: in.Harness, &a.Provider: in.Provider,
			&a.Description: in.Description, &a.Tier: in.Tier,
			&a.AllotProvider: in.AllotProvider, &a.AllotAccount: in.AllotAccount, &a.Keeper: in.Keeper,
		} {
			if src != nil {
				*dst = *src
			}
		}
		if in.Routable != nil {
			a.Routable = *in.Routable
		}
		if a.Kind != old.Kind {
			domain.ApplySignInDefaults(a, defaultKeeper)
		} else if a.CredentialRef == "" && a.HasSignIn() &&
			(a.Keeper != old.Keeper || !domain.KnownAccountKinds[a.Kind].CredentialRequired) {
			// The keeper keeps the sign-in in a folder of this name in the auth
			// share: a keeper set later, or a cleared credential_ref of a kind
			// that does not require one (openai-compatible), takes the account
			// name. Kinds that require it still refuse a cleared value (422).
			a.CredentialRef = a.Name
		}
		if err := domain.ValidateProviderAccount(a); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := checkSignInCredential(ctx, store, a, &old); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.UpdateProviderAccount(ctx, a); err != nil {
			return nil, mapDomainErr(err)
		}
		updated, err := store.GetProviderAccount(ctx, a.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ProviderAccountOutput{Body: accountToResponse(updated, true)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-provider-account",
		Method:        http.MethodDelete,
		Path:          "/v1/catalog/accounts/{account}",
		Summary:       "Delete a provider account (admin)",
		Description:   "Fails with 409 while any agent or team profile references the account. Discovered models and the sign-in are removed with it.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *AccountPathInput) (*struct{}, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.DeleteProviderAccount(ctx, input.Account); err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, nil
	})

	catalogModels := func(ctx context.Context, account string, added int) (*CatalogModelsOutput, error) {
		acct, err := store.GetProviderAccount(ctx, account)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		models, err := store.ListDiscoveredModels(ctx, account)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		presets, err := store.ListModelPresets(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		_, _, provider := acct.Effective()
		resp := &hivev1.CatalogModelsResponse{Account: account, Kind: acct.Kind, Added: int32(added), Models: make([]*hivev1.CatalogModel, len(models))}
		for i, m := range models {
			layers := m.SettingsLayers()
			dm := &hivev1.CatalogModel{
				Id: m.ModelID, DisplayName: m.DisplayName, Features: m.Features,
				MaxContextWindow: m.MaxContextWindow, AutoCompactTokenLimit: m.AutoCompactTokenLimit, EffectiveContextWindowPercent: m.EffectiveContextWindowPercent,
				CanonicalModel: m.EffectiveCanonicalModel(), AllotGroup: m.AllotGroup,
				DiscoveredAt: timestamppb.New(m.DiscoveredAt), LastSeenAt: timestamppb.New(m.LastSeenAt),
				Hidden: domain.ModelHidden(presets, provider, m.ModelID),
			}
			if m.ContextWindowKnown || m.ContextWindow > 0 {
				dm.ContextWindow = &m.ContextWindow
			}
			if m.UnavailableSince != nil {
				dm.UnavailableSince = timestamppb.New(*m.UnavailableSince)
			}
			if len(m.DefaultSettings) > 0 {
				dm.DefaultSettings, err = structpb.NewStruct(m.DefaultSettings)
				if err != nil {
					return nil, mapDomainErr(err)
				}
			}
			dm.Tier = string(domain.ModelTierStandard)
			if p := domain.MatchPreset(presets, provider, m.ModelID); p != nil {
				dm.Tier = string(p.Tier.Effective())
				dm.Preset = p.Name
				layers = append(layers, p.Settings)
			}
			settings := domain.KnownAccountKinds[acct.Kind].SupportedSettings(domain.MergeSettings(layers...))
			m.ClampContext(settings)
			dm.Settings, err = structpb.NewStruct(settings)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			resp.Models[i] = dm
		}
		return &CatalogModelsOutput{Body: catalogResponse{catalogwire.NewResponse(resp)}}, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "list-catalog-models",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/accounts/{account}/models",
		Summary:     "List discovered models for an account",
		Description: "Each model carries the auto-matched curated preset (by provider and model pattern) and the resulting settings. Unavailable models (unavailable_since) and hidden ones (hidden) are always included so a reporter can keep reporting them. Requires agent:manage, agent:configure or a global catalog:report; the account's keeper may read its own account.",
		Tags:        tags,
	}, func(ctx context.Context, input *AccountPathInput) (*CatalogModelsOutput, error) {
		if err := authorizeModelReport(ctx, store, authz, input.Account, readCaps...); err != nil {
			return nil, mapDomainErr(err)
		}
		return catalogModels(ctx, input.Account, 0)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-catalog-models",
		Method:      http.MethodPut,
		Path:        "/v1/catalog/accounts/{account}/models",
		Summary:     "Add discovered models for an account",
		Description: fmt.Sprintf("Additive unless complete is true: new IDs are inserted and no model is ever deleted. With complete, the body is the account's whole current list and every other model is marked unavailable (unavailable_since) in the same transaction; a reported model is available again; an empty list is refused with 422. The reported metadata (display_name, context_window, "+
			"default_settings, features) of an existing ID is replaced, so omitted fields are reset, except with complete: omitted display_name, default_settings or features keep the stored value; null or omitted context metadata is unknown (kept on complete, reset otherwise); "+
			"canonical_model and allot_group are kept when omitted. "+
			"At most %d models per request and %d per account. Never modifies accounts, presets, base_url or credential_ref. "+
			"Requires agent:manage, agent:configure or a global catalog:report; the account's keeper may call this without a policy grant.",
			MaxDiscoveredModelsPerRequest, MaxDiscoveredModelsPerAccount),
		Tags: tags,
	}, func(ctx context.Context, input *PutCatalogModelsInput) (*CatalogModelsOutput, error) {
		if err := authorizeModelReport(ctx, store, authz, input.Account, readCaps...); err != nil {
			return nil, mapDomainErr(err)
		}
		if len(input.Body.Models) > MaxDiscoveredModelsPerRequest {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d models per request", MaxDiscoveredModelsPerRequest))
		}
		if input.Body.Complete && len(input.Body.Models) == 0 {
			return nil, huma.Error422UnprocessableEntity("a complete report needs at least one model")
		}
		models := make([]domain.DiscoveredModel, len(input.Body.Models))
		for i, m := range input.Body.Models {
			if m == nil {
				return nil, huma.Error422UnprocessableEntity("model is required")
			}
			models[i] = domain.DiscoveredModel{
				ModelID: m.Id, DisplayName: m.DisplayName, ContextWindow: m.GetContextWindow(), ContextWindowKnown: m.ContextWindow != nil,
				MaxContextWindow: m.MaxContextWindow, AutoCompactTokenLimit: m.AutoCompactTokenLimit, EffectiveContextWindowPercent: m.EffectiveContextWindowPercent,
				DefaultSettings: m.DefaultSettings.AsMap(), Features: m.Features,
				CanonicalModel: m.CanonicalModel, AllotGroup: m.AllotGroup,
			}
			if err := domain.ValidateDiscoveredModel(&models[i]); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		added, err := store.ReportDiscoveredModels(ctx, input.Account, models, MaxDiscoveredModelsPerAccount, input.Body.Complete)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return catalogModels(ctx, input.Account, added)
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-credentials",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/credentials",
		Summary:     "List available credential refs (admin)",
		Description: "Keyless inventory of the bare names usable as an account's credential_ref. Requires agent:manage.",
		Tags:        tags,
	}, func(ctx context.Context, input *ListCredentialsInput) (*CredentialListOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		entries, err := store.ListCredentialInventory(ctx, input.Source)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &CredentialListOutput{}
		out.Body.Credentials = credentialsToResponse(entries)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-credentials",
		Method:      http.MethodPut,
		Path:        "/v1/catalog/credentials",
		Summary:     "Replace the credential refs of a source (admin)",
		Description: fmt.Sprintf("Atomically replaces the whole inventory of one source; other sources are untouched and an empty list clears it. "+
			"Bare names only, at most %d: never send secret values. Requires agent:manage.", domain.MaxCredentialRefsPerSource),
		Tags: tags,
	}, func(ctx context.Context, input *PutCredentialsInput) (*PutCredentialsOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		entries, err := store.ReplaceCredentialInventory(ctx, input.Body.Source, input.Body.Refs, time.Now())
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &PutCredentialsOutput{}
		out.Body.Source = input.Body.Source
		out.Body.Credentials = credentialsToResponse(entries)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-model-presets",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/presets",
		Summary:     "List curated model presets",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*ModelPresetListOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, readCaps...); err != nil {
			return nil, mapDomainErr(err)
		}
		all, err := store.ListModelPresets(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := make([]modelPresetResponse, len(all))
		for i, p := range all {
			resp[i] = presetToResponse(p)
		}
		return &ModelPresetListOutput{Body: resp}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-model-preset",
		Method:        http.MethodPost,
		Path:          "/v1/catalog/presets",
		Summary:       "Create a curated model preset (admin)",
		DefaultStatus: http.StatusCreated,
		Tags:          tags,
	}, func(ctx context.Context, input *CreateModelPresetInput) (*ModelPresetOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		in := input.Body
		p := &domain.ModelPreset{
			Name: in.Name, ProviderPattern: in.ProviderPattern, ModelPattern: in.ModelPattern,
			Priority: defaultModelPresetPriority, Settings: in.Settings, Description: in.Description, Hidden: in.Hidden, Tier: domain.ModelTier(in.Tier),
		}
		if in.Priority != nil {
			p.Priority = *in.Priority
		}
		if err := domain.ValidateModelPreset(p); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.CreateModelPreset(ctx, p); err != nil {
			return nil, mapDomainErr(err)
		}
		created, err := store.GetModelPreset(ctx, p.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ModelPresetOutput{Body: presetToResponse(created)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-model-preset",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/presets/{name}",
		Summary:     "Get a curated model preset",
		Tags:        tags,
	}, func(ctx context.Context, input *PresetPathInput) (*ModelPresetOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, readCaps...); err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := store.GetModelPreset(ctx, input.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ModelPresetOutput{Body: presetToResponse(p)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-model-preset",
		Method:      http.MethodPatch,
		Path:        "/v1/catalog/presets/{name}",
		Summary:     "Update a curated model preset (admin)",
		Description: "Partial update; settings, when present, replace the preset settings.",
		Tags:        tags,
	}, func(ctx context.Context, input *UpdateModelPresetInput) (*ModelPresetOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		p, err := store.GetModelPreset(ctx, input.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		in := input.Body
		if in.ProviderPattern != nil {
			p.ProviderPattern = *in.ProviderPattern
		}
		if in.ModelPattern != nil {
			p.ModelPattern = *in.ModelPattern
		}
		if in.Priority != nil {
			p.Priority = *in.Priority
		}
		if in.Settings != nil {
			p.Settings = in.Settings
		}
		if in.Description != nil {
			p.Description = *in.Description
		}
		if in.Hidden != nil {
			p.Hidden = *in.Hidden
		}
		if in.Tier != nil {
			p.Tier = domain.ModelTier(*in.Tier)
		}
		if err := domain.ValidateModelPreset(p); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.UpdateModelPreset(ctx, p); err != nil {
			return nil, mapDomainErr(err)
		}
		updated, err := store.GetModelPreset(ctx, p.Name)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &ModelPresetOutput{Body: presetToResponse(updated)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-model-preset",
		Method:        http.MethodDelete,
		Path:          "/v1/catalog/presets/{name}",
		Summary:       "Delete a curated model preset (admin)",
		Description:   "Fails with 409 while a profile selects the preset explicitly.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *PresetPathInput) (*struct{}, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.DeleteModelPreset(ctx, input.Name); err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, nil
	})
}

// withImageChange fills in what a save without apply_immediately did about a
// change that needs a new image. A queued replacement needs no warning: the
// replacement checks the image and credential itself, and a failed one shows
// in the agent's replacements. Otherwise the credential warning stays, and a
// change that waits says why.
func withImageChange(ctx context.Context, profiles *ProfileService, agent *domain.Agent, out *AgentProfileOutput, r *domain.ResolvedProfile, change *ImageChange) {
	if change == nil {
		return
	}
	if change.NotRestarted != "" {
		out.Body.PendingReason = change.NotRestarted
		out.Body.Warnings = append(out.Body.Warnings, change.NotRestarted)
		return
	}
	if change.Queued {
		out.Body.ReplacementQueued = true
		return
	}
	out.Body.Warnings = profiles.CredentialWarnings(ctx, agent, r)
	if change.Blocked {
		// Each reason already names the agent's host limit.
		out.Body.Warnings = append(out.Body.Warnings, change.Reasons...)
		return
	}
	if len(change.Reasons) > 0 {
		out.Body.PendingReason = change.Pending
		for _, reason := range change.Reasons {
			out.Body.Warnings = append(out.Body.Warnings, reason+"; "+change.Pending)
		}
	}
}

// withOffListWarning warns, on a save, when the agent's auto switch is on and
// its effective account is not in auto_switch.accounts: Flow would move it
// back to a listed account (#workfort#2246). It names both ways out.
func withOffListWarning(ctx context.Context, store domain.Store, agent *domain.Agent, out *AgentProfileOutput) {
	if !out.Body.AutoSwitchOffList || out.Body.Effective == nil {
		return
	}
	ap, err := store.GetAgentProfile(ctx, agent.ID)
	if err != nil {
		return
	}
	listed := make([]string, 0, len(ap.Routing.AutoSwitch.Accounts))
	for _, e := range ap.Routing.AutoSwitch.Accounts {
		listed = append(listed, e.Account)
	}
	acct := out.Body.Effective.Account
	out.Body.Warnings = append(out.Body.Warnings, fmt.Sprintf(
		"account %s is not in the auto switch list of %s (%s): an auto switch would move it back to a listed account; "+
			"turn auto switch off (hive profile set %s --auto-switch off) or add the account (hive profile set %s --auto-switch-account %s ...)",
		acct, agent.Name, strings.Join(listed, ", "), agent.Name, agent.Name, acct))
}

func registerProfileRoutes(api huma.API, store domain.Store, profiles *ProfileService, authz *AuthzService) {
	tags := []string{"Profiles"}

	// observe asks the agent's running VM for its applied revision when the
	// recorded one is missing or stale (single-agent reads only).
	agentProfileView := func(ctx context.Context, agent *domain.Agent, effective *domain.ResolvedProfile, resolved, observe bool) (*AgentProfileOutput, error) {
		resp := agentProfileResponse{AgentID: agent.ID, TeamID: agent.TeamID}
		var own *domain.AutoSwitch
		if ap, err := store.GetAgentProfile(ctx, agent.ID); err == nil {
			resp.Profile = specToResponse(&ap.ProfileSpec)
			own = ap.Routing.AutoSwitch
		} else if !errors.Is(err, domain.ErrNotFound) {
			return nil, mapDomainErr(err)
		}
		if agent.TeamID != "" {
			if tp, err := store.GetTeamProfile(ctx, agent.TeamID); err == nil {
				resp.TeamDefault = specToResponse(&tp.ProfileSpec)
			} else if !errors.Is(err, domain.ErrNotFound) {
				return nil, mapDomainErr(err)
			}
		}
		if !resolved {
			r, err := profiles.Resolve(ctx, agent)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			effective = r
		}
		resp.Effective = effectiveToResponse(effective, isProfileAdmin(ctx, authz, agent.TeamID))
		resp.AutoSwitchOffList = effective != nil && own.OffList(effective.Account)
		if resp.Effective != nil {
			resp.Effective.ModelUnavailable, _ = profiles.ModelUnavailable(ctx, resp.Effective.Account, resp.Effective.Model)
		}
		if resp.Effective != nil {
			applied, err := profiles.Applied(ctx, agent, effective, observe)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			withApplied(resp.Effective, applied)
			resp.ServedRuntimes = ServedRuntimes(applied)
		} else if applied, err := store.GetAppliedProfile(ctx, agent.ID); err == nil {
			resp.ServedRuntimes = ServedRuntimes(applied)
		}
		resp.RuntimeSwitchable = profiles.HasReplacementRoute(agent)
		return &AgentProfileOutput{Body: resp}, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-profile",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/profile",
		Summary:     "Get an agent's worker profile",
		Description: "Returns the agent's own profile, the team default and the resolved effective profile with revisions and the applied revision the agent last reported. base_url and credential_ref are shown to agent:manage holders only.",
		Tags:        tags,
	}, func(ctx context.Context, input *GetAgentProfileInput) (*AgentProfileOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authorizeAnyTeam(ctx, store, authz, "agent:manage", "agent:configure", "agent:read"); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, "agent:manage", "agent:configure", "agent:read"); err != nil {
			return nil, mapDomainErr(err)
		}
		return agentProfileView(ctx, agent, nil, false, input.ObserveApplied)
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-agent-profiles",
		Method:      http.MethodGet,
		Path:        "/v1/agent-profiles",
		Summary:     "List worker profiles of every readable agent",
		Description: "Returns the profile view of GET /v1/agents/{id}/profile for every agent the caller may read (agent:manage, agent:configure or agent:read on its team), in one request. " +
			"team_id narrows it to one team. base_url and credential_ref are shown to agent:manage holders of the agent's team only.",
		Tags: tags,
	}, func(ctx context.Context, input *ListAgentProfilesInput) (*AgentProfileListOutput, error) {
		agents, err := store.ListAgents(ctx, input.TeamID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		readable := map[string]bool{}
		canRead := func(teamID string) bool {
			ok, seen := readable[teamID]
			if !seen {
				ok = authz.AuthorizeRESTAny(ctx, teamID, "agent:manage", "agent:configure", "agent:read") == nil
				readable[teamID] = ok
			}
			return ok
		}
		// Team defaults are shared by every agent of a team: read each once.
		teamDefaults := map[string]*profileSpecResponse{}
		teamDefault := func(teamID string) (*profileSpecResponse, error) {
			if spec, ok := teamDefaults[teamID]; ok || teamID == "" {
				return spec, nil
			}
			tp, err := store.GetTeamProfile(ctx, teamID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return nil, err
			}
			var spec *profileSpecResponse
			if err == nil {
				spec = specToResponse(&tp.ProfileSpec)
			}
			teamDefaults[teamID] = spec
			return spec, nil
		}
		admin := map[string]bool{}
		reveal := func(teamID string) bool {
			ok, seen := admin[teamID]
			if !seen {
				ok = isProfileAdmin(ctx, authz, teamID)
				admin[teamID] = ok
			}
			return ok
		}
		out := make([]agentProfileResponse, 0, len(agents))
		for _, agent := range agents {
			if !canRead(agent.TeamID) {
				continue
			}
			resp := agentProfileResponse{AgentID: agent.ID, TeamID: agent.TeamID}
			var own *domain.AutoSwitch
			if ap, err := store.GetAgentProfile(ctx, agent.ID); err == nil {
				resp.Profile = specToResponse(&ap.ProfileSpec)
				own = ap.Routing.AutoSwitch
			} else if !errors.Is(err, domain.ErrNotFound) {
				return nil, mapDomainErr(err)
			}
			if resp.TeamDefault, err = teamDefault(agent.TeamID); err != nil {
				return nil, mapDomainErr(err)
			}
			effective, err := profiles.Resolve(ctx, agent)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			resp.Effective = effectiveToResponse(effective, reveal(agent.TeamID))
			resp.AutoSwitchOffList = effective != nil && own.OffList(effective.Account)
			if resp.Effective != nil {
				resp.Effective.ModelUnavailable, _ = profiles.ModelUnavailable(ctx, resp.Effective.Account, resp.Effective.Model)
			}
			if resp.Effective != nil {
				// Stored state only: never ask the VMs of a whole fleet.
				applied, err := profiles.Applied(ctx, agent, effective, false)
				if err != nil {
					return nil, mapDomainErr(err)
				}
				withApplied(resp.Effective, applied)
				resp.ServedRuntimes = ServedRuntimes(applied)
			} else if applied, err := store.GetAppliedProfile(ctx, agent.ID); err == nil {
				resp.ServedRuntimes = ServedRuntimes(applied)
			} else if !errors.Is(err, domain.ErrNotFound) {
				return nil, mapDomainErr(err)
			}
			resp.RuntimeSwitchable = profiles.HasReplacementRoute(agent)
			out = append(out, resp)
		}
		// A caller who may read no team's agents is refused, as by GET /v1/agents.
		if len(out) == 0 {
			if err := authorizeAnyTeam(ctx, store, authz, "agent:manage", "agent:configure", "agent:read"); err != nil && !canRead(input.TeamID) {
				return nil, mapDomainErr(err)
			}
		}
		return &AgentProfileListOutput{Body: out}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-agent-profile",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/profile",
		Summary:     "Set an agent's worker profile",
		Description: "Replaces the agent's own profile. Allowed for agent:manage, or agent:configure when the agent's lead_id is the caller (the profile of a `<project>-dev` agent is the project's default worker profile). " +
			"Only existing accounts and presets can be selected. Every save bumps profile_revision; apply_immediately also sets restart_requested_revision and queues a replacement, or in local mode restarts a running agent through Flow before it answers (502 when that failed; the profile stays saved). " +
			"Without apply_immediately the change is staged: running agents pick up compatible same-runtime model, settings and mounted-credential changes at their next turn. " +
			"A runtime change or a different ACP harness needs a new image: Hive then queues a graceful replacement by itself for an agent with a VM of its own (replacement_queued: an awake agent restarts after its current turn, a sleeping one is switched without waking), or says why the change waits (pending_reason). " +
			"A failed replacement leaves the saved profile pending; saving again retries. A credential_ref the running VM does not mount still returns warnings.",
		Tags: tags,
	}, func(ctx context.Context, input *PutAgentProfileInput) (*AgentProfileOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authorizeAnyTeam(ctx, store, authz, "agent:manage", "agent:configure"); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authorizeConfigureAgent(ctx, store, authz, agent); err != nil {
			return nil, mapDomainErr(err)
		}
		r, change, err := profiles.SaveAgentProfileStaged(ctx, agent, specFromInput(input.Body, callerName(ctx)), input.Body.ApplyImmediately)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out, err := agentProfileView(ctx, agent, r, true, false)
		if err == nil {
			withImageChange(ctx, profiles, agent, out, r, change)
		}
		if err == nil {
			out.Body.Warnings = append(out.Body.Warnings, profiles.UnavailableWarnings(ctx, r)...)
			withOffListWarning(ctx, store, agent, out)
		}
		return out, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-agent-profile",
		Method:      http.MethodDelete,
		Path:        "/v1/agents/{id}/profile",
		Summary:     "Remove an agent's own worker profile",
		Description: "The team default (if any) then applies. Bumps profile_revision; apply_immediately also requests a restart. " +
			"Without apply_immediately the change is staged for the agent's next turn, as for PUT; a change that needs a new image is replaced by Hive by itself, as for PUT.",
		Tags: tags,
	}, func(ctx context.Context, input *DeleteProfileInput) (*AgentProfileOutput, error) {
		agent, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authorizeAnyTeam(ctx, store, authz, "agent:manage", "agent:configure"); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authorizeConfigureAgent(ctx, store, authz, agent); err != nil {
			return nil, mapDomainErr(err)
		}
		r, change, err := profiles.DeleteAgentProfileStaged(ctx, agent, input.ApplyImmediately)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out, err := agentProfileView(ctx, agent, r, true, false)
		if err == nil {
			withImageChange(ctx, profiles, agent, out, r, change)
		}
		return out, err
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-my-applied-profile",
		Method:      http.MethodPut,
		Path:        "/v1/agents/me/applied-profile",
		Summary:     "Report the profile the calling agent runs",
		Description: "Agent-only and idempotent: the runner reports the profile revision (and runtime, harness and model) it booted or reloaded with, on a ready boot and after a turn-boundary reload. " +
			"Hive shows it beside profile_revision so drift is visible. Requires role:read, agent:read or agent:manage on the agent's team, like GET /v1/agents/me; people (OIDC) are refused.",
		Tags: tags,
	}, func(ctx context.Context, input *PutAppliedProfileInput) (*AppliedProfileOutput, error) {
		id, ok := hiveauth.IdentityFromContext(ctx)
		if !ok || id.CanonicalName() == "" {
			return nil, huma.Error401Unauthorized("no authenticated identity")
		}
		if id.AgentID() == "" {
			return nil, huma.Error403Forbidden("only agents report the profile they run")
		}
		agent, err := store.GetAgent(ctx, id.AgentID())
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, "role:read", "agent:read", "agent:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		b := input.Body.Message()
		runtimes, err := validRuntimes(input.Body.Runtimes)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("runtimes: " + err.Error())
		}
		a := &domain.AppliedProfile{
			AgentID: agent.ID, Revision: int64(b.GetAppliedProfileRevision()),
			Runtime: b.GetRuntime(), Harness: b.GetHarness(), Model: b.GetModel(),
			Runtimes: runtimes, AppliedAt: time.Now().UTC(),
		}
		if err := store.RecordAppliedProfile(ctx, a); err != nil {
			return nil, mapDomainErr(err)
		}
		profiles.AppliedReported(ctx, a)
		r, err := profiles.Resolve(ctx, agent)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		current := targetRevisionOf(r)
		if r == nil {
			rev, err := store.GetProfileRevision(ctx, agent.ID)
			if err != nil {
				return nil, mapDomainErr(err)
			}
			current = rev.ProfileRevision
		}
		log.Debug("applied profile reported", "agent_id", agent.ID,
			"applied_profile_revision", a.Revision, "profile_revision", current, "runtime", a.Runtime, "harness", a.Harness, "model", a.Model)
		return &AppliedProfileOutput{Body: appliedProfileResponse{
			AgentID: agent.ID, AppliedProfileRevision: a.Revision,
			AppliedRuntime: a.Runtime, AppliedHarness: a.Harness, AppliedModel: a.Model, AppliedAt: a.AppliedAt,
			ProfileRevision: current, InSync: a.Revision >= current,
		}}, nil
	})

	teamProfileView := func(ctx context.Context, teamID string) (*TeamProfileOutput, error) {
		resp := teamProfileResponse{TeamID: teamID}
		if tp, err := store.GetTeamProfile(ctx, teamID); err == nil {
			resp.Profile = specToResponse(&tp.ProfileSpec)
			resp.ModelUnavailable, _ = profiles.ModelUnavailable(ctx, tp.Account, tp.Model)
		} else if !errors.Is(err, domain.ErrNotFound) {
			return nil, mapDomainErr(err)
		}
		return &TeamProfileOutput{Body: resp}, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-team-profile",
		Method:      http.MethodGet,
		Path:        "/v1/teams/{id}/profile",
		Summary:     "Get a team's default worker profile",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*TeamProfileOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, input.ID, "agent:manage", "agent:configure", "agent:read"); err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := store.GetTeam(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		return teamProfileView(ctx, input.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-team-profile",
		Method:      http.MethodPut,
		Path:        "/v1/teams/{id}/profile",
		Summary:     "Set a team's default worker profile (admin)",
		Description: "Org-wide fallback applied beneath agent profiles. Requires account and model. Bumps the revision of every team agent whose resolved profile changes.",
		Tags:        tags,
	}, func(ctx context.Context, input *PutTeamProfileInput) (*TeamProfileOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		if _, err := store.GetTeam(ctx, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		restarts, err := profiles.SaveTeamProfile(ctx, input.ID, specFromInput(input.Body, callerName(ctx)), input.Body.ApplyImmediately)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out, err := teamProfileView(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		out.Body.HeldAgents = heldAgentsToResponse(restarts.Held)
		out.Body.Warnings = append(out.Body.Warnings, restarts.Warnings...)
		if out.Body.ModelUnavailable {
			out.Body.Warnings = append(out.Body.Warnings, profiles.SpecUnavailableWarnings(ctx, &domain.ProfileSpec{Account: out.Body.Profile.Account, Model: out.Body.Profile.Model})...)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-team-profile",
		Method:      http.MethodDelete,
		Path:        "/v1/teams/{id}/profile",
		Summary:     "Remove a team's default worker profile (admin)",
		Tags:        tags,
	}, func(ctx context.Context, input *DeleteProfileInput) (*TeamProfileOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		restarts, err := profiles.DeleteTeamProfile(ctx, input.ID, input.ApplyImmediately)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out, err := teamProfileView(ctx, input.ID)
		if err != nil {
			return nil, err
		}
		out.Body.HeldAgents = heldAgentsToResponse(restarts.Held)
		out.Body.Warnings = append(out.Body.Warnings, restarts.Warnings...)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "resolve-profile-candidates",
		Method:      http.MethodPost,
		Path:        "/v1/profiles/resolve-candidates",
		Summary:     "Resolve the routing candidates of an agent",
		Description: "Read-only. Returns the account/model candidates the agent's work may be dispatched to, filtered by the merged routing policy " +
			"(routable accounts, allowed_accounts/denied_accounts, overflow only with allow_overflow) and ordered subscription before overflow, " +
			"then by allowed_accounts, then by account name. Without a canonical model (request model or profile canonical_model) the pinned " +
			"profile is the single candidate. Hive is quota-blind: Allot selects among the candidates. Requires profile:resolve or agent:manage.",
		Tags: tags,
	}, func(ctx context.Context, input *ResolveCandidatesInput) (*ResolveCandidatesOutput, error) {
		caps := []string{"profile:resolve", "agent:manage"}
		agent, err := lookupAgentByHandle(ctx, store, input.Body.Message().GetAgent())
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authorizeAnyTeam(ctx, store, authz, caps...); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, caps...); err != nil {
			return nil, mapDomainErr(err)
		}
		res, err := profiles.ResolveCandidates(ctx, agent, input.Body.Message().GetModel())
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &ResolveCandidatesOutput{}
		out.Body.AgentID = res.AgentID
		out.Body.CanonicalModel = res.CanonicalModel
		out.Body.Strategy = res.Strategy
		out.Body.AvoidColdStart = res.AvoidColdStart
		out.Body.Candidates = make([]routingCandidateResponse, len(res.Candidates))
		for i, c := range res.Candidates {
			p := c.Profile
			settings := p.Settings
			if settings == nil {
				settings = map[string]any{}
			}
			out.Body.Candidates[i] = routingCandidateResponse{
				ID: c.ID, Tier: c.Tier, CredentialSource: c.CredentialSource, CredentialShare: c.CredentialShare,
				Allot: candidateAllotResponse{Provider: c.Allot.Provider, Account: c.Allot.Account, Group: c.Allot.Group},
				Profile: candidateProfileResponse{
					Account: p.Account, AccountKind: p.AccountKind, Runtime: p.Runtime, Harness: p.Harness,
					Provider: p.Provider, Model: p.Model, BaseURL: p.BaseURL, CredentialRef: p.CredentialRef,
					ModelContext: modelContextProto(p.ModelContext), Settings: settings, AllotProvider: p.AllotProvider, AllotAccount: p.AllotAccount,
				},
			}
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-card",
		Method:      http.MethodGet,
		Path:        "/v1/agents/by-identity/{handle}/card",
		Summary:     "Get an agent's public card",
		Description: "Public agent metadata (e.g. for Sharkfin) with the resolved effective profile. Never includes the account name, base_url, credential_ref or extra_body.",
		Tags:        []string{"Agents"},
	}, func(ctx context.Context, input *HandlePathInput) (*AgentCardOutput, error) {
		agent, err := lookupAgentByHandle(ctx, store, input.Handle)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authorizeAnyTeam(ctx, store, authz, "agent:read", "agent:manage"); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, "agent:read", "agent:manage"); err != nil {
			return nil, mapDomainErr(err)
		}
		resp := agentCardResponse{ID: agent.ID, Name: agent.Name, TeamID: agent.TeamID, LeadID: agent.LeadID}
		r, err := profiles.Resolve(ctx, agent)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if r != nil {
			settings := make(map[string]any, len(r.Settings))
			for k, v := range r.Settings {
				if k != "extra_body" {
					settings[k] = v
				}
			}
			resp.Profile = &cardProfileResponse{
				AccountKind: r.AccountKind, Runtime: r.Runtime, Harness: r.Harness, Provider: r.Provider,
				Model: r.Model, Settings: settings, ProfileRevision: r.ProfileRevision,
			}
		}
		return &AgentCardOutput{Body: resp}, nil
	})
}
