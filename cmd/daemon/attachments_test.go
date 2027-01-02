// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/Work-Fort/Hive/internal/config"
)

func TestAttachmentStorageFlags(t *testing.T) {
	tmp := t.TempDir()
	secret := filepath.Join(tmp, "secret")
	if err := os.WriteFile(secret, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := *config.GlobalPaths
	t.Cleanup(func() { *config.GlobalPaths = state })
	config.GlobalPaths.StateDir = filepath.Join(tmp, "state")

	const postgres = "--db=postgres://db/hive"
	s3 := []string{"--attachment-s3-endpoint=https://storage.example.com", "--attachment-s3-bucket=b", "--attachment-s3-prefix=p",
		"--attachment-s3-access-key-id=a", "--attachment-s3-secret-key-file=" + secret}
	own := filepath.Join(tmp, "own")
	for name, tc := range map[string]struct {
		args    []string
		outside bool   // of the database
		dir     string // that is created
		err     string
	}{
		"default":                {},
		"db":                     {args: []string{"--attachment-storage=db"}},
		"s3 by its settings":     {args: s3, outside: true},
		"s3":                     {args: append([]string{"--attachment-storage=s3"}, s3...), outside: true},
		"fs":                     {args: []string{"--attachment-storage=fs"}, outside: true, dir: filepath.Join(tmp, "state", "attachments")},
		"fs, own directory":      {args: []string{"--attachment-storage=fs", "--attachment-dir=" + own}, outside: true, dir: own},
		"fs, PostgreSQL":         {args: []string{postgres, "--attachment-storage=fs"}, err: "--attachment-dir"},
		"fs, PostgreSQL, own":    {args: []string{postgres, "--attachment-storage=fs", "--attachment-dir=" + own}, outside: true, dir: own},
		"fs, PostgreSQL, local":  {args: []string{postgres, "--local-mode", "--attachment-storage=fs"}, outside: true, dir: filepath.Join(tmp, "state", "attachments")},
		"fs with s3 settings":    {args: append([]string{"--attachment-storage=fs"}, s3...), err: "fs cannot be combined"},
		"db with s3 settings":    {args: append([]string{"--attachment-storage=db"}, s3...), err: "db cannot be combined"},
		"s3 without settings":    {args: []string{"--attachment-storage=s3"}, err: "s3 requires"},
		"bucket without address": {args: []string{"--attachment-s3-bucket=b"}, err: "--attachment-s3-endpoint"},
		"directory without fs":   {args: []string{"--attachment-dir=" + own}, err: "--attachment-storage fs"},
		"unknown":                {args: []string{"--attachment-storage=disk"}, err: "disk"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, dir := range []string{own, config.GlobalPaths.StateDir} {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			}
			viper.Reset()
			t.Cleanup(viper.Reset)
			config.InitViper()
			if err := NewCmd("test").ParseFlags(tc.args); err != nil {
				t.Fatal(err)
			}
			objects, err := newAttachmentObjects()
			if (err != nil) != (tc.err != "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("error = %v, want %q", err, tc.err)
			}
			if (objects != nil) != tc.outside {
				t.Errorf("objects = %v", objects)
			}
			for _, dir := range []string{own, filepath.Join(config.GlobalPaths.StateDir, "attachments")} {
				if _, err := os.Stat(dir); (err == nil) != (dir == tc.dir) {
					t.Errorf("%s: %v", dir, err)
				}
			}
		})
	}
}
