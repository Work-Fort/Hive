// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"fmt"
)

// MemoryMode is the memory switch of a team or a project: whether agents of
// it use the agent memory system at all (decision 0047: stored in the
// database, changed at runtime).
type MemoryMode string

const (
	// MemoryEnabled is the default: memory is provisioned and writable.
	MemoryEnabled MemoryMode = "enabled"
	// MemoryDisabled turns memory off: provisioning returns no memory at any
	// level for the agents of the team or project, and memory writes from
	// those agents, or into the team's or project's memory, are refused.
	MemoryDisabled MemoryMode = "disabled"
)

// ErrMemoryDisabled is returned when a memory write is refused because the
// team or project it concerns has memory turned off.
var ErrMemoryDisabled = errors.New("memory is disabled")

// Effective reads the empty mode as MemoryEnabled.
func (m MemoryMode) Effective() MemoryMode {
	if m == "" {
		return MemoryEnabled
	}
	return m
}

// Disabled reports whether the switch is off.
func (m MemoryMode) Disabled() bool { return m.Effective() == MemoryDisabled }

// ParseMemoryMode accepts "enabled" and "disabled".
func ParseMemoryMode(s string) (MemoryMode, error) {
	switch MemoryMode(s) {
	case MemoryEnabled, MemoryDisabled:
		return MemoryMode(s), nil
	}
	return "", fmt.Errorf("%w: memory must be %q or %q, not %q", ErrInvalidTeam, MemoryEnabled, MemoryDisabled, s)
}

// IsMemoryKind reports whether documents of kind k are agent memory (agent,
// team, project or organization memory). Role documents are instructions,
// not memory, and the memory switch never touches them.
func IsMemoryKind(k DocumentKind) bool {
	switch k {
	case DocumentKindMemory, DocumentKindTeamMemory, DocumentKindProjectMemory, DocumentKindOrgMemory:
		return true
	}
	return false
}
