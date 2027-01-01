// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

func TestUIHealth_HeadlessAndEnabled(t *testing.T) {
	store, err := openTestStore(t)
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

		if ct := rr.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("headless /ui/health Content-Type = %q, want application/json", ct)
		}
		body := assertUIHealthWire(t, rr.Body.Bytes(), "v0.11.0", "")
		if _, exists := body["ui_hash"]; exists {
			t.Fatalf("ui_hash should be omitted when headless, got %v", body["ui_hash"])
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

		if ct := rrHealth.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("GET /ui/health Content-Type = %q, want application/json", ct)
		}
		wantHash := computeUIHash(fsys)
		if len(wantHash) != 16 {
			t.Fatalf("computeUIHash = %q, want 16 hex chars", wantHash)
		}
		assertUIHealthWire(t, rrHealth.Body.Bytes(), "v0.11.0", wantHash)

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

// assertUIHealthWire checks the /ui/health body is snake_case ProtoJSON for
// workfort.common.v1.ServiceManifest with Hive's identity fields, and returns
// it decoded as a generic map.
func assertUIHealthWire(t *testing.T, raw []byte, wantVersion, wantHash string) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode manifest: %v (%s)", err, raw)
	}
	want := map[string]any{"name": "hive", "label": "Teams", "route": "/hive", "display": "nav", "commands_path": "/v1/commands", "icon": "hexagon"}
	if wantVersion != "" {
		want["version"] = wantVersion
	}
	if wantHash != "" {
		want["ui_hash"] = wantHash
	}
	if got := body["capabilities"]; fmt.Sprint(got) != "[workfort.common.v1.delegation workfort.common.v1.delegation_opt_in workfort.hive.v1.project_leads]" {
		t.Errorf("manifest capabilities = %v", got)
	}
	delete(body, "capabilities")
	if got := body["entity_prefixes"]; fmt.Sprint(got) != "[doc_ mi_]" {
		t.Errorf("manifest entity_prefixes = %v", got)
	}
	delete(body, "entity_prefixes")
	for k, v := range want {
		if body[k] != v {
			t.Errorf("manifest[%q] = %v, want %v (%s)", k, body[k], v, raw)
		}
	}
	for k := range body {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected manifest key %q (%s)", k, raw)
		}
	}
	for _, camel := range []string{"uiHash", "setupMode", "adminOnly", "wsPaths", "notificationPath", "commandsPath", "entityPrefixes"} {
		if _, exists := body[camel]; exists {
			t.Errorf("manifest contains camelCase key %q (%s)", camel, raw)
		}
	}

	var m commonv1.ServiceManifest
	if err := wire.Unmarshal(raw, &m); err != nil {
		t.Fatalf("wire.Unmarshal ServiceManifest: %v", err)
	}
	if m.GetName() != "hive" || m.GetLabel() != "Teams" || m.GetRoute() != "/hive" || m.GetDisplay() != "nav" {
		t.Errorf("round-trip identity = %q/%q/%q/%q", m.GetName(), m.GetLabel(), m.GetRoute(), m.GetDisplay())
	}
	if m.GetSetupMode() || m.GetAdminOnly() {
		t.Errorf("round-trip setup_mode=%v admin_only=%v, want false", m.GetSetupMode(), m.GetAdminOnly())
	}
	if (m.Version != nil) != (wantVersion != "") || m.GetVersion() != wantVersion {
		t.Errorf("round-trip version = %v, want %q", m.Version, wantVersion)
	}
	if m.GetCommandsPath() != "/v1/commands" {
		t.Errorf("round-trip commands_path = %q, want /v1/commands", m.GetCommandsPath())
	}
	if !slices.Equal(m.GetEntityPrefixes(), []string{"doc_", "mi_"}) || m.GetIcon() != "hexagon" {
		t.Errorf("round-trip entity_prefixes = %v, icon = %q", m.GetEntityPrefixes(), m.GetIcon())
	}
	if (m.UiHash != nil) != (wantHash != "") || m.GetUiHash() != wantHash {
		t.Errorf("round-trip ui_hash = %v, want %q", m.UiHash, wantHash)
	}
	again, err := wire.Marshal(&m)
	if err != nil {
		t.Fatalf("wire.Marshal ServiceManifest: %v", err)
	}
	if string(again) != string(raw) {
		t.Errorf("round-trip not byte-stable:\n got %s\nwant %s", again, raw)
	}
	return body
}

func TestUIHealthManifest_OptionalFields(t *testing.T) {
	m := uiHealthManifest("", "")
	if m.Version != nil || m.UiHash != nil {
		t.Fatalf("empty version/hash must leave optional fields unset: %+v", m)
	}
	raw, err := wire.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(raw), `{"name":"hive","label":"Teams","route":"/hive","display":"nav","commands_path":"/v1/commands","capabilities":["workfort.common.v1.delegation","workfort.common.v1.delegation_opt_in","workfort.hive.v1.project_leads"],"entity_prefixes":["doc_","mi_"],"icon":"hexagon"}`; got != want {
		t.Fatalf("manifest = %s, want %s", got, want)
	}
}
