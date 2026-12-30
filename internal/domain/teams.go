// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Team is an organizational unit. Every agent has exactly one primary team and
// may be an explicit member of others.
type Team struct {
	ID   string
	Name string
	// Slug identifies the team across services. It is immutable and never
	// reused, not even after the team is deleted.
	Slug        string
	DisplayName string
	// SharkfinHandle is the team's mention handle; empty when it has none.
	SharkfinHandle string
	// RolesLocked locks the roles of the team that follow it: writes to them
	// need role:lock as well as role:write.
	RolesLocked bool
	// Memory is the team's memory switch; empty reads as MemoryEnabled.
	Memory MemoryMode
	// OrgMemory says whether the team's agents get organization memory. Empty
	// means OrgMemoryFull for a new team only: compare a stored team with
	// OrgMemoryFull or OrgMemoryNone, and treat everything else as restricted.
	OrgMemory OrgMemoryMode
	// CreatedSeq is the team's number in the creation history, from 1, and
	// CreationHistoryDigest the history digest there (see
	// NextTeamHistoryDigest). The store sets them when it creates the team; they
	// never change, and a deleted team keeps them.
	CreatedSeq            int64
	CreationHistoryDigest string
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// TeamUpdate holds the mutable team fields; nil leaves a field unchanged. The
// slug is absent because it is immutable.
type TeamUpdate struct {
	Name        *string
	DisplayName *string
	// SharkfinHandle set to "" clears the handle.
	SharkfinHandle *string
	// RolesLocked changes whether the team's roles are locked.
	RolesLocked *bool
	// Memory changes the team's memory switch.
	Memory *MemoryMode
	// OrgMemory changes whether the team's agents get organization memory.
	OrgMemory *OrgMemoryMode
}

// MemberKind says what a TeamMember principal refers to.
type MemberKind string

const (
	MemberKindAgent MemberKind = "agent"
	MemberKindUser  MemberKind = "user"
)

// TeamMember is one effective member of a team.
type TeamMember struct {
	TeamID string
	Kind   MemberKind
	// Principal is the agent ID (its mTLS certificate name), not its display
	// name, or the user's immutable OIDC sub.
	Principal string
	// Username is the exact Sharkfin username; for agents it equals Principal.
	Username      string
	CanHoldHandle bool
	// Explicit is false when the member only comes from the agent's primary
	// team. Set by the store on reads.
	Explicit bool
}

// DirectoryTeam is a team with its effective members.
type DirectoryTeam struct {
	Team
	Members []TeamMember
	// Projects the team owns, ordered by name.
	Projects []Project
}

// TeamDirectory is a consistent snapshot of all live teams.
type TeamDirectory struct {
	Epoch    string
	Revision int64
	// CreationWatermark is the number of the last team ever created, deleted ones
	// included, and CreationDigest the history digest there.
	CreationWatermark int64
	CreationDigest    string
	Teams             []DirectoryTeam
	// UserRoleIDs holds the sorted role IDs of each person by principal:
	// granted directly or to a live team they are in (see RoleGrantStore).
	UserRoleIDs map[string][]string
}

var (
	teamSlugRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	teamHandleRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
)

// Slugify lowercases ASCII letters, turns every other run of characters into
// one "-" and trims dashes. It returns "" when nothing usable is left.
// Migration 015 backfills slugs with the same rules.
func Slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			dash = true
			continue
		}
		if dash && b.Len() > 0 {
			b.WriteByte('-')
		}
		dash = false
		b.WriteRune(r)
	}
	return b.String()
}

// Normalize fills in the defaults of a new team (slug from the name, then the
// ID; display name from the name; full organization memory) and validates it.
func (t *Team) Normalize() error {
	if t.Slug == "" {
		t.Slug = Slugify(t.Name)
	}
	if t.Slug == "" {
		t.Slug = Slugify(t.ID)
	}
	if !teamSlugRe.MatchString(t.Slug) {
		return fmt.Errorf("%w: slug %q must match %s", ErrInvalidTeam, t.Slug, teamSlugRe)
	}
	if t.DisplayName == "" {
		t.DisplayName = t.Name
	}
	if t.OrgMemory == "" {
		t.OrgMemory = OrgMemoryFull
	}
	return TeamUpdate{Name: &t.Name, DisplayName: &t.DisplayName, SharkfinHandle: &t.SharkfinHandle, OrgMemory: &t.OrgMemory}.Validate()
}

// Validate checks the fields that are set.
func (u TeamUpdate) Validate() error {
	if u.Name != nil && strings.TrimSpace(*u.Name) == "" {
		return fmt.Errorf("%w: name must not be empty", ErrInvalidTeam)
	}
	if u.DisplayName != nil && strings.TrimSpace(*u.DisplayName) == "" {
		return fmt.Errorf("%w: display name must not be empty", ErrInvalidTeam)
	}
	if h := u.SharkfinHandle; h != nil && *h != "" && !teamHandleRe.MatchString(*h) {
		return fmt.Errorf("%w: sharkfin handle %q must match %s", ErrInvalidTeam, *h, teamHandleRe)
	}
	if u.Memory != nil {
		if _, err := ParseMemoryMode(string(*u.Memory)); err != nil {
			return err
		}
	}
	if u.OrgMemory != nil {
		if _, err := ParseOrgMemoryMode(string(*u.OrgMemory)); err != nil {
			return err
		}
	}
	return nil
}

// Normalize fills in an agent's username and validates the member.
func (m *TeamMember) Normalize() error {
	switch m.Kind {
	case MemberKindAgent:
		if m.Username == "" {
			m.Username = m.Principal
		}
		if m.Username != m.Principal {
			return fmt.Errorf("%w: username of agent %q must equal its principal", ErrInvalidTeam, m.Principal)
		}
	case MemberKindUser:
	default:
		return fmt.Errorf("%w: member kind %q must be agent or user", ErrInvalidTeam, m.Kind)
	}
	if m.Principal == "" {
		return fmt.Errorf("%w: principal must not be empty", ErrInvalidTeam)
	}
	for _, v := range []string{m.Principal, m.Username} {
		if !cleanName(v) {
			return fmt.Errorf("%w: %q has surrounding whitespace or control characters", ErrInvalidTeam, v)
		}
	}
	return nil
}

// cleanName reports that v has no surrounding whitespace or control characters.
func cleanName(v string) bool {
	return v == strings.TrimSpace(v) && !strings.ContainsFunc(v, unicode.IsControl)
}

// ValidateUserPrincipal checks the OIDC subject that a role is granted to.
func ValidateUserPrincipal(principal string) error {
	if principal == "" || !cleanName(principal) {
		return fmt.Errorf("%w: principal %q must be a person's OIDC sub, without surrounding whitespace or control characters", ErrInvalidRole, principal)
	}
	return nil
}
