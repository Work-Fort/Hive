// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"strings"
)

// KeeperSettings are the default keepers of model accounts (workfort.hive.v1
// KeeperSettings).
type KeeperSettings struct {
	// DefaultKeeper keeps new openai-chatgpt accounts that name no keeper
	// ("" = none).
	DefaultKeeper string
	// DefaultLoginKeeper is only suggested by apps for claude-acp, agy-acp,
	// github-copilot and grok-acp accounts ("" = none). Hive never fills it in.
	DefaultLoginKeeper string
}

// Trimmed returns s without surrounding spaces.
func (s KeeperSettings) Trimmed() KeeperSettings {
	return KeeperSettings{DefaultKeeper: strings.TrimSpace(s.DefaultKeeper), DefaultLoginKeeper: strings.TrimSpace(s.DefaultLoginKeeper)}
}

// Update returns the change that sets both fields.
func (s KeeperSettings) Update() KeeperSettingsUpdate {
	return KeeperSettingsUpdate{DefaultKeeper: &s.DefaultKeeper, DefaultLoginKeeper: &s.DefaultLoginKeeper}
}

// KeeperSettingsUpdate changes KeeperSettings: a nil field stays and an empty
// one is cleared.
type KeeperSettingsUpdate struct {
	DefaultKeeper      *string
	DefaultLoginKeeper *string
}

// Empty reports whether u changes nothing.
func (u KeeperSettingsUpdate) Empty() bool {
	return u.DefaultKeeper == nil && u.DefaultLoginKeeper == nil
}

// Validate checks both fields.
func (u KeeperSettingsUpdate) Validate() error {
	for _, f := range []struct {
		name  string
		value *string
	}{{"default_keeper", u.DefaultKeeper}, {"default_login_keeper", u.DefaultLoginKeeper}} {
		if f.value == nil || *f.value == "" {
			continue
		}
		if err := ValidatePrincipalName(f.name, *f.value); err != nil {
			return err
		}
	}
	return nil
}

// Apply returns s with the changes of u.
func (u KeeperSettingsUpdate) Apply(s KeeperSettings) KeeperSettings {
	if u.DefaultKeeper != nil {
		s.DefaultKeeper = *u.DefaultKeeper
	}
	if u.DefaultLoginKeeper != nil {
		s.DefaultLoginKeeper = *u.DefaultLoginKeeper
	}
	return s
}

// KeeperSettingsStore persists the default keepers.
type KeeperSettingsStore interface {
	// GetKeeperSettings returns the settings; both are empty until they are set.
	GetKeeperSettings(ctx context.Context) (KeeperSettings, error)
	// UpdateKeeperSettings validates both fields of u, applies them in one
	// transaction and returns the result. An update with a field ends the
	// one-time import.
	UpdateKeeperSettings(ctx context.Context, u KeeperSettingsUpdate, updatedBy string) (KeeperSettings, error)
	// KeeperSettingsImported reports whether the one-time import is over.
	KeeperSettingsImported(ctx context.Context) (bool, error)
	// ImportKeeperSettings trims, validates and stores s and ends the one-time
	// import. When that is over it reports false and stores nothing, as it
	// does when both are empty, which doesn't end the import.
	ImportKeeperSettings(ctx context.Context, s KeeperSettings, updatedBy string) (bool, error)
}
