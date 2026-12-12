// SPDX-License-Identifier: GPL-3.0-or-later
//go:build !ui

package web

import "io/fs"

// UIEnabled reports whether embedded micro-UI assets were compiled into the binary.
const UIEnabled = false

// Assets returns nil in headless builds compiled without the ui build tag.
func Assets() fs.FS {
	return nil
}
