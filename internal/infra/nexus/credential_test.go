// SPDX-License-Identifier: Apache-2.0
package nexus

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestDriveCredentials(t *testing.T) {
	var path string
	var body map[string]any
	status, answer := 200, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.RequestURI()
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
	credential := func(state string) string {
		return fmt.Sprintf(`{"credential":{"drive_id":"d","enrollment_id":"enr-1","status":"DRIVE_CREDENTIAL_STATUS_%s"}}`, state)
	}

	answer = credential("PENDING")
	err = c.EnrollDriveCredential(ctx, domain.DriveEnrollment{IdempotencyKey: "enroll:enr-1", DriveID: "d", EnrollmentID: "enr-1", NodeID: "node-1",
		PrincipalID: "a1", CommonName: "a1.test", DNSNames: []string{"a1.test"}, Token: "tok"})
	want := map[string]any{"idempotency_key": "enroll:enr-1", "drive_id": "d", "enrollment_id": "enr-1", "node_id": "node-1",
		"principal_id": "a1", "subject_common_name": "a1.test", "dns_sans": []any{"a1.test"}, "enrollment_token": "tok"}
	if err != nil || path != "POST /v1/drives/d/credential" || !reflect.DeepEqual(body, want) {
		t.Errorf("enroll: %v, %s %v", err, path, body)
	}
	err = c.RetireDriveCredential(ctx, domain.DriveRetirement{IdempotencyKey: "retire:enr-1", DriveID: "d", EnrollmentID: "enr-1"})
	want = map[string]any{"idempotency_key": "retire:enr-1", "drive_id": "d", "enrollment_id": "enr-1"}
	if err != nil || path != "POST /v1/drives/d/credential/retire" || !reflect.DeepEqual(body, want) {
		t.Errorf("retire: %v, %s %v", err, path, body)
	}

	for state, want := range map[string]domain.DriveCredentialState{
		"PENDING": domain.DriveCredentialPending, "ENROLLED": domain.DriveCredentialOther, "UNSPECIFIED": domain.DriveCredentialOther,
		"FAILED": domain.DriveCredentialStopped, "RETIRED": domain.DriveCredentialStopped, "UNKNOWN_OUTCOME": domain.DriveCredentialStopped,
	} {
		answer = credential(state)
		if got, err := c.DriveCredentialStatus(ctx, "d", "enr-1"); err != nil || got != want || path != "GET /v1/drives/d/credential?enrollment_id=enr-1" {
			t.Errorf("status %s = %q, %v, %s", state, got, err, path)
		}
	}
	if _, err := c.DriveCredentialStatus(ctx, "d", "enr-2"); err == nil {
		t.Error("accepted the credential of another enrollment")
	}
	status = http.StatusNotFound
	if got, err := c.DriveCredentialStatus(ctx, "d", "enr-1"); err != nil || got != domain.DriveCredentialNone {
		t.Errorf("no credential = %q, %v", got, err)
	}
	status = http.StatusBadGateway
	if _, err := c.DriveCredentialStatus(ctx, "d", "enr-1"); domain.RemoteStatus(err) != http.StatusBadGateway {
		t.Errorf("server error = %v", err)
	}

	status = 200
	for in, want := range map[string]domain.NodeCSRIssuer{
		`{}`: {},
		`{"csr_issuer":{"available":true,"node_id":"node-1"}}`:       {Available: true, NodeID: "node-1"},
		`{"csr_issuer":{"unavailable_reason":"shared_certificate"}}`: {UnavailableReason: "shared_certificate"},
	} {
		answer = in
		if got, err := c.CSRIssuer(ctx); err != nil || got != want {
			t.Errorf("issuer of %s = %+v, %v", in, got, err)
		}
	}
}
