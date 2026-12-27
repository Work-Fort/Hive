// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// DefaultPrivilegedPermissions seeds the privileged permission names of
// other services (workfort.policy.v1 Capability.privileged) that Hive needs
// to mark shared bundles privileged. A "*" part matches any value of that
// part, so "combine:policy:*" covers every Combine policy action.
var DefaultPrivilegedPermissions = []string{
	"combine:policy:*",
	"combine:repo:forge_admin",
	"combine:agent-key:manage",
	"*:policy:admin",
	"*:policy:manage",
}

// BundleIssue is one validation problem of a bundle or an assignment, with
// a workfort.policy.v1 ValidationIssue code.
type BundleIssue struct {
	Code    string
	Path    string
	Message string
}

func (i BundleIssue) Error() string {
	if i.Path == "" {
		return i.Message
	}
	return i.Path + ": " + i.Message
}

// BundleRules validates shared bundle grants and computes Bundle.privileged.
type BundleRules struct {
	privileged []privilegedPermission
}

// privilegedPermission is one privileged <service>:<resource>:<action>.
type privilegedPermission struct {
	name [3]string
	// scopable: the permission also works limited to a team. Otherwise it
	// must be granted and assigned unscoped.
	scopable bool
	// unlessNamedTeam: a grant limited to a named team is not privileged.
	unlessNamedTeam bool
}

// NewBundleRules returns rules using Hive's PrivilegedCapabilities plus the
// given privileged names of other services (nil = DefaultPrivilegedPermissions).
func NewBundleRules(external []string) (*BundleRules, error) {
	if external == nil {
		external = DefaultPrivilegedPermissions
	}
	r := &BundleRules{}
	for capName := range PrivilegedCapabilities {
		if parts := strings.Split(capName, ":"); len(parts) == 2 {
			r.privileged = append(r.privileged, privilegedPermission{
				name: [3]string{HiveService, parts[0], parts[1]}, scopable: !IsGlobalOnlyCapability(capName),
			})
		}
	}
	r.privileged = append(r.privileged, privilegedPermission{
		name: [3]string{HiveService, "role", "write"}, scopable: true, unlessNamedTeam: true,
	})
	for _, name := range external {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		parts := strings.Split(name, ":")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
			return nil, fmt.Errorf("privileged permission %q: want <service>:<resource>:<action>", name)
		}
		r.privileged = append(r.privileged, privilegedPermission{name: [3]string{parts[0], parts[1], parts[2]}})
	}
	sort.Slice(r.privileged, func(i, j int) bool {
		return strings.Join(r.privileged[i].name[:], ":") < strings.Join(r.privileged[j].name[:], ":")
	})
	return r, nil
}

// CanonicalBundlePermission validates a bundle grant permission and returns
// its canonical three-part name. Two-part names are accepted as aliases of
// "hive:<resource>:<action>". "*" is allowed only as the whole service or
// resource part, never in the action, and the bare "*" is never valid in a
// bundle. Hive permissions must name a KnownCapability.
func CanonicalBundlePermission(perm string) (string, error) {
	perm = strings.TrimSpace(perm)
	if perm == "" {
		return "", fmt.Errorf("permission is empty")
	}
	if perm == "*" {
		return "", fmt.Errorf("the bare %q is not allowed in a bundle", "*")
	}
	// Hive capabilities are looked up, never derived: "team:memory:write"
	// already has three parts and is "hive:team:memory:write".
	if IsExplicitOnlyCapability(perm) {
		return "", fmt.Errorf("permission %q is given only by a rule that names it, never by a bundle", perm)
	}
	if IsKnownCapability(perm) {
		return HiveService + ":" + CanonicalCapability(perm), nil
	}
	parts := strings.Split(perm, ":")
	if len(parts) == 2 {
		parts = []string{"hive", parts[0], parts[1]}
	}
	if len(parts) != 3 {
		return "", fmt.Errorf("permission %q: want <service>:<resource>:<action>", perm)
	}
	for i, p := range parts {
		if p == "" {
			return "", fmt.Errorf("permission %q: empty part", perm)
		}
		if strings.Contains(p, "*") && p != "*" {
			return "", fmt.Errorf("permission %q: %q may only be a whole part", perm, "*")
		}
		if i == 2 && p == "*" {
			return "", fmt.Errorf("permission %q: %q is not allowed in the action", perm, "*")
		}
	}
	if parts[0] == "hive" {
		if parts[1] == "*" {
			if !hiveHasAction(parts[2]) {
				return "", fmt.Errorf("permission %q: no Hive capability has action %q", perm, parts[2])
			}
		} else if _, ok := KnownCapabilities[parts[1]+":"+parts[2]]; !ok {
			return "", fmt.Errorf("permission %q: unknown Hive capability %q", perm, parts[1]+":"+parts[2])
		}
	}
	return strings.Join(parts, ":"), nil
}

func hiveHasAction(action string) bool {
	for capName := range KnownCapabilities {
		if parts := strings.Split(capName, ":"); len(parts) == 2 && parts[1] == action {
			return true
		}
	}
	return false
}

// IsPrivileged reports whether grant (with a canonical permission) gives a
// privileged permission. A wildcard resource never does; a wildcard service
// does when the resource and the action match a privileged permission of
// some service ("*:policy:admin"). hive:role:write is privileged unless the
// grant's scope limits it to a named team.
func (r *BundleRules) IsPrivileged(grant domain.BundleGrant) bool {
	return r.matches(grant.Permission, func(p privilegedPermission) bool {
		return !p.unlessNamedTeam || !isNamedTeamScope(grant.Scope)
	})
}

// AnyPrivileged reports whether any of grants is privileged, which makes
// their bundle privileged.
func (r *BundleRules) AnyPrivileged(grants []domain.BundleGrant) bool {
	return slices.ContainsFunc(grants, r.IsPrivileged)
}

// IsUnscopedOnly reports whether the canonical permission perm is a
// privileged one that must be granted and assigned unscoped: Hive's
// GlobalOnlyCapabilities and the privileged permissions of other services.
func (r *BundleRules) IsUnscopedOnly(perm string) bool {
	return r.matches(perm, func(p privilegedPermission) bool { return !p.scopable })
}

// AnyUnscopedOnly reports whether a bundle with grants can't have scoped
// assignments.
func (r *BundleRules) AnyUnscopedOnly(grants []domain.BundleGrant) bool {
	return slices.ContainsFunc(grants, func(g domain.BundleGrant) bool { return r.IsUnscopedOnly(g.Permission) })
}

// matches reports whether perm names a privileged permission that keep
// accepts.
func (r *BundleRules) matches(perm string, keep func(privilegedPermission) bool) bool {
	parts := strings.Split(perm, ":")
	// Hive's three-part capabilities ("hive:project:lead:manage") are always
	// named in full: CanonicalBundlePermission allows no wildcard in them.
	if len(parts) == 4 && IsPrivilegedCapability(perm) {
		return keep(privilegedPermission{scopable: !IsGlobalOnlyCapability(perm)})
	}
	if len(parts) != 3 || parts[1] == "*" {
		return false
	}
	for _, p := range r.privileged {
		if p.name[0] != "*" && parts[0] != "*" && p.name[0] != parts[0] {
			continue
		}
		if p.name[1] == parts[1] && (p.name[2] == "*" || p.name[2] == parts[2]) && keep(p) {
			return true
		}
	}
	return false
}

// isNamedTeamScope reports whether a grant or assignment scope limits Hive
// to one named team: "self" or "team:<id or slug>" without globs.
func isNamedTeamScope(scope map[string]string) bool {
	v := scope[TeamScopeKey]
	if v == "self" {
		return true
	}
	name, ok := strings.CutPrefix(v, "team:")
	return ok && isNamedTeam(name)
}
