// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// ReplacementSourceRecovery is an automatic recovery: it returns a broken
// agent to its last verified image and own profile. It never rolls back.
const ReplacementSourceRecovery = "recovery"

// Where an agent's verified state came from.
const (
	VerifiedSourceReplacement = "replacement"
	VerifiedSourceSwitchOn    = "switch_on"
	VerifiedSourceRecovery    = "recovery"
	VerifiedSourceExternal    = "external"
)

// AgentVerifiedState is the last state in which an agent was verified to run:
// its VM image and its own keyless profile. It never holds secrets or VM
// environment values.
type AgentVerifiedState struct {
	AgentID       string
	VerifiedImage string
	// LastManagedImage is the last image Hive placed on the VM or accepted as
	// verified. A VM on another image was changed from outside.
	LastManagedImage string
	// VerifiedProfile is the agent's own profile (nil: none). It is only
	// meaningful when VerifiedProfileSaved is set.
	VerifiedProfile         *ProfileSpec
	VerifiedProfileSaved    bool
	VerifiedProfileRevision int64
	// VerifiedProfileHash is OwnProfileHash(VerifiedProfile).
	VerifiedProfileHash string
	VerifiedAt          time.Time
	VerifiedActor       string
	VerifiedSource      string
	// LastRecoveryKey fingerprints the image and profile a recovery was last
	// queued for, so that each change is recovered from at most once. A new
	// verified state clears it.
	LastRecoveryKey           string
	LastRecoveryAt            time.Time
	LastRecoveryReplacementID string
	UpdatedAt                 time.Time
}

// OwnProfileHash returns a stable digest of an agent's own profile spec,
// without who changed it and when. A nil spec hashes to "". It does not
// change when only the profile revision does.
func OwnProfileHash(p *ProfileSpec) string {
	if p == nil {
		return ""
	}
	c := struct {
		Account  string         `json:"account"`
		Preset   string         `json:"preset"`
		Model    string         `json:"model"`
		Settings map[string]any `json:"settings"`
		Routing  *RoutingPolicy `json:"routing,omitempty"`
	}{Account: p.Account, Preset: p.Preset, Model: p.Model, Settings: p.Settings}
	if len(c.Settings) == 0 {
		c.Settings = nil
	}
	// The auto switch setting is not part of what a VM runs on.
	r := p.Routing
	r.AutoSwitch = nil
	if !r.IsZero() {
		c.Routing = &r
	}
	// encoding/json sorts map keys, so equal specs give equal bytes.
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RunHash is OwnProfileHash, but "" also for a profile that sets nothing a VM
// runs on, such as one with only the auto switch setting: like an agent
// without a profile of its own, it follows the team default.
func RunHash(p *ProfileSpec) string {
	h := OwnProfileHash(p)
	if h == OwnProfileHash(&ProfileSpec{}) {
		return ""
	}
	return h
}

// RestoredOwnProfile returns the own profile (nil: none) to store when an
// agent whose own profile is current goes back to prev. The auto switch
// setting is not part of what a VM runs on, so current's stays, on a profile
// with nothing else when prev is nil. Without a current own profile, prev is
// restored as it was. Neither argument is changed.
func RestoredOwnProfile(current, prev *ProfileSpec) *ProfileSpec {
	if current == nil {
		return prev
	}
	as := current.Routing.AutoSwitch.Clone()
	if prev == nil {
		if as == nil {
			return nil
		}
		return &ProfileSpec{Routing: RoutingPolicy{AutoSwitch: as}}
	}
	out := *prev
	out.Routing.AutoSwitch = as
	return &out
}
