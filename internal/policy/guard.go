// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"slices"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// SuperAdminGroup is always treated as a protected group.
const SuperAdminGroup = "admin"

// Guard evaluates the two-tier admin boundary (Decision 0047) over a policy
// snapshot: which principals and groups are protected and which rules are
// privileged. Only policy:admin callers may touch protected/privileged items.
//
// A Guard built with NewGuardWithContext also knows the humans Hive has seen
// authenticate with OIDC, with the groups their tokens carried, so admins
// whose rights come only from token groups are protected too. WithBundles adds
// Hive's central bundle assignments, for admins whose rights come from those.
//
// An "admin" below is a super-admin (policy:admin or a bootstrap admin) or a
// delegated admin (policy:manage).
type Guard struct {
	pol             *Policy
	protectedFlag   map[string]bool
	bootstrapAdmins map[string]struct{}
	// oidcPrincipals are the observed OIDC humans.
	oidcPrincipals []domain.OIDCPrincipal
	// knownHumans holds every observed OIDC subject and username plus the
	// reserved human names.
	knownHumans map[string]struct{}

	// Set by WithBundles.
	bundles  *BundleSnapshot
	rules    *BundleRules
	subjects []GuardSubject
	// bundleHolders lists, per capability of adminCapabilities, who holds it
	// through a central bundle assignment.
	bundleHolders map[string]map[bundleHolder]struct{}

	// admins caches isPrivileged. A Guard serves one request and is not safe
	// for concurrent use.
	admins map[bundleHolder]bool
}

// NewGuard builds a Guard from a DB snapshot and the bootstrap admin set.
func NewGuard(snap *domain.PolicySnapshot, bootstrapAdmins map[string]struct{}) *Guard {
	return NewGuardWithContext(snap, bootstrapAdmins, nil, nil)
}

// NewGuardWithContext builds a Guard that also knows the observed OIDC
// principals (whose token groups count toward their rights) and further
// reserved human names, such as the local-mode user or user team members.
func NewGuardWithContext(snap *domain.PolicySnapshot, bootstrapAdmins map[string]struct{}, oidcPrincipals []domain.OIDCPrincipal, reservedHumans []string) *Guard {
	g := &Guard{
		pol:             FromSnapshot(snap),
		protectedFlag:   map[string]bool{},
		bootstrapAdmins: bootstrapAdmins,
		knownHumans:     map[string]struct{}{},
		admins:          map[bundleHolder]bool{},
	}
	if snap != nil {
		for _, grp := range snap.Groups {
			if grp.Protected {
				g.protectedFlag[grp.Name] = true
			}
		}
	}
	for _, p := range oidcPrincipals {
		if p.Subject == "" {
			continue
		}
		g.oidcPrincipals = append(g.oidcPrincipals, p)
		g.knownHumans[p.Subject] = struct{}{}
		if p.Username != "" {
			g.knownHumans[p.Username] = struct{}{}
		}
	}
	for _, h := range reservedHumans {
		if h = strings.TrimSpace(h); h != "" {
			g.knownHumans[h] = struct{}{}
		}
	}
	return g
}

// Policy returns the policy that g evaluates.
func (g *Guard) Policy() *Policy { return g.pol }

// RuleIsPrivilegedGrant reports whether a rule that grants caps on team
// grants any protected capability.
func RuleIsPrivilegedGrant(team string, caps []string) bool {
	return slices.ContainsFunc(caps, func(c string) bool { return IsPrivilegedCapabilityOn(c, team) })
}

// IsProtectedGroup reports whether group name is protected: flagged in the
// DB, named "admin", referenced by any rule granting a protected capability
// (this covers OIDC-only groups with no DB row), or with an admin among its
// members or among the humans whose tokens carry it.
func (g *Guard) IsProtectedGroup(name string) bool {
	if name == SuperAdminGroup || g.protectedFlag[name] {
		return true
	}
	ref := "group:" + name
	for _, r := range g.pol.Hive {
		if RuleIsPrivilegedGrant(r.Team, r.Capabilities) && slices.Contains(r.Principals, ref) {
			return true
		}
	}
	if slices.ContainsFunc(g.pol.Groups[name], g.IsPrivilegedPrincipal) {
		return true
	}
	return slices.ContainsFunc(g.oidcPrincipals, func(p domain.OIDCPrincipal) bool {
		return slices.Contains(p.Groups, name) && g.isPrivileged(p.Subject, kindUser)
	})
}

// IsKnownHuman reports whether principal (bare or "user:" form) names a human:
// an observed OIDC subject or username, or a reserved human name.
func (g *Guard) IsKnownHuman(principal string) bool {
	if k, target, typed := splitTypedPrincipal(principal); typed {
		if k != kindUser {
			return false
		}
		principal = target
	}
	if principal == "" {
		return false
	}
	_, ok := g.knownHumans[principal]
	return ok
}

// IsReferencedPrincipal reports whether principal is named exactly (bare,
// "user:" or "agent:" form) as a rule principal, a group member or the target
// of a central bundle assignment.
func (g *Guard) IsReferencedPrincipal(principal string) bool {
	if principal == "" {
		return false
	}
	named := func(entry string) bool {
		if _, target, typed := splitTypedPrincipal(entry); typed {
			entry = target
		}
		return entry == principal
	}
	for _, r := range g.pol.Hive {
		for _, p := range r.Principals {
			if named(p) {
				return true
			}
		}
	}
	for _, members := range g.pol.Groups {
		for _, m := range members {
			if named(m) {
				return true
			}
		}
	}
	return g.bundles != nil && slices.ContainsFunc(g.bundles.Assignments, func(a domain.BundleAssignment) bool {
		return a.Target == principal
	})
}

// candidate is one way a name can authenticate: as itself (subject and
// username), or as an observed OIDC human with that subject or username.
type candidate struct {
	subject, username string
	groups            []string
	kind              principalKind
}

// candidates lists the identities name may stand for when used as kind.
func (g *Guard) candidates(name string, kind principalKind) []candidate {
	self := candidate{subject: name, username: name, kind: kind}
	out := []candidate{}
	if kind == kindAgent {
		return append(out, self)
	}
	for _, p := range g.oidcPrincipals {
		if p.Subject != name && p.Username != name {
			continue
		}
		self.groups = append(self.groups, p.Groups...)
		out = append(out, candidate{subject: p.Subject, username: p.Username, groups: p.Groups, kind: kindUser})
	}
	return append(out, self)
}

// holdsAny reports whether name, used as kind, is granted any of the
// global-only capabilities caps by any rule on any team or by a central
// bundle assignment. Group memberships come from the policy and,
// for humans, from the token groups observed for name.
func (g *Guard) holdsAny(name string, kind principalKind, caps ...string) bool {
	for _, c := range g.candidates(name, kind) {
		if g.holdsByBundle(c, caps) {
			return true
		}
		groups := g.pol.effectiveGroups(c.subject, c.username, c.kind, c.groups)
		set := make(map[string]struct{}, len(groups))
		for _, x := range groups {
			set[x] = struct{}{}
		}
		for _, r := range g.pol.Hive {
			granted := false
			for _, want := range caps {
				if matchCapability(r.Capabilities, want) {
					granted = true
					break
				}
			}
			if granted && matchesPrincipal(r.Principals, c.subject, c.username, c.kind, set) {
				return true
			}
		}
	}
	return false
}

// parsePrincipal splits a principal argument into its name and the kind of
// caller it denotes (kindAny for bare names).
func parsePrincipal(principal string) (string, principalKind) {
	if k, target, typed := splitTypedPrincipal(principal); typed {
		return target, k
	}
	return principal, kindAny
}

// IsBootstrapAdmin reports whether principal is a configured bootstrap admin.
func (g *Guard) IsBootstrapAdmin(principal string) bool {
	_, ok := g.bootstrapAdmins[principal]
	return ok
}

// IsProtectedPrincipal reports whether principal (bare, "user:" or "agent:"
// form) is a bootstrap admin or holds policy:admin (directly, via "*", via a
// policy group, via observed OIDC token groups, or via a central bundle
// assignment).
func (g *Guard) IsProtectedPrincipal(principal string) bool {
	name, kind := parsePrincipal(principal)
	return g.isProtected(name, kind)
}

func (g *Guard) isProtected(name string, kind principalKind) bool {
	if name == "" {
		return false
	}
	if g.IsBootstrapAdmin(name) {
		return true
	}
	return g.holdsAny(name, kind, "policy:admin")
}

// prefixCoversAdmin reports whether any admin of kind starts with prefix.
// Names that the policy does not list count too when a rule grants an admin
// capability to "*" or to an overlapping prefix.
func (g *Guard) prefixCoversAdmin(prefix string, kind principalKind) bool {
	covers := func(name string) bool {
		n, k := parsePrincipal(name)
		if k != kindAny && !kindMatches(k, kind) {
			return false
		}
		return strings.HasPrefix(n, prefix) && g.isPrivileged(n, kind)
	}
	for name := range g.bootstrapAdmins {
		if covers(name) {
			return true
		}
	}
	for name := range g.knownHumans {
		if kind != kindAgent && covers(name) {
			return true
		}
	}
	for _, holders := range g.bundleHolders {
		for h := range holders {
			if kindMatches(h.kind, kind) && strings.HasPrefix(h.name, prefix) {
				return true
			}
		}
	}
	for _, members := range g.pol.Groups {
		if slices.ContainsFunc(members, covers) {
			return true
		}
	}
	for _, r := range g.pol.Hive {
		if !matchCapability(r.Capabilities, "policy:admin") && !matchCapability(r.Capabilities, "policy:manage") {
			continue
		}
		for _, p := range r.Principals {
			if strings.HasPrefix(p, "group:") {
				continue
			}
			entry, k := parsePrincipal(p)
			if k != kindAny && !kindMatches(k, kind) {
				continue
			}
			if entry == "*" || covers(entry) {
				return true
			}
			if other, ok := principalPrefix(entry); ok && (strings.HasPrefix(other, prefix) || strings.HasPrefix(prefix, other)) {
				return true
			}
		}
	}
	return false
}

// IsPrivilegedPrincipal reports whether principal is an admin of either tier:
// protected (IsProtectedPrincipal) or a holder of policy:manage.
func (g *Guard) IsPrivilegedPrincipal(principal string) bool {
	name, kind := parsePrincipal(principal)
	return g.isPrivileged(name, kind)
}

func (g *Guard) isPrivileged(name string, kind principalKind) bool {
	if name == "" {
		return false
	}
	key := bundleHolder{name: name, kind: kind}
	admin, seen := g.admins[key]
	if !seen {
		admin = g.isProtected(name, kind) || g.holdsAny(name, kind, "policy:manage")
		g.admins[key] = admin
	}
	return admin
}

// RuleRequiresAdmin reports whether creating, editing, or deleting a rule on
// team with these principals and capabilities requires policy:admin: it
// grants a protected capability, or it applies to an admin of either tier,
// by name, through a group, or through a wildcard or prefix.
func (g *Guard) RuleRequiresAdmin(team string, principals, caps []string) (bool, string) {
	for _, c := range caps {
		if IsPrivilegedCapabilityOn(c, team) {
			return true, "rule grants privileged capability " + c
		}
	}
	for _, p := range principals {
		p = strings.TrimSpace(p)
		if strings.HasPrefix(p, "group:") {
			if name := strings.TrimPrefix(p, "group:"); g.IsProtectedGroup(name) {
				return true, "rule references protected group " + name
			}
			continue
		}
		name, kind := parsePrincipal(p)
		if name == "*" {
			return true, "rule principal " + p + " covers admins"
		}
		if prefix, ok := principalPrefix(name); ok {
			if g.prefixCoversAdmin(prefix, kind) {
				return true, "rule references protected principals matching " + p
			}
			continue
		}
		if g.isPrivileged(name, kind) {
			return true, "rule references protected principal " + p
		}
	}
	return false, ""
}
