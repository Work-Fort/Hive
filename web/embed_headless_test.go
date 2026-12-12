// SPDX-License-Identifier: Apache-2.0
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
