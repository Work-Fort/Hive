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
// An "admin" below is a super-admin: a bootstrap admin or a holder of
// policy:admin. Holders of policy:manage are not protected from each other.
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

	// admins caches IsPrivilegedPrincipal. A Guard serves one request and is not safe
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

// RuleIsPrivilegedGrant reports whether a rule that grants caps grants any
// protected capability.
func RuleIsPrivilegedGrant(caps []string) bool {
	return slices.ContainsFunc(caps, IsPrivilegedCapability)
}

// IsProtectedGroup reports whether group name is protected: flagged in the
// DB, named "admin", or referenced by any rule granting a protected capability
// (this covers OIDC-only groups with no DB row). Having an admin as a member
// doesn't protect a group, since it gives its other members nothing.
func (g *Guard) IsProtectedGroup(name string) bool {
	return name == SuperAdminGroup || g.protectedFlag[name] || g.privilegedByRule(name)
}

// privilegedByRule reports whether a rule grants group name a protected
// capability.
func (g *Guard) privilegedByRule(name string) bool {
	ref := "group:" + name
	return slices.ContainsFunc(g.pol.Hive, func(r Rule) bool {
		return RuleIsPrivilegedGrant(r.Capabilities) && slices.Contains(r.Principals, ref)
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

// IsPrivilegedPrincipal reports whether principal (bare, "user:" or "agent:"
// form) is a super-admin: a bootstrap admin or a holder of policy:admin
// (directly, via "*", via a policy group, via observed OIDC token groups, or
// via a central bundle assignment).
func (g *Guard) IsPrivilegedPrincipal(principal string) bool {
	name, kind := parsePrincipal(principal)
	if name == "" {
		return false
	}
	key := bundleHolder{name: name, kind: kind}
	admin, seen := g.admins[key]
	if !seen {
		admin = g.IsBootstrapAdmin(name) || g.holdsAny(name, kind, adminCapabilities...)
		g.admins[key] = admin
	}
	return admin
}

// RuleRequiresAdmin reports whether creating, editing, or deleting a rule that
// grants caps requires policy:admin, and why. Whom the rule applies to doesn't
// matter.
func RuleRequiresAdmin(caps []string) (bool, string) {
	for _, c := range caps {
		if IsPrivilegedCapability(c) {
			return true, "rule grants privileged capability " + c
		}
	}
	return false, ""
}
