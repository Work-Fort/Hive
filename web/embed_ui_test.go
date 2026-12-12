// SPDX-License-Identifier: GPL-3.0-or-later
//go:build ui

package web

import (
	"io/fs"
	"testing"
)

func TestUIBuildEmbedsRemoteEntry(t *testing.T) {
	if !UIEnabled {
		t.Fatal("expected UIEnabled to be true when built with -tags ui")
	}
	assets := Assets()
	if assets == nil {
		t.Fatal("expected non-nil Assets() when built with -tags ui")
	}
	f, err := fs.ReadFile(assets, "remoteEntry.js")
	if err != nil {
		t.Fatalf("read embedded remoteEntry.js: %v", err)
	}
	if len(f) == 0 {
		t.Fatal("embedded remoteEntry.js is empty")
	}
}
