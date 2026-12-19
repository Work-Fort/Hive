// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"testing"

	"github.com/Work-Fort/Hive/internal/builtinroles"
)

func TestREST_BuiltinRolesAreReadOnly(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	if err := builtinroles.Ensure(ctx, e.store, builtinroles.All()); err != nil {
		t.Fatal(err)
	}

	roles := decodeJSON[[]roleResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/roles", "root-tok", nil))
	var onboarding *roleResponse
	for i := range roles {
		if roles[i].Name == builtinroles.OnboardingRole {
			onboarding = &roles[i]
		}
	}
	if onboarding == nil || !onboarding.Builtin || onboarding.BuiltinVersion != builtinroles.All()[0].Version {
		t.Fatalf("GET /v1/roles onboarding = %+v", onboarding)
	}
	path := "/v1/roles/" + onboarding.ID

	e.expect(http.StatusConflict, http.MethodPut, path, "root-tok", map[string]any{"name": "renamed", "parent_id": ""})
	e.expect(http.StatusConflict, http.MethodDelete, path, "root-tok", nil)
	e.expect(http.StatusConflict, http.MethodPost, path+"/documents", "root-tok", map[string]any{"title": "x", "content": "y"})

	docs := decodeJSON[[]documentResponse](t, e.expect(http.StatusOK, http.MethodGet, path+"/documents", "root-tok", nil))
	if len(docs) != 1 {
		t.Fatalf("onboarding docs = %+v", docs)
	}
	docPath := "/v1/documents/" + docs[0].ID
	e.expect(http.StatusConflict, http.MethodPut, docPath, "root-tok", map[string]any{"title": "x", "content": "y"})
	e.expect(http.StatusConflict, http.MethodDelete, docPath, "root-tok", nil)

	// Operators customise it through a child role, which stays editable.
	child := decodeJSON[roleResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/roles", "root-tok",
		map[string]any{"name": "onboarding-acme", "parent_id": onboarding.ID}))
	if child.Builtin || child.ParentID != onboarding.ID {
		t.Errorf("child = %+v", child)
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/roles/"+child.ID+"/documents", "root-tok", map[string]any{"title": "extra", "content": "be nice"})
	e.expect(http.StatusOK, http.MethodPut, "/v1/roles/"+child.ID, "root-tok", map[string]any{"name": "onboarding-acme2", "parent_id": onboarding.ID})

	// The built-in role is untouched.
	got, err := e.store.GetRole(ctx, onboarding.ID)
	if err != nil || got.Name != builtinroles.OnboardingRole {
		t.Errorf("built-in role = %+v, %v", got, err)
	}
	e.expect(http.StatusNotFound, http.MethodPut, "/v1/roles/rl_missing", "root-tok", map[string]any{"name": "x", "parent_id": ""})
}
