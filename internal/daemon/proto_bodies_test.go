// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

// untypedBodiesFile lists the REST bodies that are not a Proto type yet, one
// "<METHOD> <path> <request|response>" per line: the UI- and CLI-only routes
// as they were when the check was added, and the answers whose generated
// writers come in a later release (Proto docs/service-calls.md). Entries may
// only be removed. Regenerate after making a body typed with
//
//	HIVE_UPDATE_UNTYPED_BODIES=1 go test ./internal/daemon -run TestRESTBodies_AreProtoTypes
const untypedBodiesFile = "testdata/untyped_bodies.txt"

// TestRESTBodies_AreProtoTypes fails on a REST request or response body
// that is not a Proto type (read and written with the wire helpers), unless
// it is in untypedBodiesFile, and on an entry there whose body is typed now
// or gone. A bare array of a Proto type counts as typed (service-calls.md,
// "Bare arrays").
func TestRESTBodies_AreProtoTypes(t *testing.T) {
	_, api := buildAPI(ServerConfig{Health: NewHealthService()})
	oapi := api.OpenAPI()
	reg := oapi.Components.Schemas

	var untyped []string
	ops := 0
	for path, item := range oapi.Paths {
		for method, op := range map[string]*huma.Operation{
			http.MethodGet: item.Get, http.MethodPost: item.Post, http.MethodPut: item.Put,
			http.MethodPatch: item.Patch, http.MethodDelete: item.Delete,
		} {
			if op == nil {
				continue
			}
			ops++
			if rb := op.RequestBody; rb != nil {
				if s := jsonSchema(rb.Content); s != nil && !schemaIsProto(reg, s) {
					untyped = append(untyped, method+" "+path+" request")
				}
			}
			for code, resp := range op.Responses {
				if !strings.HasPrefix(code, "2") || resp == nil {
					continue
				}
				if s := jsonSchema(resp.Content); s != nil && !schemaIsProto(reg, s) {
					untyped = append(untyped, method+" "+path+" response")
					break
				}
			}
		}
	}
	if ops == 0 {
		t.Fatal("no operations checked")
	}
	slices.Sort(untyped)
	untyped = slices.Compact(untyped)

	if os.Getenv("HIVE_UPDATE_UNTYPED_BODIES") != "" {
		content := "# REST bodies that are not a Proto type yet (see TestRESTBodies_AreProtoTypes).\n" +
			"# Only remove entries; a new endpoint must use Proto types.\n" + strings.Join(untyped, "\n") + "\n"
		if err := os.WriteFile(untypedBodiesFile, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}

	raw, err := os.ReadFile(untypedBodiesFile)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			allowed[line] = true
		}
	}
	for _, u := range untyped {
		if !allowed[u] {
			t.Errorf("%s: the body is not a Proto type. Read and write it with a generated workfort type and the wire helpers (see protoBody)", u)
		}
		delete(allowed, u)
	}
	for stale := range allowed {
		t.Errorf("%s: listed in %s but typed now or gone: remove the line", stale, untypedBodiesFile)
	}
}

// jsonSchema is the schema of the JSON content of a request or response, or
// nil when it has none.
func jsonSchema(content map[string]*huma.MediaType) *huma.Schema {
	for ct, mt := range content {
		if mt != nil && mt.Schema != nil && (ct == "application/json" || strings.HasSuffix(ct, "+json") && ct != "application/problem+json") {
			return mt.Schema
		}
	}
	return nil
}

// schemaIsProto reports whether s (or the schema it refers to) is the
// schema of a Proto message (protoSchema, tagProto), or an array of them.
func schemaIsProto(reg huma.Registry, s *huma.Schema) bool {
	if s.Ref != "" {
		if s = reg.SchemaFromRef(s.Ref); s == nil {
			return false
		}
	}
	if _, ok := s.Extensions[protoMessageExt]; ok {
		return true
	}
	return s.Type == huma.TypeArray && s.Items != nil && schemaIsProto(reg, s.Items)
}

func TestSchemaIsProto(t *testing.T) {
	_, api := buildAPI(ServerConfig{Health: NewHealthService()})
	reg := api.OpenAPI().Components.Schemas
	for _, c := range []struct {
		s    *huma.Schema
		want bool
	}{
		{claimAgentBody{}.Schema(reg), true},
		{runtimeImageBody{}.Schema(reg), true},
		{&huma.Schema{Type: huma.TypeArray, Items: runtimeImageBody{}.Schema(reg)}, true},
		{huma.SchemaFromType(reg, reflect.TypeFor[wakeResponse]()), false},
	} {
		if got := schemaIsProto(reg, c.s); got != c.want {
			t.Errorf("%s: %v, want %v", c.s.Description, got, c.want)
		}
	}
}
