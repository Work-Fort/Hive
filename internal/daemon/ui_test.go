// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

func TestUIHealth_HeadlessAndEnabled(t *testing.T) {
	store, err := openTestStore("")
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	health := NewHealthService()
	prov := NewProvisioningService(store, health, 10)

	t.Run("headless returns 267 and manifest without auth", func(t *testing.T) {
		srv := NewServer(ServerConfig{
			Version:         "v0.11.0",
			APIKeyValidator: hiveauth.NewAPIKeyValidator(store),
			Health:          health,
			Store:           store,
			Provisioning:    prov,
			UIAssets:        nil,
		})

		req := httptest.NewRequest(http.MethodGet, "/ui/health", nil)
		rr := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rr, req)
		if rr.Code != StatusHeadlessUI {
			t.Fatalf("status = %d, want %d (%s)", rr.Code, StatusHeadlessUI, rr.Body.String())
		}
		if cc := rr.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("headless /ui/health Cache-Control = %q, want no-cache", cc)
		}

		var body map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode manifest: %v", err)
		}
		if body["name"] != "hive" || body["label"] != "Hive" || body["route"] != "/hive" || body["display"] != "nav" {
			t.Fatalf("unexpected manifest identity fields: %+v", body)
		}
		if body["version"] != "v0.11.0" {
			t.Fatalf("version = %v, want v0.11.0", body["version"])
		}
		if _, exists := body["ui_hash"]; exists {
			t.Fatalf("ui_hash should be omitted when headless, got %v", body["ui_hash"])
		}
		if ws, ok := body["ws_paths"].([]any); !ok || len(ws) != 0 {
			t.Fatalf("ws_paths = %T (%v), want empty JSON array []", body["ws_paths"], body["ws_paths"])
		}
		if v, exists := body["notification_path"]; !exists || v != nil {
			t.Fatalf("notification_path = %v (exists=%v), want null", v, exists)
		}
	})

	t.Run("ui enabled returns 200 and serves remoteEntry.js without auth", func(t *testing.T) {
		fsys := fstest.MapFS{
			"remoteEntry.js":       {Data: []byte("export const manifest = {};")},
			"index.html":           {Data: []byte("<html></html>")},
			"assets/hive-12345.js": {Data: []byte("console.log('ok');")},
		}
		srv := NewServer(ServerConfig{
			Version:         "v0.11.0",
			APIKeyValidator: hiveauth.NewAPIKeyValidator(store),
			Health:          health,
			Store:           store,
			Provisioning:    prov,
			UIAssets:        fsys,
		})

		reqHealth := httptest.NewRequest(http.MethodGet, "/ui/health", nil)
		rrHealth := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rrHealth, reqHealth)
		if rrHealth.Code != http.StatusOK {
			t.Fatalf("GET /ui/health status = %d, want 200", rrHealth.Code)
		}
		if cc := rrHealth.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET /ui/health Cache-Control = %q, want no-cache", cc)
		}

		var body map[string]any
		if err := json.Unmarshal(rrHealth.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode ui /ui/health: %v", err)
		}
		if body["version"] != "v0.11.0" {
			t.Fatalf("version = %v, want v0.11.0", body["version"])
		}
		wantHash := computeUIHash(fsys)
		gotHash, _ := body["ui_hash"].(string)
		if len(gotHash) != 16 || gotHash != wantHash {
			t.Fatalf("ui_hash = %q (len=%d), want deterministic 16-hex %q", gotHash, len(gotHash), wantHash)
		}

		reqEntry := httptest.NewRequest(http.MethodGet, "/ui/remoteEntry.js", nil)
		rrEntry := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rrEntry, reqEntry)
		if rrEntry.Code != http.StatusOK {
			t.Fatalf("GET /ui/remoteEntry.js status = %d, want 200", rrEntry.Code)
		}
		if cc := rrEntry.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("remoteEntry Cache-Control = %q, want no-cache", cc)
		}

		reqAsset := httptest.NewRequest(http.MethodGet, "/ui/assets/hive-12345.js", nil)
		rrAsset := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rrAsset, reqAsset)
		if rrAsset.Code != http.StatusOK || !strings.Contains(rrAsset.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("asset status=%d cc=%q", rrAsset.Code, rrAsset.Header().Get("Cache-Control"))
		}

		reqMissing := httptest.NewRequest(http.MethodGet, "/ui/does-not-exist.js", nil)
		rrMissing := httptest.NewRecorder()
		srv.Handler.ServeHTTP(rrMissing, reqMissing)
		if rrMissing.Code != http.StatusNotFound {
			t.Errorf("missing asset status = %d, want 404", rrMissing.Code)
		}
	})
}

func TestComputeUIHash(t *testing.T) {
	if got := computeUIHash(nil); got != "" {
		t.Fatalf("computeUIHash(nil) = %q, want empty string", got)
	}
	if got := computeUIHash(fstest.MapFS{}); got != "" {
		t.Fatalf("computeUIHash(empty) = %q, want empty string", got)
	}

	fsA := fstest.MapFS{
		"remoteEntry.js":       {Data: []byte("export const manifest = {v: 1};")},
		"assets/hive-12345.js": {Data: []byte("console.log('v1');")},
	}
	h1 := computeUIHash(fsA)
	h2 := computeUIHash(fsA)
	if len(h1) != 16 {
		t.Fatalf("hash length = %d (%q), want 16 hex chars", len(h1), h1)
	}
	for _, c := range h1 {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			t.Fatalf("hash %q contains non-lowercase-hex char %q", h1, c)
		}
	}
	if h1 != h2 {
		t.Fatalf("hash not deterministic: %q != %q", h1, h2)
	}

	fsChangedEntry := fstest.MapFS{
		"remoteEntry.js":       {Data: []byte("export const manifest = {v: 2};")},
		"assets/hive-12345.js": {Data: []byte("console.log('v1');")},
	}
	if h3 := computeUIHash(fsChangedEntry); h3 == h1 {
		t.Fatalf("expected different hash when remoteEntry.js changes, both %q", h1)
	}

	fsChangedAsset := fstest.MapFS{
		"remoteEntry.js":       {Data: []byte("export const manifest = {v: 1};")},
		"assets/hive-12345.js": {Data: []byte("console.log('v2');")},
	}
	if h4 := computeUIHash(fsChangedAsset); h4 == h1 {
		t.Fatalf("expected different hash when asset content changes, both %q", h1)
	}
}
