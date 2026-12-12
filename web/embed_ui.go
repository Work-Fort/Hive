// SPDX-License-Identifier: GPL-3.0-or-later
//go:build ui

package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// UIEnabled reports whether embedded micro-UI assets were compiled into the binary.
const UIEnabled = true

// Assets returns the embedded web/dist filesystem served under /ui/.
func Assets() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return nil
	}
	return sub
}
