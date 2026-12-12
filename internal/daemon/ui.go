// SPDX-License-Identifier: GPL-3.0-or-later
package daemon

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// StatusHeadlessUI is the non-standard 2xx HTTP code returned on GET /ui/health
// when the daemon was compiled without embedded micro-UI assets (`!ui`).
const StatusHeadlessUI = 267

// HealthManifest is returned by GET /ui/health for Pylon and Scope discovery.
type HealthManifest struct {
	Name             string   `json:"name"`
	Label            string   `json:"label"`
	Route            string   `json:"route"`
	Display          string   `json:"display"`
	SetupMode        bool     `json:"setup_mode"`
	AdminOnly        bool     `json:"admin_only"`
	WSPaths          []string `json:"ws_paths"`
	NotificationPath *string  `json:"notification_path"`
}

func defaultUIHealthManifest() HealthManifest {
	return HealthManifest{
		Name:             "hive",
		Label:            "Hive",
		Route:            "/hive",
		Display:          "nav",
		SetupMode:        false,
		AdminOnly:        false,
		WSPaths:          []string{},
		NotificationPath: nil,
	}
}

// HandleUIHealth returns the /ui/health discovery manifest handler.
// When uiEnabled is true it returns 200 OK; otherwise it returns 267 so Pylon
// marks the service healthy without advertising an active micro-UI remote.
func HandleUIHealth(uiEnabled bool) http.HandlerFunc {
	status := StatusHeadlessUI
	if uiEnabled {
		status = http.StatusOK
	}
	manifest := defaultUIHealthManifest()
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(manifest)
	}
}

func registerUIRoutes(mux *http.ServeMux, uiFS fs.FS) {
	uiEnabled := uiFS != nil
	mux.HandleFunc("GET /ui/health", HandleUIHealth(uiEnabled))
	if !uiEnabled {
		return
	}

	fileServer := http.StripPrefix("/ui/", http.FileServerFS(uiFS))
	mux.HandleFunc("GET /ui/", func(w http.ResponseWriter, r *http.Request) {
		clean := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(r.URL.Path, "/ui/")), "/")
		switch {
		case clean == "", clean == "index.html", clean == "remoteEntry.js":
			w.Header().Set("Cache-Control", "no-cache")
		case strings.HasPrefix(clean, "assets/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	})
}
