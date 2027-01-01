// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"maps"
	"path"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Hive applies Hive's central bundle assignments (and the bundles they name)
// to its own authorization, in addition to its own rules: the two only add.

// TeamScopeKey is Hive's only scope key. Values are "*", "self" or
// "team:<id>" (a team ID or slug, "*" globs allowed).
const TeamScopeKey = "team"

const roleWriteCapability = "role:write"

// wildcardExcluded are the capabilities that a wildcard resource in a bundle
// ("*:*:manage") never gives: a bundle must name them, so that a broad bundle
// doesn't hand them out unnoticed. This says nothing about who may grant them;
// see PrivilegedCapabilities.
var wildcardExcluded = map[string]struct{}{
	"policy:admin":          {},
	"policy:manage":         {},
	"agent:manage":          {},
	"agent:wake":            {},
	"role:lock":             {},
	roleWriteCapability:     {}, // unless limited to a named team
	"profile:resolve":       {},
	"history:purge":         {},
	"device:use":            {},
	"directory:read":        {},
	"project:lead:manage":   {},
	"provisioning:delegate": {},
	"agent:worker-enroll":   {},
}

// isNamedTeamScope reports whether a grant or assignment scope limits Hive to
// one named team: "self" or "team:<id or slug>" without globs. Every glob
// counts as unnamed, since whether it matches all teams ("?*", "[a-z]*") can't
// be told from its form.
func isNamedTeamScope(scope map[string]string) bool {
	v := scope[TeamScopeKey]
	if v == "self" {
		return true
	}
	name, ok := strings.CutPrefix(v, "team:")
	return ok && name != "" && !strings.ContainsAny(name, `*?[\`)
}

// BundleSnapshot is a consistent copy of the shared bundles and Hive's
// central assignments.
type BundleSnapshot struct {
	Revision    int64
	Bundles     map[string]*domain.PolicyBundle
	Assignments []domain.BundleAssignment
}

// NewBundleSnapshot indexes bundles by name.
func NewBundleSnapshot(rev int64, bundles []domain.PolicyBundle, assignments []domain.BundleAssignment) *BundleSnapshot {
	s := &BundleSnapshot{Revision: rev, Bundles: make(map[string]*domain.PolicyBundle, len(bundles)), Assignments: assignments}
	for i := range bundles {
		s.Bundles[bundles[i].Name] = &bundles[i]
	}
	return s
}

// Targets reports whether any assignment targets a team ("team:<slug>") or a
// role ("role:<name>"), so callers can skip the lookups they need.
func (s *BundleSnapshot) Targets() (teams, roles bool) {
	if s == nil {
		return false, false
	}
	for _, a := range s.Assignments {
		switch {
		case strings.HasPrefix(a.Target, "team:"):
			teams = true
		case strings.HasPrefix(a.Target, "role:"):
			roles = true
		}
	}
	return teams, roles
}

// TeamRef identifies a team for scope matching.
type TeamRef struct {
	ID   string
	Slug string
}

// BundleCaller is who a central assignment may target.
type BundleCaller struct {
	// Names are the names an agent-name target matches (agent ID and name).
	// Empty for humans: assignments name agents, not people.
	Names []string
	// TeamSlugs are the slugs of the teams the caller is an effective
	// member of ("team:<slug>" targets).
	TeamSlugs []string
	// Roles are the names of the roles the caller holds ("role:<name>").
	Roles []string
	// Team is the caller's own team ("self" scopes), nil for none.
	Team *TeamRef
}

// BundleSource names the central assignment and bundle grant that allowed a
// request (workfort.policy.v1 GrantSource, kind "bundle").
type BundleSource struct {
	// Assignment is "hive:<assignment id>".
	Assignment       string
	Bundle           string
	MatchedPrincipal string
	Grant            domain.BundleGrant
	AssignmentScope  map[string]string
}

// MatchBundles returns the first central assignment grant that gives caller
// capability on target (nil = global), or nil when none does.
//
//   - A grant applies to Hive when its service part is "hive" or "*".
//   - A wildcard resource ("*:*:read", "hive:*:manage") never matches a
//     capability of wildcardExcluded (nor role:write, unless the grant or the
//     assignment is limited to a named team); a wildcard service with exact
//     resource and action ("*:policy:admin") does.
//   - policy:manage and policy:admin, named by an unscoped grant of an unscoped
//     assignment, also give what AdminTierCovers says.
//   - The assignment scope and the grant scope both apply. Hive's only scope
//     key is "team"; a grant with any other key doesn't apply to Hive.
//   - Global-only capabilities (GlobalOnlyCapabilities) come only from
//     unscoped assignments and grants; all others may be scoped;
//     a scope whose every value is "*" counts as unscoped (domain.IsUnscoped).
func MatchBundles(snap *BundleSnapshot, caller BundleCaller, capability string, target *TeamRef) *BundleSource {
	if snap == nil {
		return nil
	}
	capability = CanonicalCapability(capability)
	if _, ok := KnownCapabilities[capability]; !ok {
		return nil
	}
	if IsExplicitOnlyCapability(capability) {
		return nil
	}
	globalOnly := IsGlobalOnlyCapability(capability)
	for _, a := range snap.Assignments {
		if !callerMatchesTarget(caller, a.Target) {
			continue
		}
		if globalOnly && !domain.IsUnscoped(a.Scope) {
			continue
		}
		if !scopeAllows(a.Scope, caller.Team, target) {
			continue
		}
		bundle := snap.Bundles[a.Bundle]
		if bundle == nil {
			continue
		}
		for _, g := range bundle.Grants {
			if globalOnly && !domain.IsUnscoped(g.Scope) {
				continue
			}
			named := capability == roleWriteCapability && (isNamedTeamScope(a.Scope) || isNamedTeamScope(g.Scope))
			if !hiveGrantMatches(g.Permission, capability, named) && !adminGrantCovers(a, g, capability) {
				continue
			}
			if !scopeAllows(g.Scope, caller.Team, target) {
				continue
			}
			return &BundleSource{
				Assignment:       HiveService + ":" + a.ID,
				Bundle:           bundle.Name,
				MatchedPrincipal: a.Target,
				Grant:            domain.BundleGrant{Permission: g.Permission, Scope: maps.Clone(g.Scope)},
				AssignmentScope:  maps.Clone(a.Scope),
			}
		}
	}
	return nil
}

// adminGrantCovers reports whether grant g of assignment a names an admin
// capability of Hive for the whole Fort whose tier includes capability.
func adminGrantCovers(a domain.BundleAssignment, g domain.BundleGrant, capability string) bool {
	return domain.IsUnscoped(a.Scope) && domain.IsUnscoped(g.Scope) &&
		AdminTierCovers(strings.TrimPrefix(g.Permission, "*:"), capability)
}

func callerMatchesTarget(c BundleCaller, target string) bool {
	if slug, ok := strings.CutPrefix(target, "team:"); ok {
		return containsString(c.TeamSlugs, slug)
	}
	if role, ok := strings.CutPrefix(target, "role:"); ok {
		return containsString(c.Roles, role)
	}
	return target != "" && containsString(c.Names, target)
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v != "" && v == s {
			return true
		}
	}
	return false
}

// hiveGrantMatches reports whether the canonical bundle permission perm
// grants Hive capability (in Hive's own form). A wildcard resource doesn't
// match one of wildcardExcluded, except role:write limited to a named team.
func hiveGrantMatches(perm, capability string, namedTeam bool) bool {
	if SameCapability(perm, capability) {
		return true
	}
	svc, rest, ok := strings.Cut(perm, ":")
	if !ok || (svc != HiveService && svc != "*") {
		return false
	}
	if rest == capability {
		return true
	}
	res, act, ok := strings.Cut(rest, ":")
	if !ok || res != "*" {
		return false
	}
	if _, excluded := wildcardExcluded[capability]; excluded && !(capability == roleWriteCapability && namedTeam) {
		return false
	}
	return act == capability[strings.LastIndex(capability, ":")+1:]
}

// scopeAllows reports whether every entry of scope admits target. "*"
// admits everything, global checks included; "self" admits the caller's own
// team; "team:<pattern>" admits a team whose ID or slug matches the pattern.
func scopeAllows(scope map[string]string, callerTeam, target *TeamRef) bool {
	for k, v := range scope {
		if k != TeamScopeKey || !teamScopeMatches(v, callerTeam, target) {
			return false
		}
	}
	return true
}

func teamScopeMatches(v string, callerTeam, target *TeamRef) bool {
	switch v {
	case "*":
		return true
	case "self":
		return callerTeam != nil && target != nil && callerTeam.ID != "" && callerTeam.ID == target.ID
	}
	pattern, ok := strings.CutPrefix(v, "team:")
	if !ok || pattern == "" || target == nil {
		return false
	}
	for _, s := range []string{target.ID, target.Slug} {
		if s == "" {
			continue
		}
		if m, err := path.Match(pattern, s); err == nil && m {
			return true
		}
	}
	return false
}
