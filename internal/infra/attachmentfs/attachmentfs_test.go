// SPDX-License-Identifier: Apache-2.0
package attachmentfs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func open(t *testing.T) (*Storage, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "a", "b")
	s, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, dir
}

func names(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, blobDir))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return strings.Join(out, " ")
}

func TestStorage(t *testing.T) {
	s, dir := open(t)
	ctx := context.Background()
	key := s.BlobKey("att_1")
	if err := s.Write(ctx, key, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); got != "att_1" {
		t.Errorf("files = %s", got)
	}
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, blobDir): 0o700, filepath.Join(dir, key): 0o600} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", path, info.Mode(), err)
		}
	}

	// Another Storage for the same directory, as after a restart.
	again, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	f, size, err := again.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "hello" || size != 5 || f.Close() != nil {
		t.Errorf("read %q, size %d, %v", data, size, err)
	}

	for range 2 { // the second time there is nothing left
		if err := s.Delete(ctx, key); err != nil {
			t.Error(err)
		}
	}
	if _, _, err := s.Open(ctx, key); !errors.Is(err, domain.ErrObjectNotFound) {
		t.Errorf("open after delete = %v", err)
	}
	if got := names(t, dir); got != "" {
		t.Errorf("files after delete = %s", got)
	}
}

// An interrupted Write leaves no readable file, and Delete removes the rest.
func TestInterruptedWrite(t *testing.T) {
	s, dir := open(t)
	ctx := context.Background()
	key := s.BlobKey("att_1")
	if err := s.writeTemp(key+tempSuffix, []byte("hel")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Open(ctx, key); !errors.Is(err, domain.ErrObjectNotFound) {
		t.Errorf("open = %v", err)
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Error(err)
	}
	if got := names(t, dir); got != "" {
		t.Errorf("files = %s", got)
	}

	// A failed one cleans up itself: the name is taken by a directory.
	if err := os.MkdirAll(filepath.Join(dir, key, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, key, []byte("hello")); !errors.Is(err, domain.ErrObjectStorage) {
		t.Errorf("write = %v", err)
	}
	if got := names(t, dir); got != "att_1" {
		t.Errorf("files = %s", got)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Write(canceled, s.BlobKey("att_2"), []byte("x")); !errors.Is(err, context.Canceled) || names(t, dir) != "att_1" {
		t.Errorf("canceled write = %v", err)
	}
}

func TestKeysStayInTheDirectory(t *testing.T) {
	s, dir := open(t)
	ctx := context.Background()
	outside := filepath.Join(filepath.Dir(dir), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	refuse := func(key string) {
		t.Helper()
		if f, _, err := s.Open(ctx, key); !errors.Is(err, domain.ErrObjectStorage) {
			t.Errorf("open %q = %v, %v", key, f, err)
		}
		if err := s.Write(ctx, key, []byte("x")); !errors.Is(err, domain.ErrObjectStorage) {
			t.Errorf("write %q = %v", key, err)
		}
		if err := s.Delete(ctx, key); !errors.Is(err, domain.ErrObjectStorage) {
			t.Errorf("delete %q = %v", key, err)
		}
	}
	for _, key := range []string{
		"", ".", "..", "files", "files/", "files/.", "files/..", "../secret", "files/../../secret", "files/../files/a", outside,
		"/files/a", "files//a", "files/a/b", `files/..\a`, "files/a\x00", "files/a\n", "files/a.tmp", "other/a",
		"fort/hive/blobs/att_1", "fort/hive/pending/upl_1", "files/" + strings.Repeat("a", 129),
		s.BlobKey("../../secret"),
	} {
		refuse(key)
	}

	// Symbolic links in the directory lead nowhere either.
	if err := os.Symlink(outside, filepath.Join(dir, blobDir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, blobDir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"files/link", "files/pipe"} {
		if _, _, err := s.Open(ctx, key); !errors.Is(err, domain.ErrObjectStorage) {
			t.Errorf("open %s = %v", key, err)
		}
		if err := s.Delete(ctx, key); err != nil {
			t.Errorf("delete %s = %v", key, err)
		}
	}
	// Nor does the directory of the files, when it is replaced by one.
	if err := os.Remove(filepath.Join(dir, blobDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(dir), filepath.Join(dir, blobDir)); err != nil {
		t.Fatal(err)
	}
	refuse("files/secret")
	if data, err := os.ReadFile(outside); err != nil || string(data) != "secret" {
		t.Errorf("the file outside = %q, %v", data, err)
	}
}

func TestNewErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", file, filepath.Join(file, "x")} {
		if s, err := New(dir); err == nil {
			s.Close()
			t.Errorf("New(%q): no error", dir)
		}
	}
	(*Storage)(nil).Close()
}
