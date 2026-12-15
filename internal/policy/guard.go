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
type Guard struct {
	pol             *Policy
	protectedFlag   map[string]bool
	bootstrapAdmins map[string]struct{}
}

// NewGuard builds a Guard from a DB snapshot and the bootstrap admin set.
func NewGuard(snap *domain.PolicySnapshot, bootstrapAdmins map[string]struct{}) *Guard {
	g := &Guard{
		pol:             FromSnapshot(snap),
		protectedFlag:   map[string]bool{},
		bootstrapAdmins: bootstrapAdmins,
	}
	if snap != nil {
		for _, grp := range snap.Groups {
			if grp.Protected {
				g.protectedFlag[grp.Name] = true
			}
		}
	}
	return g
}

// RuleIsPrivilegedGrant reports whether caps contains any privileged capability.
func RuleIsPrivilegedGrant(caps []string) bool {
	for _, c := range caps {
		if IsPrivilegedCapability(c) {
			return true
		}
	}
	return false
}

// IsProtectedGroup reports whether group name is protected: flagged in the
// DB, named "admin", or referenced by any rule granting a privileged
// capability (this covers OIDC-only groups with no DB row).
func (g *Guard) IsProtectedGroup(name string) bool {
	if name == SuperAdminGroup || g.protectedFlag[name] {
		return true
	}
	ref := "group:" + name
	for _, r := range g.pol.Hive {
		if !RuleIsPrivilegedGrant(r.Capabilities) {
			continue
		}
		for _, p := range r.Principals {
			if p == ref {
				return true
			}
		}
	}
	return false
}

// holdsAny reports whether principal (as subject and username, with DB group
// memberships only) is granted any capability in caps by any rule, on any team.
func (g *Guard) holdsAny(principal string, caps ...string) bool {
	groups := g.pol.EffectiveGroups(principal, principal, nil)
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
		if granted && matchesPrincipal(r.Principals, principal, principal, set) {
			return true
		}
	}
	return false
}

// IsBootstrapAdmin reports whether principal is a configured bootstrap admin.
func (g *Guard) IsBootstrapAdmin(principal string) bool {
	_, ok := g.bootstrapAdmins[principal]
	return ok
}

// IsProtectedPrincipal reports whether principal is a bootstrap admin or holds
// policy:admin (directly, via "*", or via a DB group) in the policy.
func (g *Guard) IsProtectedPrincipal(principal string) bool {
	if principal == "" {
		return false
	}
	if g.IsBootstrapAdmin(principal) {
		return true
	}
	return g.holdsAny(principal, "policy:admin")
}

// prefixCoversProtected reports whether any protected principal starts with
// prefix. Names that the policy does not list count too when a rule grants
// policy:admin to "*" or to an overlapping prefix.
func (g *Guard) prefixCoversProtected(prefix string) bool {
	covers := func(name string) bool {
		return strings.HasPrefix(name, prefix) && g.IsProtectedPrincipal(name)
	}
	for name := range g.bootstrapAdmins {
		if covers(name) {
			return true
		}
	}
	for _, members := range g.pol.Groups {
		if slices.ContainsFunc(members, covers) {
			return true
		}
	}
	for _, r := range g.pol.Hive {
		if !matchCapability(r.Capabilities, "policy:admin") {
			continue
		}
		for _, p := range r.Principals {
			if p == "*" || covers(p) {
				return true
			}
			if other, ok := principalPrefix(p); ok && (strings.HasPrefix(other, prefix) || strings.HasPrefix(prefix, other)) {
				return true
			}
		}
	}
	return false
}

// IsPrivilegedPrincipal reports whether principal is protected or holds any
// privileged capability (policy:manage, policy:admin, or "*").
func (g *Guard) IsPrivilegedPrincipal(principal string) bool {
	if g.IsProtectedPrincipal(principal) {
		return true
	}
	return g.holdsAny(principal, "policy:manage", "policy:admin")
}

// RuleRequiresAdmin reports whether creating, editing, or deleting a rule with
// these principals and capabilities requires policy:admin: it grants a
// privileged capability or references a protected principal or group.
func (g *Guard) RuleRequiresAdmin(principals, caps []string) (bool, string) {
	for _, c := range caps {
		if IsPrivilegedCapability(c) {
			return true, "rule grants privileged capability " + c
		}
	}
	for _, p := range principals {
		p = strings.TrimSpace(p)
		if p == "*" {
			continue
		}
		if strings.HasPrefix(p, "group:") {
			if name := strings.TrimPrefix(p, "group:"); g.IsProtectedGroup(name) {
				return true, "rule references protected group " + name
			}
			continue
		}
		if prefix, ok := principalPrefix(p); ok {
			if g.prefixCoversProtected(prefix) {
				return true, "rule references protected principals matching " + p
			}
			continue
		}
		if g.IsProtectedPrincipal(p) {
			return true, "rule references protected principal " + p
		}
	}
	return false, ""
}
