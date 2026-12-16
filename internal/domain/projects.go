// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ErrInvalidProject is returned when a project field is malformed.
var ErrInvalidProject = errors.New("invalid project")

var projectNamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)

// ReservedProjectName is the name the CLI uses for "my own project"
// (--project me), so no project may take it.
const ReservedProjectName = "me"

// ValidateProjectName accepts lowercase names of letters, digits and inner
// hyphens, up to 64 characters, such as "sharkfin", except the reserved "me".
func ValidateProjectName(name string) error {
	if name == ReservedProjectName {
		return fmt.Errorf("%w: name %q is reserved: the CLI uses --project me for the caller's own project", ErrInvalidProject, name)
	}
	if !projectNamePattern.MatchString(name) {
		return fmt.Errorf("%w: name %q must be lowercase letters, digits and inner hyphens, at most 64 characters", ErrInvalidProject, name)
	}
	return nil
}

// ProjectPrefix returns the project an agent name suggests: the part before
// the first hyphen of "<project>-<role>" names, after any legacy "agent-"
// prefix. It returns "" when the name has no such part. It is only a hint for
// operators; Hive never assigns projects from names.
func ProjectPrefix(agentName string) string {
	name := strings.ToLower(strings.TrimPrefix(strings.ToLower(agentName), "agent-"))
	prefix, _, ok := strings.Cut(name, "-")
	if !ok || ValidateProjectName(prefix) != nil {
		return ""
	}
	return prefix
}
