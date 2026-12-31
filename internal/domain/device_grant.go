// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// ErrInvalidDeviceGrant is returned for a device or grant that cannot be stored.
var ErrInvalidDeviceGrant = errors.New("invalid device grant")

// MaxDeviceGrants caps the allow-list of one device.
const MaxDeviceGrants = 256

// DeviceRef names a device by its owner and stable identity. Devices live in
// Nexus; Hive keys them on (owner OIDC subject, kind, serial) because Nexus
// creates a fresh device ID on every tunnel connect.
type DeviceRef struct {
	Owner  string
	Kind   string
	Serial string
}

// DeviceGrant lets an agent, or every member of a team, use a device of its
// owner; no policy rule for device:use is needed. Exactly one of AgentID and
// TeamID is set.
type DeviceGrant struct {
	AgentID   string
	TeamID    string
	CreatedBy string
	CreatedAt time.Time
}

// OwnerDeviceGrants is one device of an owner with its allow-list.
type OwnerDeviceGrants struct {
	Device DeviceRef
	Grants []DeviceGrant
}

var (
	deviceKindRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	deviceSerialRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

// Validate checks the device's owner, kind and serial.
func (d DeviceRef) Validate() error {
	if d.Owner == "" || len(d.Owner) > 255 {
		return fmt.Errorf("%w: owner must be set and at most 255 bytes", ErrInvalidDeviceGrant)
	}
	if !deviceKindRe.MatchString(d.Kind) {
		return fmt.Errorf("%w: kind must be 1-64 lowercase letters, digits, '.', '_' or '-'", ErrInvalidDeviceGrant)
	}
	if !deviceSerialRe.MatchString(d.Serial) {
		return fmt.Errorf("%w: serial must be 1-128 letters, digits, '.', '_', ':' or '-'", ErrInvalidDeviceGrant)
	}
	return nil
}

// ValidateDeviceGrants checks a full allow-list: one grantee per entry, no
// duplicates, at most MaxDeviceGrants entries.
func ValidateDeviceGrants(grants []DeviceGrant) error {
	if len(grants) > MaxDeviceGrants {
		return fmt.Errorf("%w: at most %d grants per device", ErrInvalidDeviceGrant, MaxDeviceGrants)
	}
	seen := map[string]struct{}{}
	for _, g := range grants {
		var key string
		switch {
		case g.AgentID != "" && g.TeamID == "":
			key = "agent\x00" + g.AgentID
		case g.TeamID != "" && g.AgentID == "":
			key = "team\x00" + g.TeamID
		default:
			return fmt.Errorf("%w: each grant names exactly one agent or one team", ErrInvalidDeviceGrant)
		}
		if _, dup := seen[key]; dup {
			return fmt.Errorf("%w: duplicate grant", ErrInvalidDeviceGrant)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// DeviceGrantStore persists the owners' device allow-lists.
type DeviceGrantStore interface {
	// ListDeviceGrants returns the allow-list of d: agent grants first, then
	// team grants, each ordered by ID. A device without grants has none.
	ListDeviceGrants(ctx context.Context, d DeviceRef) ([]DeviceGrant, error)
	// ListOwnerDeviceGrants returns the devices of owner that have grants, by
	// kind and then serial in byte order, each with its allow-list as
	// ListDeviceGrants orders it. It is not a list of the owner's devices,
	// which only Nexus has.
	ListOwnerDeviceGrants(ctx context.Context, owner string) ([]OwnerDeviceGrants, error)
	// ReplaceDeviceGrants replaces the allow-list of d with grants in one
	// transaction and fills in their timestamps. It returns ErrNotFound when
	// a grant names an agent or team that does not exist.
	ReplaceDeviceGrants(ctx context.Context, d DeviceRef, grants []DeviceGrant) error
	// DeleteDeviceGrants removes the allow-list of d. It returns ErrNotFound
	// when d has no grants.
	DeleteDeviceGrants(ctx context.Context, d DeviceRef) error
}
