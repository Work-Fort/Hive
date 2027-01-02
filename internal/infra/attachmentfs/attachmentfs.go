// SPDX-License-Identifier: Apache-2.0

// Package attachmentfs keeps attachments as files in a local directory.
package attachmentfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	blobDir = "files"
	// tempSuffix marks a file that is being written. No key has a dot, so none
	// names such a file.
	tempSuffix = ".tmp"
)

var validKey = regexp.MustCompile(`^` + blobDir + `/[A-Za-z0-9_-]{1,128}$`)

// Storage is a domain.FileStorage. All access goes through an os.Root, so that
// neither a key nor a symbolic link leads out of the directory.
type Storage struct {
	root *os.Root
}

var _ domain.FileStorage = (*Storage)(nil)

// New keeps attachments in dir, which it creates if needed.
func New(dir string) (*Storage, error) {
	if dir == "" {
		return nil, errors.New("attachment directory: the path is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("attachment directory: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("attachment directory: %w", err)
	}
	if err := root.MkdirAll(blobDir, 0o700); err != nil {
		root.Close()
		return nil, fmt.Errorf("attachment directory: %w", err)
	}
	return &Storage{root: root}, nil
}

// Close closes the directory. It accepts nil.
func (s *Storage) Close() {
	if s != nil {
		s.root.Close()
	}
}

// BlobKey is relative to the directory. An object storage has no such keys:
// its own have at least three parts.
func (s *Storage) BlobKey(attachmentID string) string { return blobDir + "/" + attachmentID }

func checkKey(key string) error {
	if !validKey.MatchString(key) {
		return fmt.Errorf("%w: the file is not one of the attachment directory", domain.ErrObjectStorage)
	}
	return nil
}

func failure(op string, err error) error {
	return fmt.Errorf("%w: %s: %w", domain.ErrObjectStorage, op, err)
}

// Write writes a temporary file and renames it. Both are on the disk, and not
// only in its cache, when it returns.
func (s *Storage) Write(ctx context.Context, key string, data []byte) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return failure("write", err)
	}
	temp := key + tempSuffix
	err := s.writeTemp(temp, data)
	if err == nil {
		err = s.root.Rename(temp, key)
	}
	if err == nil {
		err = s.syncDir()
	}
	if err != nil {
		_ = s.root.Remove(temp) // Delete makes up for a failure
		return failure("write", err)
	}
	return nil
}

func (s *Storage) writeTemp(name string, data []byte) error {
	f, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (s *Storage) syncDir() error {
	d, err := s.root.Open(blobDir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// Open returns a regular file only.
func (s *Storage) Open(_ context.Context, key string) (io.ReadCloser, int64, error) {
	if err := checkKey(key); err != nil {
		return nil, 0, err
	}
	// Opening anything else, such as a pipe, could block.
	info, err := s.root.Lstat(key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, domain.ErrObjectNotFound
	}
	if err != nil {
		return nil, 0, failure("open", err)
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%w: open: not a regular file", domain.ErrObjectStorage)
	}
	f, err := s.root.Open(key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, domain.ErrObjectNotFound
	}
	if err != nil {
		return nil, 0, failure("open", err)
	}
	return f, info.Size(), nil
}

// Delete also removes what an interrupted Write left.
func (s *Storage) Delete(_ context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	for _, name := range []string{key + tempSuffix, key} {
		if err := s.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return failure("delete", err)
		}
	}
	return nil
}
