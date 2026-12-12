// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"strconv"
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
	Version          string   `json:"version,omitempty"`
	UIHash           string   `json:"ui_hash,omitempty"`
}

func defaultUIHealthManifest(version, uiHash string) HealthManifest {
	return HealthManifest{
		Name:             "hive",
		Label:            "Hive",
		Route:            "/hive",
		Display:          "nav",
		SetupMode:        false,
		AdminOnly:        false,
		WSPaths:          []string{},
		NotificationPath: nil,
		Version:          version,
		UIHash:           uiHash,
	}
}

// computeUIHash computes a deterministic 16-hex SHA-256 digest over the files
// in uiFS. Returns "" if uiFS is nil or contains no files.
func computeUIHash(uiFS fs.FS) string {
	if uiFS == nil {
		return ""
	}
	h := sha256.New()
	fileCount := 0
	err := fs.WalkDir(uiFS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(uiFS, p)
		if err != nil {
			return err
		}
		fileCount++
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strconv.Itoa(len(data))))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		return nil
	})
	if err != nil || fileCount == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// HandleUIHealth returns the /ui/health discovery manifest handler.
// When uiEnabled is true it returns 200 OK; otherwise it returns 267 so Pylon
// marks the service healthy without advertising an active micro-UI remote.
func HandleUIHealth(uiEnabled bool, version, uiHash string) http.HandlerFunc {
	status := StatusHeadlessUI
	if uiEnabled {
		status = http.StatusOK
	}
	manifest := defaultUIHealthManifest(version, uiHash)
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(manifest)
	}
}

func registerUIRoutes(mux *http.ServeMux, uiFS fs.FS, version string) {
	uiEnabled := uiFS != nil
	uiHash := computeUIHash(uiFS)
	mux.HandleFunc("GET /ui/health", HandleUIHealth(uiEnabled, version, uiHash))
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
