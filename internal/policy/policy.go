// SPDX-License-Identifier: Apache-2.0

// Package policy parses, validates, hot-reloads, and evaluates HuJSON
// authorization policy files for Hive.
package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/tailscale/hujson"
)

// KnownCapabilities lists all valid capability strings (excluding "*").
var KnownCapabilities = map[string]struct{}{
	"role:read":  {},
	"role:write": {},
	// role:lock is needed besides role:write to change a locked role or its
	// documents, and to change a lock (of a role or a team). Only admins
	// (see AdminTierCovers) have it unless a rule grants it.
	"role:lock":    {},
	"memory:read":  {},
	"memory:write": {},
	"task:read":    {},
	"task:write":   {},
	"agent:read":   {},
	"agent:manage": {},
	// agent:configure lets Team Leads select accounts/presets and adjust
	// worker profiles of agents whose lead_id is the caller.
	"agent:configure": {},
	// agent:wake lets a caller (Flow's wake controller) start, or recreate
	// from its wake spec, a persistent agent's VM. agent:manage implies it.
	"agent:wake": {},
	// agent:auto-switch lets a caller (Flow) list the agents with auto switch
	// on and switch them to one of their listed accounts (GET
	// /v1/auto-switch/agents, POST /v1/auto-switch), and only those agents.
	// Changing the setting itself needs agent:manage.
	"agent:auto-switch": {},
	// catalog:report lets a model reporter (the catalog refresh job) list
	// the provider accounts (without base_url, credential_ref or keeper) and
	// read and report each account's models (GET and PUT
	// /v1/catalog/accounts/{account}/models). Only a global grant (team "*")
	// counts. It allows nothing else: no profiles, presets, account changes
	// or sign-ins.
	"catalog:report": {},
	// usage:read lets a caller (the opt-in telemetry sender) read how much
	// Hive is used, as ranges only (GET /v1/usage/snapshot). Read-only and
	// Fort-wide: only a global grant (team "*") counts. It lists no agents
	// and doesn't include agent:read, which doesn't include it either.
	"usage:read": {},
	// profile:resolve lets dispatchers (Flow) read an agent's routing
	// candidates, including credential refs, without managing agents.
	"profile:resolve": {},
	// account:keep lets a scoped API key act as the sign-in keeper of the
	// accounts whose keeper is the key's principal. Keeper calls need no
	// policy grant; only scoped keys need this capability.
	"account:keep": {},
	// team:read covers teams, their members and /v1/directory/teams.
	// team:manage implies it on every endpoint.
	"team:read":   {},
	"team:manage": {},
	// directory:read lets a service (Flow, Nexus, Pylon, Uplink) read the
	// whole principal directory (GET /v1/directory/principals): everyone and
	// all their teams. Without it a caller sees itself and those it shares a
	// team with. Only a global grant (team "*") counts, and only the admin
	// tier (see AdminTierCovers) implies it.
	"directory:read": {},
	// team:memory:write covers changes to the shared memory of a team;
	// team:manage implies it.
	"team:memory:write": {},
	// device:use makes a principal eligible to borrow a device for one lease
	// (owner_lend, Scope Device Bridge). Owners, and the agents and teams on
	// an owner's allow-list, use the device without it.
	"device:use": {},
	// authz:check lets a service (Nexus) ask POST /v1/authz/check on behalf
	// of another principal. Checking oneself needs no capability.
	"authz:check": {},
	// history:purge lets a caller purge the old versions of documents (their
	// title and content are removed for good). It is checked against the
	// team of the target; organization memory, roles and documents whose
	// owner is gone need a team "*" grant. No default grant; admins (see
	// AdminTierCovers) have it.
	"history:purge": {},
	// provisioning:delegate lets a service (Flow) provision projects, roles
	// and agents of a team for a person, on the /v1/provisioning routes. The
	// person's own rights decide what happens. See ExplicitOnlyCapabilities.
	"provisioning:delegate": {},
	// agent:worker-enroll lets a service (Flow) enroll ephemeral worker
	// attempts of a team's agents that are in the worker pool, on the
	// /v1/worker-enrollments routes. provisioning:delegate doesn't imply it,
	// nor the other way round. See ExplicitOnlyCapabilities.
	"agent:worker-enroll": {},
	// project:lead:manage lets a caller choose the Leads of a team's projects
	// (PUT /v1/projects/{id}/leads, and is_project_lead when provisioning an
	// agent). Neither agent:manage nor team:manage implies it. An agent can
	// never add itself.
	"project:lead:manage": {},
	// Policy administration (Decision 0047).
	"policy:read":   {},
	"policy:manage": {},
	"policy:admin":  {},
}

// PrivilegedCapabilities are the protected capabilities, which make their
// holder a super-admin: only policy:admin callers may grant, change or revoke
// them in rules and bundles, or attach them to API keys. policy:manage may do
// everything else, so nothing else belongs here.
var PrivilegedCapabilities = map[string]struct{}{
	"*":            {},
	"policy:admin": {},
}

// ExplicitOnlyCapabilities are given only by a rule that names both the
// capability and the caller (or one of its groups): never by "*", a wildcard
// principal, a bundle, the admin tier or a bootstrap admin. policy:manage may
// write such rules.
var ExplicitOnlyCapabilities = map[string]struct{}{
	"provisioning:delegate": {},
	"agent:worker-enroll":   {},
}

// IsExplicitOnlyCapability reports whether capability (or its "hive:" alias)
// is in ExplicitOnlyCapabilities.
func IsExplicitOnlyCapability(capability string) bool {
	_, ok := ExplicitOnlyCapabilities[CanonicalCapability(capability)]
	return ok
}

// GlobalOnlyCapabilities are the capabilities that belong to no team: a bundle
// gives them only through unscoped grants and assignments. This says nothing
// about who may grant them; see PrivilegedCapabilities.
var GlobalOnlyCapabilities = map[string]struct{}{
	"policy:admin":   {},
	"policy:manage":  {},
	"directory:read": {},
}

// IsPrivilegedCapability reports whether capability (or its "hive:" alias)
// is in PrivilegedCapabilities.
func IsPrivilegedCapability(capability string) bool {
	_, ok := PrivilegedCapabilities[CanonicalCapability(capability)]
	return ok
}

// AdminTierCovers reports whether granted, held on the whole Fort, includes
// capability because it is an admin capability: policy:admin includes every
// known capability and policy:manage every one that isn't privileged, also
// those added to KnownCapabilities later. Neither includes an explicit-only
// one. Callers must check that the grant is not limited to a team.
func AdminTierCovers(granted, capability string) bool {
	if !IsKnownCapability(capability) || IsExplicitOnlyCapability(capability) {
		return false
	}
	switch CanonicalCapability(granted) {
	case "policy:admin":
		return true
	case "policy:manage":
		return !IsPrivilegedCapability(capability)
	}
	return false
}

// IsGlobalOnlyCapability reports whether capability (or its "hive:" alias)
// is in GlobalOnlyCapabilities.
func IsGlobalOnlyCapability(capability string) bool {
	_, ok := GlobalOnlyCapabilities[CanonicalCapability(capability)]
	return ok
}

// HiveService is the service part of Hive's three-part permission names.
const HiveService = "hive"

// CanonicalCapability returns Hive's own name of a capability:
// "hive:<capability>" and "<capability>" are aliases of each other (for
// example "hive:team:memory:write" and "team:memory:write"), so the "hive:"
// prefix is dropped when the rest is a known capability. Other values are
// returned unchanged.
func CanonicalCapability(capability string) string {
	if rest, ok := strings.CutPrefix(capability, HiveService+":"); ok {
		if _, known := KnownCapabilities[rest]; known {
			return rest
		}
	}
	return capability
}

// IsKnownCapability reports whether capability, in either alias form, is a
// known Hive capability (the bare "*" is not one).
func IsKnownCapability(capability string) bool {
	_, ok := KnownCapabilities[CanonicalCapability(capability)]
	return ok
}

// SameCapability reports whether a and b name the same capability, in
// either alias form.
func SameCapability(a, b string) bool {
	return a == b || CanonicalCapability(a) == CanonicalCapability(b)
}

// Provider returns the currently active authorization policy. Implemented by
// *Reloader (deprecated file mode) and *DBProvider.
type Provider interface {
	Current() *Policy
}

// Policy defines coarse group memberships and Hive capability rules loaded from HuJSON.
// Top-level keys owned by other services (such as "channels" or "acls") are ignored.
type Policy struct {
	Groups map[string][]string `json:"groups"`
	Hive   []Rule              `json:"hive"`
}

// Rule grants capabilities on matching teams to matching principals.
type Rule struct {
	Team         string   `json:"team"`
	Principals   []string `json:"principals"`
	Capabilities []string `json:"capabilities"`
}

// Parse parses and validates a HuJSON or JSON policy document.
// Unknown top-level keys are ignored so a single shared permissions.hujson
// can hold sections for multiple WorkFort services. Fields inside "groups"
// and "hive" rules are strictly validated.
func Parse(data []byte) (*Policy, error) {
	std, err := hujson.Standardize(data)
	if err != nil {
		return nil, fmt.Errorf("standardize hujson: %w", err)
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(std, &top); err != nil {
		return nil, fmt.Errorf("decode policy object: %w", err)
	}

	p := &Policy{
		Groups: make(map[string][]string),
	}

	if rawGroups, ok := top["groups"]; ok && !isNullJSON(rawGroups) {
		if err := decodeStrict(rawGroups, &p.Groups); err != nil {
			return nil, fmt.Errorf("decode groups: %w", err)
		}
		for gName, members := range p.Groups {
			if strings.TrimSpace(gName) == "" {
				return nil, fmt.Errorf("groups: empty group name")
			}
			for i, m := range members {
				if err := ValidateGroupMember(m); err != nil {
					return nil, fmt.Errorf("groups[%q][%d]: %w", gName, i, err)
				}
			}
		}
	}

	if rawHive, ok := top["hive"]; ok && !isNullJSON(rawHive) {
		if err := decodeStrict(rawHive, &p.Hive); err != nil {
			return nil, fmt.Errorf("decode hive rules: %w", err)
		}
	}

	for i, rule := range p.Hive {
		if err := ValidateRule(rule); err != nil {
			return nil, fmt.Errorf("hive[%d]%s", i, err)
		}
	}

	return p, nil
}

// ValidateRule validates a single rule. Errors are formatted as a suffix
// (": msg" or ".field[j]: msg") so callers can prefix a location.
func ValidateRule(rule Rule) error {
	if strings.TrimSpace(rule.Team) == "" {
		return fmt.Errorf(": team pattern is required")
	}
	if rule.Team != "*" && rule.Team != "self" {
		if _, err := path.Match(rule.Team, "probe"); err != nil {
			return fmt.Errorf(": invalid team glob %q: %w", rule.Team, err)
		}
	}
	if len(rule.Principals) == 0 {
		return fmt.Errorf(": principals must not be empty")
	}
	for j, pr := range rule.Principals {
		pr = strings.TrimSpace(pr)
		if pr == "" {
			return fmt.Errorf(".principals[%d]: principal must not be empty", j)
		}
		if strings.HasPrefix(pr, "group:") && strings.TrimSpace(strings.TrimPrefix(pr, "group:")) == "" {
			return fmt.Errorf(".principals[%d]: group name must not be empty", j)
		}
		name := pr
		if _, target, typed := splitTypedPrincipal(pr); typed {
			if err := validateTypedTarget(target); err != nil {
				return fmt.Errorf(".principals[%d]: %q: %w", j, pr, err)
			}
			name = target
		}
		if _, isPrefix := principalPrefix(name); name != "*" && !isPrefix && strings.Contains(name, "*") {
			return fmt.Errorf(".principals[%d]: %q: '*' is only allowed alone or at the end of a name", j, pr)
		}
	}
	if len(rule.Capabilities) == 0 {
		return fmt.Errorf(": capabilities must not be empty")
	}
	for j, capName := range rule.Capabilities {
		if capName == "*" {
			continue
		}
		if !IsKnownCapability(capName) {
			return fmt.Errorf(".capabilities[%d]: unknown capability %q", j, capName)
		}
	}
	return nil
}

// ValidateGroupMember validates a group member. Members are exact names: the
// '*' forms only work as rule principals.
func ValidateGroupMember(member string) error {
	if strings.TrimSpace(member) == "" {
		return errors.New("empty member")
	}
	if strings.Contains(member, "*") {
		return fmt.Errorf("member %q must not contain '*'", member)
	}
	if _, target, typed := splitTypedPrincipal(member); typed {
		if err := validateTypedTarget(target); err != nil {
			return fmt.Errorf("member %q: %w", member, err)
		}
	}
	return nil
}

// Typed principal prefixes. A bare principal ("alice") matches callers of
// every authentication method; "user:alice" matches only OIDC (human)
// callers and "agent:alice" only mTLS or API key (agent) callers.
const (
	UserPrincipalPrefix  = "user:"
	AgentPrincipalPrefix = "agent:"
)

// principalKind is the kind of caller a principal entry can match.
type principalKind int

const (
	// kindNone: unknown auth method; typed entries never match it.
	kindNone principalKind = iota
	kindUser
	kindAgent
	// kindAny: either kind (used by the guard to judge names conservatively).
	kindAny
)

// kindForAuthMethod maps an auth.Identity AuthMethod to a principal kind.
func kindForAuthMethod(authMethod string) principalKind {
	switch authMethod {
	case "oidc":
		return kindUser
	case "mtls", "api_key", "oidc_agent":
		return kindAgent
	default:
		return kindNone
	}
}

// kindMatches reports whether an entry of kind entry applies to a caller of
// kind caller.
func kindMatches(entry, caller principalKind) bool {
	return caller == kindAny || (caller != kindNone && entry == caller)
}

// splitTypedPrincipal splits "user:x" / "agent:x" into kind and target.
func splitTypedPrincipal(p string) (principalKind, string, bool) {
	if t, ok := strings.CutPrefix(p, UserPrincipalPrefix); ok {
		return kindUser, t, true
	}
	if t, ok := strings.CutPrefix(p, AgentPrincipalPrefix); ok {
		return kindAgent, t, true
	}
	return kindNone, p, false
}

// IsReservedPrincipalPrefix reports whether name starts with a prefix that
// principal entries interpret (group:, user:, agent:, oidc:), so it cannot be
// used as a plain agent or principal name.
func IsReservedPrincipalPrefix(name string) bool {
	for _, p := range []string{"group:", UserPrincipalPrefix, AgentPrincipalPrefix, "oidc:"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func validateTypedTarget(target string) error {
	if strings.TrimSpace(target) == "" || strings.TrimSpace(target) != target {
		return errors.New("typed principal name must not be empty or padded")
	}
	if IsReservedPrincipalPrefix(target) {
		return errors.New("typed principal name must not carry another principal prefix")
	}
	return nil
}

// memberMatches reports whether group member m denotes the caller.
func memberMatches(m, subject, username string, kind principalKind) bool {
	if k, target, typed := splitTypedPrincipal(m); typed {
		if !kindMatches(k, kind) {
			return false
		}
		m = target
	}
	return (subject != "" && m == subject) || (username != "" && m == username)
}

// matchName matches a bare principal entry ("*", "prefix*", or exact name).
func matchName(entry, subject, username string) bool {
	if entry == "*" {
		return true
	}
	if prefix, ok := principalPrefix(entry); ok {
		return strings.HasPrefix(subject, prefix) || strings.HasPrefix(username, prefix)
	}
	return (subject != "" && entry == subject) || (username != "" && entry == username)
}

// principalPrefix returns the prefix of a rule principal such as
// "local-worker-*", which covers every name that starts with "local-worker-".
func principalPrefix(principal string) (string, bool) {
	prefix, ok := strings.CutSuffix(principal, "*")
	if !ok || prefix == "" || strings.Contains(prefix, "*") || IsReservedPrincipalPrefix(prefix) {
		return "", false
	}
	return prefix, true
}

func isNullJSON(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeStrict(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("unexpected trailing data")
	}
	return nil
}

// LoadFile reads, parses, and validates a policy file from disk.
func LoadFile(filePath string) (*Policy, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("read policy file %s: %w", filePath, err)
	}
	return Parse(data)
}

// EffectiveGroups returns the deduplicated, sorted union of tokenGroups and any
// policy groups that list subject or username as a member.
func (p *Policy) EffectiveGroups(subject, username string, tokenGroups []string) []string {
	return p.effectiveGroups(subject, username, kindNone, tokenGroups)
}

// EffectiveGroupsWithAuthMethod is EffectiveGroups where typed members
// ("user:x", "agent:x") count only for callers of the matching auth method.
func (p *Policy) EffectiveGroupsWithAuthMethod(subject, username, authMethod string, tokenGroups []string) []string {
	return p.effectiveGroups(subject, username, kindForAuthMethod(authMethod), tokenGroups)
}

func (p *Policy) effectiveGroups(subject, username string, kind principalKind, tokenGroups []string) []string {
	set := make(map[string]struct{}, len(tokenGroups))
	for _, g := range tokenGroups {
		if g = strings.TrimSpace(g); g != "" {
			set[g] = struct{}{}
		}
	}
	if p != nil {
		for groupName, members := range p.Groups {
			for _, m := range members {
				if memberMatches(m, subject, username, kind) {
					set[groupName] = struct{}{}
					break
				}
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for g := range set {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}

// Can reports whether the caller (identified by subject, username, tokenGroups,
// and optional callerTeam) is allowed to exercise capability on targetTeam.
// Default is deny if policy is nil or no rule matches.
//
// Team matching semantics:
//   - "*" matches any targetTeam (including "" for global operations).
//   - "self" matches only when callerTeam != "" and targetTeam == callerTeam.
//     Callers with no team (callerTeam == "") receive no rights from "self" rules.
//   - Any other pattern matches targetTeam != "" via path.Match.
//
// A team "*" rule with policy:manage or policy:admin also grants what
// AdminTierCovers says; with any other team pattern it doesn't.
//
// Can does not know the caller's auth method, so typed principals ("user:x",
// "agent:x") never match; use CanWithAuthMethod for authenticated callers.
func (p *Policy) Can(subject, username string, tokenGroups []string, capability, targetTeam, callerTeam string) bool {
	return p.MatchRule(subject, username, tokenGroups, capability, targetTeam, callerTeam) >= 0
}

// CanWithAuthMethod is Can for a caller authenticated with authMethod ("oidc",
// "mtls", or "api_key"): "user:" principals match only OIDC callers and
// "agent:" principals only mTLS and API key callers. Bare principals match
// every auth method.
func (p *Policy) CanWithAuthMethod(subject, username string, tokenGroups []string, authMethod, capability, targetTeam, callerTeam string) bool {
	return p.MatchRuleWithAuthMethod(subject, username, tokenGroups, authMethod, capability, targetTeam, callerTeam) >= 0
}

// MatchRule returns the index of the first rule in p.Hive that grants the
// request, or -1 when the request is denied (same semantics as Can).
func (p *Policy) MatchRule(subject, username string, tokenGroups []string, capability, targetTeam, callerTeam string) int {
	return p.matchRule(subject, username, tokenGroups, kindNone, capability, targetTeam, callerTeam)
}

// MatchRuleWithAuthMethod is MatchRule with CanWithAuthMethod semantics.
func (p *Policy) MatchRuleWithAuthMethod(subject, username string, tokenGroups []string, authMethod, capability, targetTeam, callerTeam string) int {
	return p.matchRule(subject, username, tokenGroups, kindForAuthMethod(authMethod), capability, targetTeam, callerTeam)
}

func (p *Policy) matchRule(subject, username string, tokenGroups []string, kind principalKind, capability, targetTeam, callerTeam string) int {
	if p == nil {
		return -1
	}
	capability = CanonicalCapability(capability)
	if _, valid := KnownCapabilities[capability]; !valid {
		return -1
	}

	groups := p.effectiveGroups(subject, username, kind, tokenGroups)
	groupSet := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		groupSet[g] = struct{}{}
	}

	explicit := IsExplicitOnlyCapability(capability)
	for i, rule := range p.Hive {
		if explicit {
			rule = explicitRule(rule)
		}
		if !matchTeam(rule.Team, targetTeam, callerTeam) {
			continue
		}
		if !matchCapability(rule.Capabilities, capability) && !adminRuleCovers(rule, capability) {
			continue
		}
		if matchesPrincipal(rule.Principals, subject, username, kind, groupSet) {
			return i
		}
	}
	return -1
}

// adminRuleCovers reports whether rule makes its principals admins of the
// whole Fort whose tier includes capability.
func adminRuleCovers(rule Rule, capability string) bool {
	return rule.Team == "*" && slices.ContainsFunc(rule.Capabilities, func(c string) bool {
		return AdminTierCovers(c, capability)
	})
}

// explicitRule is rule without its wildcard capabilities and principals.
func explicitRule(rule Rule) Rule {
	wildcard := func(s string) bool { return strings.HasSuffix(s, "*") }
	rule.Capabilities = slices.DeleteFunc(slices.Clone(rule.Capabilities), wildcard)
	rule.Principals = slices.DeleteFunc(slices.Clone(rule.Principals), wildcard)
	return rule
}

func matchTeam(pattern, targetTeam, callerTeam string) bool {
	switch pattern {
	case "*":
		return true
	case "self":
		return callerTeam != "" && targetTeam != "" && targetTeam == callerTeam
	default:
		if targetTeam == "" {
			return false
		}
		matched, err := path.Match(pattern, targetTeam)
		return err == nil && matched
	}
}

// matchCapability reports whether caps names want or "*". It knows nothing of
// the admin tier: Guard uses it to tell super-admins from other admins.
func matchCapability(caps []string, want string) bool {
	for _, c := range caps {
		if c == "*" || SameCapability(c, want) {
			return true
		}
	}
	return false
}

func matchesPrincipal(principals []string, subject, username string, kind principalKind, groupSet map[string]struct{}) bool {
	for _, entry := range principals {
		if strings.HasPrefix(entry, "group:") {
			if _, ok := groupSet[strings.TrimPrefix(entry, "group:")]; ok {
				return true
			}
			continue
		}
		if k, target, typed := splitTypedPrincipal(entry); typed {
			if kindMatches(k, kind) && matchName(target, subject, username) {
				return true
			}
			continue
		}
		if matchName(entry, subject, username) {
			return true
		}
	}
	return false
}
