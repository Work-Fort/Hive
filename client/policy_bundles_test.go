// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"
)

func TestClient_PolicyBundleWritesSendIfMatch(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.Header.Get("If-Match"))
		switch {
		case r.Header.Get("If-Match") == `"3"`:
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"status":409,"detail":"revision conflict: base revision 3 is not the current revision 4"}`)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "")
	ctx := context.Background()

	if _, err := c.UpdatePolicyBundle(ctx, "reader", &policyv1.Bundle{}, IfBundlesRevision(3)); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update err = %v, want ErrConflict", err)
	}
	if _, err := c.CreatePolicyBundle(ctx, &policyv1.Bundle{}, IfBundlesRevision(4)); err != nil {
		t.Fatal(err)
	}
	if err := c.DeletePolicyBundle(ctx, "reader"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateBundleAssignment(ctx, &policyv1.BundleAssignment{}, IfBundlesRevision(0)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateBundleAssignment(ctx, "a1", &policyv1.BundleAssignment{}, IfBundlesRevision(5)); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteBundleAssignment(ctx, "a1", IfBundlesRevision(6)); err != nil {
		t.Fatal(err)
	}
	want := []string{`PUT "3"`, `POST "4"`, `DELETE `, `POST `, `PUT "5"`, `DELETE "6"`}
	if len(got) != len(want) {
		t.Fatalf("requests = %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("request %d = %q, want %q", i, got[i], want[i])
		}
	}
}
