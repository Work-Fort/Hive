// SPDX-License-Identifier: Apache-2.0
package nexus

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestKeyedDrives(t *testing.T) {
	var path string
	var body map[string]any
	status, answer := 201, `{"drive":{"id":"drv-1"},"revision":"1"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		body = nil
		_ = json.Unmarshal(raw, &body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	c, err := New(Config{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	create := func() error {
		_, err := c.CreateDrive(ctx, domain.NewDrive{Name: "a-state", Size: "10G", MountPath: "/state", IdempotencyKey: "k:drive:state"})
		return err
	}
	if err := create(); err != nil || path != "POST /v1/keyed/drives" || body["idempotency_key"] != "k:drive:state" || body["mount_path"] != "/state" {
		t.Errorf("create: %v, %s %v", err, path, body)
	}
	if _, err := c.CreateDrive(ctx, domain.NewDrive{Name: "x"}); err == nil {
		t.Error("created a drive without a key")
	}
	del := domain.DriveDeletion{IdempotencyKey: "c", DriveID: "drv-1", ExpectedIdempotencyKey: "k:drive:state", ExpectedRevision: 1}
	status, answer = 200, `{"drive_id":"drv-1","already_removed":true}`
	if err := c.ConditionalDeleteDrive(ctx, del); err != nil ||
		path != "POST /v1/keyed/drives/drv-1/conditional-delete" || body["expected_revision"] != "1" {
		t.Errorf("delete: %v, %s %v", err, path, body)
	}

	for _, tc := range []struct {
		name    string
		status  int
		answer  string
		code    domain.RefusalCode
		refused bool
	}{
		{"in use", 409, `{"code":"PROVISIONING_ERROR_CODE_RESOURCE_IN_USE"}`, domain.RefusalInUse, true},
		{"changed", 409, `{"code":"PROVISIONING_ERROR_CODE_RESOURCE_CHANGED"}`, domain.RefusalChanged, true},
		{"denied", 403, `{"code":"PROVISIONING_ERROR_CODE_DELEGATION_DENIED"}`, domain.RefusalDenied, true},
		{"name taken", 409, `{"code":"PROVISIONING_ERROR_CODE_RESOURCE_NAME_TAKEN"}`, domain.RefusalNameTaken, true},
		{"limit", 422, `{"code":"PROVISIONING_ERROR_CODE_LIMIT_EXCEEDED"}`, domain.RefusalLimitExceeded, true},
		{"other reason", 422, `{"code":"PROVISIONING_ERROR_CODE_SOURCE_NOT_PUBLIC"}`, "", true},
		{"timeout", 408, ``, "", false},
		{"too many requests", 429, ``, "", false},
		{"older", 404, `404 page not found`, "", true},
		{"unknown", 409, `{"code":"PROVISIONING_ERROR_CODE_OUTCOME_UNKNOWN"}`, "", false},
		{"in progress", 409, `{"code":"PROVISIONING_ERROR_CODE_OPERATION_IN_PROGRESS"}`, "", false},
		{"server error", 502, ``, "", false},
		{"malformed success", 201, `{`, "", false},
		{"no drive", 201, `{}`, "", false},
	} {
		status, answer = tc.status, tc.answer
		err := create()
		if code, refused := domain.Refused(err); err == nil || refused != tc.refused || code != tc.code {
			t.Errorf("%s: %v, code %v, refused %v", tc.name, err, code, refused)
		}
	}
}
