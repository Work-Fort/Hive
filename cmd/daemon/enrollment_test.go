// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestNewEnrollment_Flags(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	viper.Set("agent-cert-lifetime", time.Hour)
	if svc, ca, err := newEnrollment(nil, false, t.TempDir(), ""); err != nil || svc == nil || ca != nil {
		t.Errorf("without flags: %v, CA %q", err, ca)
	}
	viper.Set("agent-ca-url", "https://ca.test")
	if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "needs all of") {
		t.Errorf("some flags: %v", err)
	}
	for _, k := range enrollmentKeys[:8] {
		viper.Set(k, "x")
	}
	if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "--mtls-addr") {
		t.Errorf("without mTLS: %v", err)
	}
	viper.Reset()
	viper.Set("agent-cert-lifetime", 0)
	if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); err == nil {
		t.Error("a lifetime of 0 was accepted")
	}
}

func TestLocalKeyDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	d := localKeyDir(dir)
	for _, id := range []string{"", "../x", "a/b"} {
		if d.Write(id, "k") == nil {
			t.Errorf("wrote the key of %q", id)
		}
	}
	for _, key := range []string{"one", "two"} {
		if err := d.Write("dev", key); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "dev.key")
		b, err := os.ReadFile(path)
		if err != nil || string(b) != key+"\n" {
			t.Errorf("key = %q, %v", b, err)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, %v", fi.Mode(), err)
		}
	}
	for range 2 { // also when it is gone
		if err := d.Remove("dev"); err != nil {
			t.Error(err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}
