// SPDX-License-Identifier: Apache-2.0
package domain

import "fmt"

// OrgMemoryMode says whether the agents whose primary team it is get the
// organization memory. Only OrgMemoryFull gives it: any other stored value,
// also one that Hive doesn't know, restricts the agents of the team.
type OrgMemoryMode string

const (
	// OrgMemoryFull is the default of a new team.
	OrgMemoryFull OrgMemoryMode = "full"
	// OrgMemoryNone keeps organization memory from the team's agents, unless a
	// policy lets them read it. Provisioning never gives it to them.
	OrgMemoryNone OrgMemoryMode = "none"
)

// ParseOrgMemoryMode accepts exactly "full" and "none".
func ParseOrgMemoryMode(s string) (OrgMemoryMode, error) {
	switch OrgMemoryMode(s) {
	case OrgMemoryFull, OrgMemoryNone:
		return OrgMemoryMode(s), nil
	}
	return "", fmt.Errorf("%w: org_memory must be %q or %q, not %q", ErrInvalidTeam, OrgMemoryFull, OrgMemoryNone, s)
}
