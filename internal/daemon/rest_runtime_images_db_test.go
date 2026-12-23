// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Work-Fort/Proto/wire"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/replace"
)

// newRuntimeImageEnv is newReplaceEnv with the runtime images in the
// database, as the daemon runs.
func newRuntimeImageEnv(t *testing.T) *replaceEnv {
	t.Helper()
	e := newReplaceEnv(t)
	catalog := replace.NewRuntimeImageCatalog(e.store)
	e.svc.Catalog = catalog
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: NewHealthService(), Store: e.store, Provisioning: e.provisioning, Replacements: e.svc, RuntimeImages: catalog,
	})
	e.tokens["flow-tok"] = hiveauth.Identity{Subject: "flow-svc", Username: "flow-svc", AuthMethod: "mtls"}
	e.grant("flow-svc", "*", "profile:resolve")
	return e
}

func TestREST_RuntimeImagesWrite(t *testing.T) {
	e := newRuntimeImageEnv(t)
	put := func(want int, tok, runtime, toolSet string, body any) *hivev1.RuntimeImage {
		t.Helper()
		out := e.expect(want, http.MethodPut, "/v1/runtime-images/"+url.PathEscape(runtime)+"/"+url.PathEscape(toolSet), tok, body)
		got := &hivev1.RuntimeImage{}
		if want == http.StatusOK {
			if err := wire.Unmarshal(out, got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	resolve := func(want int, toolSet string) string {
		t.Helper()
		q := url.Values{"runtime": {"acp"}, "tool_set": {toolSet}}
		out := e.expect(want, http.MethodGet, "/v1/runtime-images/resolve?"+q.Encode(), "flow-tok", nil)
		got := &hivev1.RuntimeImage{}
		if want == http.StatusOK {
			if err := wire.Unmarshal(out, got); err != nil {
				t.Fatal(err)
			}
		}
		return got.Image
	}

	// Changes need agent:manage on every team.
	for _, tok := range []string{"agent-tok", "lead-tok", "carol-tok", "reader-tok", "flow-tok"} {
		put(http.StatusForbidden, tok, "adjutant-acp", "dev", map[string]string{"image": "reg/acp-dev:v1"})
		e.expect(http.StatusForbidden, http.MethodDelete, "/v1/runtime-images/adjutant-acp/dev", tok, nil)
	}
	resolve(http.StatusNotFound, "dev")

	// Names are case-insensitive and stored in lower case.
	got := put(http.StatusOK, "root-tok", "Adjutant-ACP", "Dev", map[string]string{"image": "reg/acp-dev:v1"})
	if got.Runtime != "adjutant-acp" || got.ToolSet != "dev" || got.Image != "reg/acp-dev:v1" {
		t.Errorf("put = %v", got)
	}
	// It takes effect without a restart, and so does every change.
	if img := resolve(http.StatusOK, "dev"); img != "reg/acp-dev:v1" {
		t.Errorf("resolve = %q", img)
	}
	e.grant("carol", "*", "agent:manage")
	put(http.StatusOK, "carol-tok", "adjutant-acp", "DEV", map[string]string{"runtime": "ADJUTANT-ACP", "image": "reg/acp-dev:v2"})
	if img := resolve(http.StatusOK, "dev"); img != "reg/acp-dev:v2" {
		t.Errorf("resolve after change = %q", img)
	}

	// An image appears only once.
	out := e.expect(http.StatusConflict, http.MethodPut, "/v1/runtime-images/adjutant-openai/dev", "root-tok", map[string]string{"image": "reg/acp-dev:v2"})
	if !strings.Contains(string(out), "listed twice") {
		t.Errorf("409 body = %s", out)
	}
	// No empty names or images, no whitespace, and the body must match the path.
	put(http.StatusUnprocessableEntity, "root-tok", " ", "dev", map[string]string{"image": "reg/x:v1"})
	put(http.StatusUnprocessableEntity, "root-tok", "adjutant-acp", " ", map[string]string{"image": "reg/x:v1"})
	put(http.StatusUnprocessableEntity, "root-tok", "adjutant-acp", "base", map[string]string{"image": ""})
	put(http.StatusUnprocessableEntity, "root-tok", "adjutant-acp", "base", map[string]string{"image": "reg/x v1"})
	put(http.StatusUnprocessableEntity, "root-tok", "adjutant-acp", "base", map[string]string{"tool_set": "other", "image": "reg/x:v1"})

	list := &hivev1.ListRuntimeImagesResponse{}
	if err := wire.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/runtime-images", "reader-tok", nil), list); err != nil {
		t.Fatal(err)
	}
	if len(list.Images) != 1 || list.Images[0].Image != "reg/acp-dev:v2" {
		t.Errorf("list = %v", list)
	}

	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/runtime-images/ADJUTANT-ACP/dev", "root-tok", nil)
	e.expect(http.StatusNotFound, http.MethodDelete, "/v1/runtime-images/adjutant-acp/dev", "root-tok", nil)
	resolve(http.StatusNotFound, "dev")
}

// The replacement service sees changes at once: it decides the target image
// of an agent from what the database lists now.
func TestRuntimeImagesLiveForReplacements(t *testing.T) {
	e := newRuntimeImageEnv(t)
	ctx := context.Background()
	if m := e.svc.RuntimeImagesMap(ctx); m != nil {
		t.Fatalf("map before = %v", m)
	}
	e.expect(http.StatusOK, http.MethodPut, "/v1/runtime-images/adjutant-acp/dev", "root-tok", map[string]string{"image": "reg/acp-dev:v1"})
	if m := e.svc.RuntimeImagesMap(ctx); m["adjutant-acp"]["dev"] != "reg/acp-dev:v1" {
		t.Errorf("map after put = %v", m)
	}
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/runtime-images/adjutant-acp/dev", "root-tok", nil)
	if m := e.svc.RuntimeImagesMap(ctx); m != nil {
		t.Errorf("map after delete = %v", m)
	}
}
