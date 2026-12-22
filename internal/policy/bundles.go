// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"fmt"
	"sort"
	"strings"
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
	privileged [][3]string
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
			r.privileged = append(r.privileged, [3]string{"hive", parts[0], parts[1]})
		}
	}
	for _, name := range external {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		parts := strings.Split(name, ":")
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
			return nil, fmt.Errorf("privileged permission %q: want <service>:<resource>:<action>", name)
		}
		r.privileged = append(r.privileged, [3]string{parts[0], parts[1], parts[2]})
	}
	sort.Slice(r.privileged, func(i, j int) bool {
		return strings.Join(r.privileged[i][:], ":") < strings.Join(r.privileged[j][:], ":")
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

// IsPrivileged reports whether the canonical permission perm names a
// privileged permission. A wildcard resource never does; a wildcard service
// does when the resource and the action match a privileged permission of
// some service ("*:policy:admin").
func (r *BundleRules) IsPrivileged(perm string) bool {
	parts := strings.Split(perm, ":")
	if len(parts) != 3 || parts[1] == "*" {
		return false
	}
	for _, p := range r.privileged {
		if p[0] != "*" && parts[0] != "*" && p[0] != parts[0] {
			continue
		}
		if p[1] != parts[1] {
			continue
		}
		if p[2] == "*" || p[2] == parts[2] {
			return true
		}
	}
	return false
}
