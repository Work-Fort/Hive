// SPDX-License-Identifier: Apache-2.0
package localseed

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

const (
	flowPeerFile     = "flow-runtime.json"
	flowPeerMaxBytes = 64 << 10
)

var flowKeyRe = regexp.MustCompile(`^flk_[0-9a-f]{64}$`)

// FlowPeer is how Hive reaches Flow's local agent runtime. Key is a plaintext
// secret that belongs to BaseURL and must not be sent anywhere else.
type FlowPeer struct {
	BaseURL string `json:"base_url"`
	Key     string `json:"key"`
}

// String keeps the key out of anything that prints the peer.
func (p FlowPeer) String() string { return "flow peer (key hidden)" }

// GoString does the same for %#v.
func (p FlowPeer) GoString() string { return p.String() }

func (p *FlowPeer) validate() error {
	u, err := url.Parse(p.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(p.BaseURL, "?#") {
		return errors.New("base_url must be an http or https URL without credentials, query or fragment")
	}
	if !flowKeyRe.MatchString(p.Key) {
		return errors.New("key is not a valid flk_ key")
	}
	return nil
}

// FlowPeerPath returns where the import keeps the seed's Flow peer: next to
// the SQLite database and named after it, or in stateDir with PostgreSQL.
func FlowPeerPath(dsn, stateDir string) string {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		return filepath.Join(stateDir, flowPeerFile)
	}
	db, _, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
	if db == "" || db == ":memory:" {
		return filepath.Join(stateDir, flowPeerFile)
	}
	return db + "." + flowPeerFile
}

// LoadFlowPeer reads the peer that the import saved at path. The error wraps
// fs.ErrNotExist if there is none, and never quotes the file.
func LoadFlowPeer(path string) (*FlowPeer, error) {
	data, err := readPrivate(path, flowPeerMaxBytes)
	if err != nil {
		return nil, err
	}
	var p FlowPeer
	if json.Unmarshal(data, &p) != nil {
		return nil, errors.New("not valid JSON")
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

// saveFlowPeer replaces the file at path, durably, so that a crash leaves
// either the old file or the new one. A nil peer removes what an earlier
// failed import may have left.
func saveFlowPeer(path string, p *FlowPeer) (err error) {
	// A fixed name, so that a crash cannot pile up files with keys. Importers
	// hold the database's policy lock, so they do not share it.
	tmp := path + ".tmp"
	if err := removeIfExists(tmp); err != nil {
		return err
	}
	if p == nil {
		if err := removeIfExists(path); err != nil {
			return err
		}
		return syncDir(filepath.Dir(path))
	}
	data, err := json.Marshal(p)
	if err != nil {
		return errors.New("encode flow peer")
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()      //nolint:errcheck
			os.Remove(tmp) //nolint:errcheck
		}
	}()
	// The umask may have taken bits away.
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// readPrivate reads a regular file that only its owner can access.
func readPrivate(path string, limit int64) ([]byte, error) {
	// O_NONBLOCK keeps a named pipe from blocking the start.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("mode is %04o, but the group and others must have no access", perm)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("larger than %d bytes", limit)
	}
	return data, nil
}
