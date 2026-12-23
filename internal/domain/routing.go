// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Provider account tiers. Subscription accounts are preferred; overflow
// (pay-per-token API) accounts are only routed to when a profile allows it.
const (
	AccountTierSubscription = "subscription"
	AccountTierOverflow     = "overflow"
	// accountTierAPIAlias is accepted as input and normalized to overflow.
	accountTierAPIAlias = "api"
)

// Routing strategies passed through to Allot.
const (
	RoutingStrategyDrainSoonestReset = "drain_soonest_reset"
	RoutingStrategySequential        = "sequential"
	RoutingStrategyBalance           = "balance"
)

// MaxRoutingAccounts caps allowed_accounts and denied_accounts.
const MaxRoutingAccounts = 64

// NormalizeAccountTier maps "" to subscription and the "api" alias to
// overflow. Other values are returned unchanged (see ValidateProviderAccount).
func NormalizeAccountTier(tier string) string {
	switch tier {
	case "":
		return AccountTierSubscription
	case accountTierAPIAlias:
		return AccountTierOverflow
	}
	return tier
}

// EffectiveTier returns the account's normalized tier.
func (a *ProviderAccount) EffectiveTier() string {
	return NormalizeAccountTier(a.Tier)
}

// allotProviderByKind maps well-known kinds whose Allot provider slug differs
// from the kind. Other kinds use the kind with a trailing "-acp" removed.
var allotProviderByKind = map[string]string{
	AccountKindClaudeACP: "claude",
	AccountKindAgyACP:    "agy",
}

// DefaultAllotProvider returns the Allot provider slug derived from an
// account kind (claude-acp -> claude, agy-acp -> agy, anthropic-api ->
// anthropic-api, ...).
func DefaultAllotProvider(kind string) string {
	if p, ok := allotProviderByKind[kind]; ok {
		return p
	}
	return strings.TrimSuffix(kind, "-acp")
}

// EffectiveAllotProvider returns the explicit Allot provider slug, or the one
// derived from the kind.
func (a *ProviderAccount) EffectiveAllotProvider() string {
	if a.AllotProvider != "" {
		return a.AllotProvider
	}
	return DefaultAllotProvider(a.Kind)
}

// EffectiveAllotAccount returns the explicit Allot fleet account slug, or the
// account name.
func (a *ProviderAccount) EffectiveAllotAccount() string {
	if a.AllotAccount != "" {
		return a.AllotAccount
	}
	return a.Name
}

// EffectiveCanonicalModel returns the model's canonical ID, or its native ID
// when no mapping is set.
func (m *DiscoveredModel) EffectiveCanonicalModel() string {
	if m.CanonicalModel != "" {
		return m.CanonicalModel
	}
	return m.ModelID
}

// RoutingPolicy is the optional multi-account routing policy of a profile.
// Empty fields inherit from the next layer (team default beneath agent).
type RoutingPolicy struct {
	// CanonicalModel is the logical model to route to dynamically.
	CanonicalModel string `json:"canonical_model,omitempty"`
	// Strategy is passed to Allot ("" = drain_soonest_reset).
	Strategy string `json:"strategy,omitempty"`
	// AvoidColdStart is passed to Allot verbatim; nil lets Allot apply its
	// default.
	AvoidColdStart *bool `json:"avoid_cold_start,omitempty"`
	// AllowedAccounts, when set, restricts candidates to these accounts and
	// orders them.
	AllowedAccounts []string `json:"allowed_accounts,omitempty"`
	// DeniedAccounts are never candidates.
	DeniedAccounts []string `json:"denied_accounts,omitempty"`
	// AllowOverflow admits overflow-tier accounts (nil = false).
	AllowOverflow *bool `json:"allow_overflow,omitempty"`
	// AutoSwitch lets Flow move the agent to another account by itself when
	// an account resets. Agent profile only (never merged from a team
	// default), stored with the routing policy, and not part of what the
	// runner applies: saving it changes neither profile_revision nor the
	// resolved profile.
	AutoSwitch *AutoSwitch `json:"auto_switch,omitempty"`
}

// MaxAutoSwitchAccounts caps AutoSwitch.Accounts.
const MaxAutoSwitchAccounts = 16

// AutoSwitchAccount is one account an agent may be switched to, with an
// optional model.
type AutoSwitchAccount struct {
	Account string `json:"account"`
	Model   string `json:"model,omitempty"`
}

// AutoSwitch is the per-agent auto switch setting.
type AutoSwitch struct {
	Enabled bool `json:"enabled"`
	// Accounts are the accounts the agent may be switched to, best first.
	Accounts []AutoSwitchAccount `json:"accounts,omitempty"`
}

// Clone returns a deep copy (nil stays nil).
func (a *AutoSwitch) Clone() *AutoSwitch {
	if a == nil {
		return nil
	}
	c := *a
	c.Accounts = slices.Clone(a.Accounts)
	return &c
}

// Lists reports whether account is in the list, and, when model is not empty,
// with exactly that model.
func (a *AutoSwitch) Lists(account, model string) bool {
	if a == nil {
		return false
	}
	for _, e := range a.Accounts {
		if e.Account == account && (model == "" || e.Model == model) {
			return true
		}
	}
	return false
}

// On reports whether the setting is on.
func (a *AutoSwitch) On() bool { return a != nil && a.Enabled }

// OffList reports whether the setting is on and account (the agent's current
// one) is not in the list, whatever the model: the agent was moved outside
// its own list by hand, and an auto switch would move it back.
func (a *AutoSwitch) OffList(account string) bool {
	return a.On() && account != "" && !a.Lists(account, "")
}

// Validate checks the shape: slugs, no duplicate account, a valid model.
func (a *AutoSwitch) Validate() error {
	if a == nil {
		return nil
	}
	if len(a.Accounts) > MaxAutoSwitchAccounts {
		return invalid("auto_switch.accounts: at most %d accounts", MaxAutoSwitchAccounts)
	}
	if a.Enabled && len(a.Accounts) == 0 {
		return invalid("auto_switch: enabled needs at least one account")
	}
	seen := map[string]struct{}{}
	for i, e := range a.Accounts {
		if err := ValidateSlug(fmt.Sprintf("auto_switch.accounts[%d].account", i), e.Account, 64); err != nil {
			return err
		}
		if _, dup := seen[e.Account]; dup {
			return invalid("auto_switch.accounts: duplicate account %q", e.Account)
		}
		seen[e.Account] = struct{}{}
		if e.Model != "" {
			if err := ValidateModelID(e.Model); err != nil {
				return fmt.Errorf("auto_switch.accounts[%d].model: %w", i, err)
			}
		}
	}
	return nil
}

// IsZero reports whether no routing field is set.
func (p RoutingPolicy) IsZero() bool {
	return p.CanonicalModel == "" && p.Strategy == "" && p.AvoidColdStart == nil &&
		len(p.AllowedAccounts) == 0 && len(p.DeniedAccounts) == 0 && p.AllowOverflow == nil && p.AutoSwitch == nil
}

// Clone returns a deep copy.
func (p RoutingPolicy) Clone() RoutingPolicy {
	c := p
	c.AllowedAccounts = slices.Clone(p.AllowedAccounts)
	c.DeniedAccounts = slices.Clone(p.DeniedAccounts)
	if p.AvoidColdStart != nil {
		v := *p.AvoidColdStart
		c.AvoidColdStart = &v
	}
	if p.AllowOverflow != nil {
		v := *p.AllowOverflow
		c.AllowOverflow = &v
	}
	c.AutoSwitch = p.AutoSwitch.Clone()
	return c
}

// MergedRouting layers the agent's routing policy over the team's. A set
// field (non-empty string or list, non-nil bool) of a later layer wins.
func MergedRouting(agent, team *ProfileSpec) RoutingPolicy {
	var out RoutingPolicy
	for _, l := range []*ProfileSpec{team, agent} {
		if l == nil {
			continue
		}
		r := l.Routing
		if r.CanonicalModel != "" {
			out.CanonicalModel = r.CanonicalModel
		}
		if r.Strategy != "" {
			out.Strategy = r.Strategy
		}
		if r.AvoidColdStart != nil {
			out.AvoidColdStart = r.AvoidColdStart
		}
		if len(r.AllowedAccounts) > 0 {
			out.AllowedAccounts = r.AllowedAccounts
		}
		if len(r.DeniedAccounts) > 0 {
			out.DeniedAccounts = r.DeniedAccounts
		}
		if r.AllowOverflow != nil {
			out.AllowOverflow = r.AllowOverflow
		}
	}
	// AutoSwitch is deliberately not merged: it is an agent setting only.
	return out.Clone()
}

// EffectiveStrategy returns the strategy with the default applied.
func (p RoutingPolicy) EffectiveStrategy() string {
	if p.Strategy == "" {
		return RoutingStrategyDrainSoonestReset
	}
	return p.Strategy
}

// OverflowAllowed reports whether overflow accounts may be candidates.
func (p RoutingPolicy) OverflowAllowed() bool {
	return p.AllowOverflow != nil && *p.AllowOverflow
}

// ValidateRoutingPolicy validates the stored routing fields.
func ValidateRoutingPolicy(p *RoutingPolicy) error {
	if err := p.AutoSwitch.Validate(); err != nil {
		return err
	}
	if p.CanonicalModel != "" {
		if err := ValidateModelID(p.CanonicalModel); err != nil {
			return fmt.Errorf("canonical_model: %w", err)
		}
	}
	switch p.Strategy {
	case "", RoutingStrategyDrainSoonestReset, RoutingStrategySequential, RoutingStrategyBalance:
	default:
		return invalid("strategy must be %q, %q or %q", RoutingStrategyDrainSoonestReset, RoutingStrategySequential, RoutingStrategyBalance)
	}
	for field, list := range map[string][]string{"allowed_accounts": p.AllowedAccounts, "denied_accounts": p.DeniedAccounts} {
		if len(list) > MaxRoutingAccounts {
			return invalid("%s: at most %d accounts", field, MaxRoutingAccounts)
		}
		seen := map[string]struct{}{}
		for i, name := range list {
			if err := ValidateSlug(fmt.Sprintf("%s[%d]", field, i), name, 64); err != nil {
				return err
			}
			if _, dup := seen[name]; dup {
				return invalid("%s: duplicate account %q", field, name)
			}
			seen[name] = struct{}{}
		}
	}
	return nil
}

// EncodeRouting serializes a routing policy for storage ("{}" when empty).
func EncodeRouting(p RoutingPolicy) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// DecodeRouting parses a stored routing policy ("" yields the zero policy).
func DecodeRouting(raw string) (RoutingPolicy, error) {
	var p RoutingPolicy
	if strings.TrimSpace(raw) == "" {
		return p, nil
	}
	err := json.Unmarshal([]byte(raw), &p)
	return p, err
}

// AllotRef identifies the Allot account/quota window of a routing candidate.
type AllotRef struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Group    string `json:"group"`
}

// RoutingCandidate is one account/model a worker may be dispatched to.
type RoutingCandidate struct {
	// ID is "<account>:<native model id>", stable and opaque.
	ID               string
	Tier             string
	CredentialSource string
	// CredentialShare is the Nexus share the runtime mounts for the
	// account's credential (CandidateShare); empty when it has none.
	CredentialShare string
	Allot           AllotRef
	Profile         *ResolvedProfile
}

// RoutingCandidates is the result of candidate resolution for an agent.
type RoutingCandidates struct {
	AgentID        string
	CanonicalModel string
	Strategy       string
	AvoidColdStart *bool
	Candidates     []RoutingCandidate
}

// CandidateID returns the stable candidate ID of an account and native model.
func CandidateID(account, modelID string) string {
	return account + ":" + modelID
}

// CandidateShare returns the Nexus share the runtime mounts for a credential
// of source at ref: for an auth_share login, <authShare>/<ref> (AccountShare)
// when Hive knows the parent share (--nexus-auth-share), else the share named
// after the login itself (the fixed share per account). Empty for secrets,
// sources Hive does not know and refs that cannot name a share.
func CandidateShare(source, ref, authShare string) string {
	if source != CredentialSourceAuthShare || !validShareFolder(ref) {
		return ""
	}
	if share, ok := AccountShare(authShare, ref); ok {
		return share
	}
	return ref
}

// NewRoutingCandidate builds the candidate for a resolved profile on acct.
// authShare is the parent share of the accounts' logins ("" when none).
func NewRoutingCandidate(acct *ProviderAccount, r *ResolvedProfile, allotGroup, authShare string) RoutingCandidate {
	source := acct.CredentialSource()
	return RoutingCandidate{
		ID:               CandidateID(acct.Name, r.Model),
		Tier:             acct.EffectiveTier(),
		CredentialSource: source,
		CredentialShare:  CandidateShare(source, r.CredentialRef, authShare),
		Allot: AllotRef{
			Provider: acct.EffectiveAllotProvider(),
			Account:  acct.EffectiveAllotAccount(),
			Group:    allotGroup,
		},
		Profile: r,
	}
}

// AccountRoutable reports whether acct may be a dynamic candidate under p:
// it must be routable, not denied, allowed (when an allowlist is set) and
// not overflow unless overflow is allowed.
func (p RoutingPolicy) AccountRoutable(acct *ProviderAccount) bool {
	if !acct.Routable {
		return false
	}
	if slices.Contains(p.DeniedAccounts, acct.Name) {
		return false
	}
	if len(p.AllowedAccounts) > 0 && !slices.Contains(p.AllowedAccounts, acct.Name) {
		return false
	}
	if acct.EffectiveTier() == AccountTierOverflow && !p.OverflowAllowed() {
		return false
	}
	return true
}

// SortCandidates orders candidates deterministically: subscription before
// overflow, then by position in allowed (when set), then by account name,
// then by candidate ID.
func SortCandidates(cands []RoutingCandidate, allowed []string) {
	tierRank := func(t string) int {
		if t == AccountTierOverflow {
			return 1
		}
		return 0
	}
	allowedRank := func(name string) int {
		if i := slices.Index(allowed, name); i >= 0 {
			return i
		}
		return len(allowed)
	}
	slices.SortStableFunc(cands, func(a, b RoutingCandidate) int {
		return cmp.Or(
			cmp.Compare(tierRank(a.Tier), tierRank(b.Tier)),
			cmp.Compare(allowedRank(a.Profile.Account), allowedRank(b.Profile.Account)),
			cmp.Compare(a.Profile.Account, b.Profile.Account),
			cmp.Compare(a.ID, b.ID),
		)
	})
}
