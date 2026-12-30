// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// GuardSubject is an agent or a human that a central bundle assignment can
// reach, with the teams and roles that decide it.
type GuardSubject struct {
	// Human marks an OIDC user; otherwise the subject is an agent.
	Human bool
	// ID is the agent ID or the OIDC sub.
	ID string
	// Name is the agent's name or the human's username.
	Name string
	// TeamSlugs are the teams the subject is an effective member of.
	TeamSlugs []string
	// Roles are the names of the roles an agent holds.
	Roles []string
}

func (s GuardSubject) matches(target string) bool {
	c := BundleCaller{TeamSlugs: s.TeamSlugs, Roles: s.Roles}
	if !s.Human {
		c.Names = []string{s.ID, s.Name}
	}
	return callerMatchesTarget(c, target)
}

func (s GuardSubject) kind() principalKind {
	if s.Human {
		return kindUser
	}
	return kindAgent
}

// bundleHolder is a name as used by one kind of caller.
type bundleHolder struct {
	name string
	kind principalKind
}

// adminCapabilities make their holder an admin. The other global-only
// capabilities (directory:read) don't.
var adminCapabilities = []string{"policy:admin", "policy:manage"}

// WithBundles makes g aware of Hive's central bundle assignments: snap holds
// them, rules says which bundles are privileged, and subjects lists the
// agents and humans that team, role and name targets reach. It returns g.
func (g *Guard) WithBundles(snap *BundleSnapshot, rules *BundleRules, subjects []GuardSubject) *Guard {
	g.bundles, g.rules, g.subjects = snap, rules, subjects
	g.bundleHolders = map[string]map[bundleHolder]struct{}{}
	g.admins = map[bundleHolder]bool{}
	if snap == nil {
		return g
	}
	for _, capability := range adminCapabilities {
		holders := map[bundleHolder]struct{}{}
		for _, a := range snap.Assignments {
			// These capabilities ignore teams, so any caller that the target
			// matches will do.
			only := &BundleSnapshot{Bundles: snap.Bundles, Assignments: []domain.BundleAssignment{a}}
			if MatchBundles(only, targetCaller(a.Target), capability, nil) == nil {
				continue
			}
			if isNameTarget(a.Target) { // also when no such agent is registered
				holders[bundleHolder{a.Target, kindAgent}] = struct{}{}
			}
			for _, s := range subjects {
				if !s.matches(a.Target) {
					continue
				}
				for _, name := range []string{s.ID, s.Name} {
					if name != "" {
						holders[bundleHolder{name, s.kind()}] = struct{}{}
					}
				}
			}
		}
		g.bundleHolders[capability] = holders
	}
	return g
}

// isNameTarget reports whether an assignment target is an agent name.
func isNameTarget(target string) bool {
	return !strings.HasPrefix(target, "team:") && !strings.HasPrefix(target, "role:")
}

// targetCaller returns a caller that target matches.
func targetCaller(target string) BundleCaller {
	if slug, ok := strings.CutPrefix(target, "team:"); ok {
		return BundleCaller{TeamSlugs: []string{slug}}
	}
	if role, ok := strings.CutPrefix(target, "role:"); ok {
		return BundleCaller{Roles: []string{role}}
	}
	return BundleCaller{Names: []string{target}}
}

// holdsByBundle reports whether c holds any of caps (of adminCapabilities)
// through a central bundle assignment.
func (g *Guard) holdsByBundle(c candidate, caps []string) bool {
	for _, capability := range caps {
		holders := g.bundleHolders[capability]
		for _, name := range []string{c.subject, c.username} {
			for _, kind := range []principalKind{kindUser, kindAgent} {
				if _, ok := holders[bundleHolder{name, kind}]; ok && kindMatches(kind, c.kind) {
					return true
				}
			}
		}
	}
	return false
}

// TargetCoversAdmin reports whether an assignment target ("team:<slug>",
// "role:<name>" or an agent name) applies to an admin of either tier.
func (g *Guard) TargetCoversAdmin(target string) bool {
	if isNameTarget(target) && g.IsPrivilegedPrincipal(target) {
		return true
	}
	return slices.ContainsFunc(g.subjects, func(s GuardSubject) bool {
		return s.matches(target) &&
			(g.isPrivileged(s.ID, s.kind()) || (s.Human && g.isPrivileged(s.Name, kindUser)))
	})
}

// TargetIsPrivileged reports whether whoever an assignment target reaches
// gets a protected permission from it: a privileged bundle is assigned to the
// target, or a rule that names it grants a protected capability.
func (g *Guard) TargetIsPrivileged(target string) bool {
	for _, r := range g.pol.Hive {
		if slices.Contains(r.Principals, target) && RuleIsPrivilegedGrant(r.Team, r.Capabilities) {
			return true
		}
	}
	return g.bundles != nil && slices.ContainsFunc(g.bundles.Assignments, func(a domain.BundleAssignment) bool {
		b := g.bundles.Bundles[a.Bundle]
		return a.Target == target && b != nil && g.rules.AnyPrivileged(b.Grants)
	})
}

// subject returns the agent named id, also when it is not registered.
func (g *Guard) subject(id string) GuardSubject {
	for _, s := range g.subjects {
		if !s.Human && s.ID == id {
			return s
		}
	}
	return GuardSubject{ID: id}
}

// AgentRights reports whether agent id has any right at all, and where the
// first one found comes from: a policy group, a rule or a central bundle
// assignment, including those for everyone.
func (g *Guard) AgentRights(id string) (string, bool) {
	groups := g.pol.effectiveGroups(id, id, kindAgent, nil)
	if len(groups) > 0 {
		return "policy group " + groups[0], true
	}
	for _, r := range g.pol.Hive {
		if matchesPrincipal(r.Principals, id, id, kindAgent, nil) {
			return fmt.Sprintf("a policy rule for %s", strings.Join(r.Principals, ", ")), true
		}
	}
	if g.IsBootstrapAdmin(id) {
		return "bootstrap admin", true
	}
	if g.bundles != nil {
		s := g.subject(id)
		for _, a := range g.bundles.Assignments {
			if s.matches(a.Target) {
				return "bundle assignment " + a.ID, true
			}
		}
	}
	return "", false
}

// HasPrivilegedSelfScope reports whether agent id holds a protected
// capability on its own team ("self"), so that another primary team would
// move it there. Rules for every caller don't count: they give nobody in
// particular that right.
func (g *Guard) HasPrivilegedSelfScope(id string) bool {
	groups := map[string]struct{}{}
	for _, name := range g.pol.effectiveGroups(id, id, kindAgent, nil) {
		groups[name] = struct{}{}
	}
	for _, r := range g.pol.Hive {
		if r.Team != "self" || !RuleIsPrivilegedGrant(r.Team, r.Capabilities) {
			continue
		}
		named := slices.DeleteFunc(slices.Clone(r.Principals), func(p string) bool {
			name, _ := parsePrincipal(p)
			return name == "*"
		})
		if matchesPrincipal(named, id, id, kindAgent, groups) {
			return true
		}
	}
	if g.bundles == nil {
		return false
	}
	s := g.subject(id)
	for _, a := range g.bundles.Assignments {
		b := g.bundles.Bundles[a.Bundle]
		if b == nil || !s.matches(a.Target) {
			continue
		}
		for _, grant := range b.Grants {
			if (a.Scope[TeamScopeKey] == "self" || grant.Scope[TeamScopeKey] == "self") && g.rules.IsPrivileged(grant) {
				return true
			}
		}
	}
	return false
}
