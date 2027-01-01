// SPDX-License-Identifier: Apache-2.0
package boot

import (
	"errors"
	"os"
	"path/filepath"
)

// LocalKeyDir keeps the API keys of agents in local mode.
type LocalKeyDir string

func (d LocalKeyDir) path(agentID string) string { return filepath.Join(string(d), agentID+".key") }

// Write saves the key of the agent, readable by Hive's user only.
func (d LocalKeyDir) Write(agentID, key string) error {
	if agentID == "" || filepath.Base(agentID) != agentID {
		return errors.New("the agent ID can't be a file name")
	}
	if err := os.MkdirAll(string(d), 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file private to Hive's user.
	f, err := os.CreateTemp(string(d), ".key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // gone after the rename
	_, err = f.WriteString(key + "\n")
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), d.path(agentID))
}

// Remove deletes the key of the agent, if there is one.
func (d LocalKeyDir) Remove(agentID string) error {
	if err := os.Remove(d.path(agentID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
