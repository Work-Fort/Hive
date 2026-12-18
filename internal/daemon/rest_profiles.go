// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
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
		CredentialRef string `json:"credential_ref,omitempty" doc:"Bare credential name (never a raw key); optional for agy-acp, github-copilot and openai-compatible"`
		Runtime       string `json:"runtime,omitempty" doc:"Runtime override (required for custom kinds, refused for openai-chatgpt)"`
		Harness       string `json:"harness,omitempty" doc:"Harness override (required for custom kinds, refused for openai-chatgpt)"`
		Provider      string `json:"provider,omitempty" doc:"Provider override (required for custom kinds, refused for openai-chatgpt)"`
		Description   string `json:"description,omitempty" doc:"Free-form description"`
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
	}
}

type modelPresetResponse struct {
	Name            string         `json:"name" doc:"Unique preset name"`
	ProviderPattern string         `json:"provider_pattern" doc:"Provider glob(s), | separated"`
	ModelPattern    string         `json:"model_pattern" doc:"Model glob(s), | separated"`
	Priority        int            `json:"priority" doc:"Match priority (lower wins)"`
	Settings        map[string]any `json:"settings" doc:"Settings applied to matching models"`
	Description     string         `json:"description,omitempty" doc:"Free-form description"`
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
	}
}

type discoveredModelResponse struct {
	ID              string         `json:"id" doc:"Model ID"`
	DisplayName     string         `json:"display_name,omitempty" doc:"Display name"`
	ContextWindow   int64          `json:"context_window,omitempty" doc:"Reported context window"`
	DefaultSettings map[string]any `json:"default_settings,omitempty" doc:"Reported default settings (lowest settings layer)"`
	Features        []string       `json:"features,omitempty" doc:"Reported capabilities"`
	Preset          string         `json:"preset,omitempty" doc:"Auto-matched curated preset"`
	Settings        map[string]any `json:"settings" doc:"Settings from discovery metadata and the matched preset that the account's kind supports"`
	DiscoveredAt    time.Time      `json:"discovered_at" doc:"First discovery"`
	LastSeenAt      time.Time      `json:"last_seen_at" doc:"Last report"`
}

type catalogModelsResponse struct {
	Account string                    `json:"account" doc:"Provider account name"`
	Added   int                       `json:"added" doc:"New model IDs added by this request (PUT only)"`
	Models  []discoveredModelResponse `json:"models" doc:"Discovered models"`
}

type CatalogModelsOutput struct {
	Body catalogModelsResponse
}

type discoveredModelInput struct {
	ID              string         `json:"id" doc:"Model ID" minLength:"1" maxLength:"256"`
	DisplayName     string         `json:"display_name,omitempty" doc:"Display name" maxLength:"256"`
	ContextWindow   int64          `json:"context_window,omitempty" doc:"Context window" minimum:"0"`
	DefaultSettings map[string]any `json:"default_settings,omitempty" doc:"Provider-reported defaults, e.g. max_output_tokens, temperature, extra_body. context_window is top-level only."`
	Features        []string       `json:"features,omitempty" doc:"Capability slugs, e.g. vision" maxItems:"32"`
}

type PutCatalogModelsInput struct {
	Account string `path:"account" doc:"Provider account name"`
	Body    struct {
		Models []discoveredModelInput `json:"models" doc:"Models to add (additive; metadata of existing IDs is replaced)" maxItems:"200"`
	}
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
	Account                  string         `json:"account"`
	AccountKind              string         `json:"account_kind"`
	Runtime                  string         `json:"runtime"`
	Harness                  string         `json:"harness"`
	Provider                 string         `json:"provider"`
	Model                    string         `json:"model"`
	Preset                   string         `json:"preset,omitempty" doc:"Applied curated preset"`
	BaseURL                  string         `json:"base_url,omitempty" doc:"Admins only"`
	CredentialRef            string         `json:"credential_ref,omitempty" doc:"Admins only"`
	Settings                 map[string]any `json:"settings"`
	ProfileRevision          int64          `json:"profile_revision"`
	RestartRequestedRevision int64          `json:"restart_requested_revision"`
}

type profileSpecResponse struct {
	Account   string         `json:"account,omitempty" doc:"Selected provider account"`
	Preset    string         `json:"preset,omitempty" doc:"Explicit preset (empty = auto-match)"`
	Model     string         `json:"model,omitempty" doc:"Model ID (free text)"`
	Settings  map[string]any `json:"settings" doc:"Setting overrides"`
	UpdatedBy string         `json:"updated_by,omitempty" doc:"Principal of the last save"`
	UpdatedAt time.Time      `json:"updated_at" doc:"Last save"`
}

type agentProfileResponse struct {
	AgentID     string                    `json:"agent_id"`
	TeamID      string                    `json:"team_id"`
	Profile     *profileSpecResponse      `json:"profile,omitempty" doc:"The agent's own profile; absent when it only inherits"`
	TeamDefault *profileSpecResponse      `json:"team_default,omitempty" doc:"The team default profile, if any"`
	Effective   *effectiveProfileResponse `json:"effective,omitempty" doc:"Resolved effective profile; absent when none resolves"`
}

type AgentProfileOutput struct {
	Body agentProfileResponse
}

type teamProfileResponse struct {
	TeamID  string               `json:"team_id"`
	Profile *profileSpecResponse `json:"profile,omitempty"`
}

type TeamProfileOutput struct {
	Body teamProfileResponse
}

type profileSpecInput struct {
	Account          string         `json:"account,omitempty" doc:"Existing provider account name"`
	Preset           string         `json:"preset,omitempty" doc:"Existing preset name (empty = auto-match)"`
	Model            string         `json:"model,omitempty" doc:"Model ID; free text allowed"`
	Settings         map[string]any `json:"settings,omitempty" doc:"Setting overrides; null clears an inherited key. A value that the resolved account's kind does not support is refused"`
	ApplyImmediately bool           `json:"apply_immediately,omitempty" doc:"Request a runtime restart (bumps restart_requested_revision) and, when the agent has a nexus_vm_id and Nexus is configured, queue its replacement. Refused (422) when the agent's running VM reports that the resolved credential_ref is not mounted"`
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
	ApplyImmediately bool   `query:"apply_immediately" doc:"Request a runtime restart"`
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

// --- converters ---

func accountToResponse(a *domain.ProviderAccount, reveal bool) providerAccountResponse {
	runtime, harness, provider := a.Effective()
	r := providerAccountResponse{
		Name: a.Name, Kind: a.Kind, Runtime: runtime, Harness: harness, Provider: provider,
		Description: a.Description, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
	if reveal {
		r.BaseURL, r.CredentialRef = a.BaseURL, a.CredentialRef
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
		Priority: p.Priority, Settings: settings, Description: p.Description,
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
		UpdatedBy: s.UpdatedBy, UpdatedAt: s.UpdatedAt,
	}
}

func effectiveToResponse(r *domain.ResolvedProfile, reveal bool) *effectiveProfileResponse {
	if r == nil {
		return nil
	}
	out := &effectiveProfileResponse{
		Account: r.Account, AccountKind: r.AccountKind, Runtime: r.Runtime, Harness: r.Harness,
		Provider: r.Provider, Model: r.Model, Preset: r.Preset, Settings: r.Settings,
		ProfileRevision: r.ProfileRevision, RestartRequestedRevision: r.RestartRequestedRevision,
	}
	if reveal {
		out.BaseURL, out.CredentialRef = r.BaseURL, r.CredentialRef
	}
	return out
}

func specFromInput(in profileSpecInput, updatedBy string) domain.ProfileSpec {
	return domain.ProfileSpec{
		Account: in.Account, Preset: in.Preset, Model: in.Model,
		Settings: in.Settings, UpdatedBy: updatedBy,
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

// callerAgent returns the agent record of the authenticated caller, or nil
// when the caller is not a registered agent.
func callerAgent(ctx context.Context, store domain.Store) *domain.Agent {
	name := callerName(ctx)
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

func registerCatalogRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Catalog"}
	readCaps := []string{"agent:manage", "agent:configure"}

	huma.Register(api, huma.Operation{
		OperationID: "list-provider-accounts",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/accounts",
		Summary:     "List provider accounts",
		Description: "base_url and credential_ref are returned to agent:manage holders only.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*ProviderAccountListOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, readCaps...); err != nil {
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
		OperationID:   "create-provider-account",
		Method:        http.MethodPost,
		Path:          "/v1/catalog/accounts",
		Summary:       "Create a provider account (admin)",
		Description:   "Stores a keyless account: credential_ref is a bare secret name resolved by the runtime; Hive never stores raw keys or contacts the provider.",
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
		}
		if err := domain.ValidateProviderAccount(a); err != nil {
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
		Description: "Partial update; omitted fields are unchanged. The name is immutable.",
		Tags:        tags,
	}, func(ctx context.Context, input *UpdateProviderAccountInput) (*ProviderAccountOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		a, err := store.GetProviderAccount(ctx, input.Account)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		in := input.Body
		for dst, src := range map[*string]*string{
			&a.Kind: in.Kind, &a.BaseURL: in.BaseURL, &a.CredentialRef: in.CredentialRef,
			&a.Runtime: in.Runtime, &a.Harness: in.Harness, &a.Provider: in.Provider,
			&a.Description: in.Description,
		} {
			if src != nil {
				*dst = *src
			}
		}
		if err := domain.ValidateProviderAccount(a); err != nil {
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
		Description:   "Fails with 409 while any agent or team profile references the account. Discovered models are removed with it.",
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
		resp := catalogModelsResponse{Account: account, Added: added, Models: make([]discoveredModelResponse, len(models))}
		for i, m := range models {
			layers := m.SettingsLayers()
			dm := discoveredModelResponse{
				ID: m.ModelID, DisplayName: m.DisplayName, ContextWindow: m.ContextWindow,
				DefaultSettings: m.DefaultSettings, Features: m.Features,
				DiscoveredAt: m.DiscoveredAt, LastSeenAt: m.LastSeenAt,
			}
			if p := domain.MatchPreset(presets, provider, m.ModelID); p != nil {
				dm.Preset = p.Name
				layers = append(layers, p.Settings)
			}
			dm.Settings = domain.KnownAccountKinds[acct.Kind].SupportedSettings(domain.MergeSettings(layers...))
			resp.Models[i] = dm
		}
		return &CatalogModelsOutput{Body: resp}, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "list-catalog-models",
		Method:      http.MethodGet,
		Path:        "/v1/catalog/accounts/{account}/models",
		Summary:     "List discovered models for an account",
		Description: "Each model carries the auto-matched curated preset (by provider and model pattern) and the resulting settings.",
		Tags:        tags,
	}, func(ctx context.Context, input *AccountPathInput) (*CatalogModelsOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, readCaps...); err != nil {
			return nil, mapDomainErr(err)
		}
		return catalogModels(ctx, input.Account, 0)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-catalog-models",
		Method:      http.MethodPut,
		Path:        "/v1/catalog/accounts/{account}/models",
		Summary:     "Add discovered models for an account",
		Description: fmt.Sprintf("Additive only: new IDs are inserted and no model is deleted. The reported metadata (display_name, context_window, "+
			"default_settings, features) of an existing ID is replaced, so omitted fields are reset. "+
			"At most %d models per request and %d per account. Never modifies accounts, presets, base_url or credential_ref.",
			MaxDiscoveredModelsPerRequest, MaxDiscoveredModelsPerAccount),
		Tags: tags,
	}, func(ctx context.Context, input *PutCatalogModelsInput) (*CatalogModelsOutput, error) {
		if err := authorizeAnyTeam(ctx, store, authz, readCaps...); err != nil {
			return nil, mapDomainErr(err)
		}
		if len(input.Body.Models) > MaxDiscoveredModelsPerRequest {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("at most %d models per request", MaxDiscoveredModelsPerRequest))
		}
		models := make([]domain.DiscoveredModel, len(input.Body.Models))
		for i, m := range input.Body.Models {
			models[i] = domain.DiscoveredModel{
				ModelID: m.ID, DisplayName: m.DisplayName, ContextWindow: m.ContextWindow,
				DefaultSettings: m.DefaultSettings, Features: m.Features,
			}
			if err := domain.ValidateDiscoveredModel(&models[i]); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		added, err := store.AddDiscoveredModels(ctx, input.Account, models, MaxDiscoveredModelsPerAccount)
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
			Priority: defaultModelPresetPriority, Settings: in.Settings, Description: in.Description,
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

func registerProfileRoutes(api huma.API, store domain.Store, profiles *ProfileService, authz *AuthzService) {
	tags := []string{"Profiles"}

	agentProfileView := func(ctx context.Context, agent *domain.Agent, effective *domain.ResolvedProfile, resolved bool) (*AgentProfileOutput, error) {
		resp := agentProfileResponse{AgentID: agent.ID, TeamID: agent.TeamID}
		if ap, err := store.GetAgentProfile(ctx, agent.ID); err == nil {
			resp.Profile = specToResponse(&ap.ProfileSpec)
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
		return &AgentProfileOutput{Body: resp}, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-profile",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/profile",
		Summary:     "Get an agent's worker profile",
		Description: "Returns the agent's own profile, the team default and the resolved effective profile with revisions. base_url and credential_ref are shown to agent:manage holders only.",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*AgentProfileOutput, error) {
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
		return agentProfileView(ctx, agent, nil, false)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-agent-profile",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/profile",
		Summary:     "Set an agent's worker profile",
		Description: "Replaces the agent's own profile. Allowed for agent:manage, or agent:configure when the agent's lead_id is the caller (the profile of a `<project>-dev` agent is the project's default worker profile). " +
			"Only existing accounts and presets can be selected. Every save bumps profile_revision; apply_immediately also sets restart_requested_revision.",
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
		r, err := profiles.SaveAgentProfile(ctx, agent, specFromInput(input.Body, callerName(ctx)), input.Body.ApplyImmediately)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return agentProfileView(ctx, agent, r, true)
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-agent-profile",
		Method:      http.MethodDelete,
		Path:        "/v1/agents/{id}/profile",
		Summary:     "Remove an agent's own worker profile",
		Description: "The team default (if any) then applies. Bumps profile_revision; apply_immediately also requests a restart.",
		Tags:        tags,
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
		r, err := profiles.DeleteAgentProfile(ctx, agent, input.ApplyImmediately)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return agentProfileView(ctx, agent, r, true)
	})

	teamProfileView := func(ctx context.Context, teamID string) (*TeamProfileOutput, error) {
		resp := teamProfileResponse{TeamID: teamID}
		if tp, err := store.GetTeamProfile(ctx, teamID); err == nil {
			resp.Profile = specToResponse(&tp.ProfileSpec)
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
		if err := profiles.SaveTeamProfile(ctx, input.ID, specFromInput(input.Body, callerName(ctx)), input.Body.ApplyImmediately); err != nil {
			return nil, mapDomainErr(err)
		}
		return teamProfileView(ctx, input.ID)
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
		if err := profiles.DeleteTeamProfile(ctx, input.ID, input.ApplyImmediately); err != nil {
			return nil, mapDomainErr(err)
		}
		return teamProfileView(ctx, input.ID)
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
