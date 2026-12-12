// SPDX-License-Identifier: GPL-3.0-or-later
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

		var body map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode manifest: %v", err)
		}
		if body["name"] != "hive" || body["label"] != "Hive" || body["route"] != "/hive" || body["display"] != "nav" {
			t.Fatalf("unexpected manifest identity fields: %+v", body)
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
