// SPDX-License-Identifier: GPL-3.0-or-later
//go:build !ui

package web

import "testing"

func TestHeadlessBuild(t *testing.T) {
	if UIEnabled {
		t.Fatal("expected UIEnabled to be false in headless build")
	}
	if Assets() != nil {
		t.Fatal("expected Assets() to be nil in headless build")
	}
}
