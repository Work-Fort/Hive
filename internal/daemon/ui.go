// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"github.com/Work-Fort/Proto/wire"
	"google.golang.org/protobuf/proto"
)

// StatusHeadlessUI is the non-standard 2xx HTTP code returned on GET /ui/health
// when the daemon was compiled without embedded micro-UI assets (`!ui`).
const StatusHeadlessUI = 267

// uiHealthManifest builds the GET /ui/health discovery manifest for Pylon and
// Scope as a workfort.common.v1.ServiceManifest. Version and UiHash are set
// only when non-empty so they are omitted from the wire form otherwise.
func uiHealthManifest(version, uiHash string) *commonv1.ServiceManifest {
	m := &commonv1.ServiceManifest{
		Name:         "hive",
		Label:        "Teams",
		Route:        "/hive",
		Display:      "nav",
		SetupMode:    false,
		AdminOnly:    false,
		CommandsPath: proto.String("/v1/commands"),
		// Callers fail closed without them (delegation.proto,
		// project_provisioning.proto).
		Capabilities: []string{"workfort.common.v1.delegation", "workfort.common.v1.delegation_opt_in", "workfort.hive.v1.project_leads"},
		// The IDs POST /v1/refs resolves: documents and model issues.
		EntityPrefixes: []string{"doc_", "mi_"},
		Icon:           "hexagon",
	}
	if version != "" {
		m.Version = proto.String(version)
	}
	if uiHash != "" {
		m.UiHash = proto.String(uiHash)
	}
	return m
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
	body, err := wire.Marshal(uiHealthManifest(version, uiHash))
	if err != nil {
		// The manifest has only plain string/bool fields; this cannot fail.
		panic("daemon: marshal /ui/health manifest: " + err.Error())
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(status)
		_, _ = w.Write(body)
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
