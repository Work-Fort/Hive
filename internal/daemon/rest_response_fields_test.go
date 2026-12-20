// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

// Huma rebuilds a top-level response struct to add $schema and copies only its
// exported fields. An embedded unexported struct counts as unexported, so all
// its promoted fields silently disappear from the answer (the OpenAPI schema
// still lists them). Nested structs are not rebuilt and keep their fields.
func TestResponses_NoTopLevelUnexportedEmbed(t *testing.T) {
	_, api := buildAPI(ServerConfig{Health: NewHealthService()})
	oapi := api.OpenAPI()
	checked := 0
	for path, item := range oapi.Paths {
		for _, op := range []*huma.Operation{item.Get, item.Put, item.Post, item.Delete, item.Options, item.Head, item.Patch, item.Trace} {
			if op == nil {
				continue
			}
			for status, resp := range op.Responses {
				for _, content := range resp.Content {
					if content.Schema == nil || content.Schema.Ref == "" {
						continue
					}
					typ := oapi.Components.Schemas.TypeFromRef(content.Schema.Ref)
					for typ != nil && typ.Kind() == reflect.Pointer {
						typ = typ.Elem()
					}
					if typ == nil || typ.Kind() != reflect.Struct {
						continue
					}
					checked++
					for i := range typ.NumField() {
						if f := typ.Field(i); f.Anonymous && !f.IsExported() {
							t.Errorf("%s %s (%s): response type %s embeds unexported %s, whose fields Huma drops; embed an exported struct",
								op.Method, path, status, typ, f.Name)
						}
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no response types checked")
	}
}

func TestCreateAPIKey_ReturnsMetadataAndKeyOnce(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.srv.Handler = NewServer(ServerConfig{
		OIDCValidator:   e.tokens,
		APIKeyValidator: hiveauth.NewAPIKeyValidator(e.store),
		Policy:          e.prov,
		BootstrapAdmins: []string{"root-admin"},
		Health:          NewHealthService(),
		Store:           e.store,
	}).Handler

	var logs bytes.Buffer
	level := log.GetLevel()
	log.SetOutput(&logs)
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		log.SetLevel(level)
	})

	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	out := e.expect(http.StatusCreated, http.MethodPost, "/v1/api-keys", "root-tok", map[string]any{
		"name": "ci", "principal": e.agentA.ID, "scopes": []string{"task:read"}, "expires_at": expires,
	})
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(out, &fields); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, f := range []string{"$schema", "id", "name", "principal", "key_prefix", "scopes", "expires_at", "created_at", "key"} {
		if _, ok := fields[f]; !ok {
			t.Errorf("creation answer lacks %q", f)
		}
	}
	var created createAPIKeyResponse
	if err := json.Unmarshal(out, &created); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if created.ID == "" || created.Key == "" {
		t.Fatal("creation answer lacks the id or the key")
	}
	if created.Name != "ci" || created.Principal != e.agentA.ID || !slices.Equal(created.Scopes, []string{"task:read"}) ||
		created.ExpiresAt == nil || !created.ExpiresAt.Equal(expires) || created.CreatedAt.IsZero() ||
		created.KeyPrefix == "" || !strings.HasPrefix(created.Key, created.KeyPrefix) {
		t.Errorf("creation metadata is wrong: %+v", created.APIKeyFields)
	}

	// The key itself is in no later answer.
	for _, path := range []string{"/v1/api-keys", "/v1/api-keys?principal=" + e.agentA.ID, "/v1/api-keys/" + created.ID} {
		got := e.expect(http.StatusOK, http.MethodGet, path, "root-tok", nil)
		if !bytes.Contains(got, []byte(created.ID)) {
			t.Errorf("GET %s lacks the new key's id", path)
		}
		if bytes.Contains(got, []byte(created.Key)) || bytes.Contains(got, []byte(`"key":`)) {
			t.Errorf("GET %s exposes the key", path)
		}
	}

	// The returned id revokes the key.
	tasks := "/v1/teams/" + e.teamA.ID + "/tasks"
	e.expect(http.StatusForbidden, http.MethodGet, tasks, created.Key, nil) // authenticated, no grant
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/api-keys/"+created.ID, "root-tok", nil)
	e.expect(http.StatusUnauthorized, http.MethodGet, tasks, created.Key, nil)

	if bytes.Contains(logs.Bytes(), []byte(created.Key)) {
		t.Error("the key was logged")
	}
}
