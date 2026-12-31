// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// DefaultPrivilegedPermissions seeds the privileged permission names of
// other services (workfort.policy.v1 Capability.privileged) that Hive needs
// to mark shared bundles privileged: those that make their holder a
// super-admin of the service. combine:policy:admin isn't one of them, since it
// names Combine's admin tier. A "*" part matches any value of that part.
var DefaultPrivilegedPermissions = []string{
	"nexus:policy:admin",
	"sharkfin:policy:admin",
	"flow:policy:super_admin",
	"allot:policy:admin", // SupplyDepot
	"*:policy:super_admin",
}

// unscopedPermissions are the permissions of other services that belong to no
// team, so they must be granted and assigned unscoped. They are not privileged.
var unscopedPermissions = []string{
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
	// privileged permissions make their holder a super-admin of a service.
	privileged []permissionName
	// unscopedOnly permissions must be granted and assigned unscoped.
	unscopedOnly []permissionName
}

// permissionName is one <service>:<resource>:<action>; "*" matches any value
// of a part.
type permissionName [3]string

func parsePermissionName(name string) (permissionName, error) {
	parts := strings.Split(name, ":")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return permissionName{}, fmt.Errorf("privileged permission %q: want <service>:<resource>:<action>", name)
	}
	return permissionName(parts), nil
}

// NewBundleRules returns rules using Hive's own capabilities plus the given
// privileged permission names of other services (nil =
// DefaultPrivilegedPermissions, an empty list = only Hive's own). Privileged
// permissions must be unscoped as well.
func NewBundleRules(external []string) (*BundleRules, error) {
	if external == nil {
		external = DefaultPrivilegedPermissions
	}
	r := &BundleRules{privileged: []permissionName{{HiveService, "policy", "admin"}}}
	for _, raw := range external {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		name, err := parsePermissionName(raw)
		if err != nil {
			return nil, err
		}
		r.privileged = append(r.privileged, name)
	}
	var unscoped []string
	for capName := range GlobalOnlyCapabilities {
		unscoped = append(unscoped, HiveService+":"+capName)
	}
	if len(external) > 0 {
		unscoped = append(unscoped, unscopedPermissions...)
	}
	for _, raw := range unscoped {
		name, err := parsePermissionName(raw)
		if err != nil {
			return nil, err
		}
		r.unscopedOnly = append(r.unscopedOnly, name)
	}
	r.unscopedOnly = append(r.unscopedOnly, r.privileged...)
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
// some service ("*:policy:admin").
func (r *BundleRules) IsPrivileged(grant domain.BundleGrant) bool {
	return matchesAny(r.privileged, grant.Permission)
}

// AnyPrivileged reports whether any of grants is privileged, which makes
// their bundle privileged.
func (r *BundleRules) AnyPrivileged(grants []domain.BundleGrant) bool {
	return slices.ContainsFunc(grants, r.IsPrivileged)
}

// IsUnscopedOnly reports whether the canonical permission perm must be granted
// and assigned unscoped: Hive's GlobalOnlyCapabilities and those of other
// services that belong to no team.
func (r *BundleRules) IsUnscopedOnly(perm string) bool {
	return matchesAny(r.unscopedOnly, perm)
}

// AnyUnscopedOnly reports whether a bundle with grants can't have scoped
// assignments.
func (r *BundleRules) AnyUnscopedOnly(grants []domain.BundleGrant) bool {
	return slices.ContainsFunc(grants, func(g domain.BundleGrant) bool { return r.IsUnscopedOnly(g.Permission) })
}

// matchesAny reports whether the canonical permission perm names one of names.
// A wildcard resource in perm matches none of them.
func matchesAny(names []permissionName, perm string) bool {
	parts := strings.Split(perm, ":")
	if len(parts) != 3 || parts[1] == "*" {
		return false
	}
	return slices.ContainsFunc(names, func(n permissionName) bool {
		return (n[0] == "*" || parts[0] == "*" || n[0] == parts[0]) &&
			(n[1] == "*" || n[1] == parts[1]) && (n[2] == "*" || n[2] == parts[2])
	})
}
