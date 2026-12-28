// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// TestVerifiedNode: the token goes only to the designated node.
func TestVerifiedNode(t *testing.T) {
	ca := newTestCA(t, "nexus")
	nodes := testNodes(t, newTestCA(t, "nodes"), "")
	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	for name, c := range map[string]struct {
		names []string
		ok    bool
	}{
		"designated node":   {[]string{"nexus-1.test"}, true},
		"other node":        {[]string{"nexus-2.test"}, false},
		"shared by nodes":   {[]string{"nexus-1.test", "nexus-2.test"}, false},
		"no configured one": {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			var requests int
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				fmt.Fprint(w, `{"credential":{"drive_id":"d","enrollment_id":"enr-1","status":"DRIVE_CREDENTIAL_STATUS_PENDING"}}`)
			}))
			// All of them are valid for the address, as with a shared proxy name.
			srv.TLS = &tls.Config{Certificates: []tls.Certificate{ca.leaf(t, "x", append(c.names, "localhost"), x509.ExtKeyUsageServerAuth)}}
			srv.StartTLS()
			defer srv.Close()
			nodeURL := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
			base, err := nexus.New(nexus.Config{URL: nodeURL})
			must(t, err)
			client, err := base.ForVerifiedNode(nodeURL, roots, nodes.VerifyServer("node-1"))
			must(t, err)
			err = client.EnrollDriveCredential(context.Background(), domain.DriveEnrollment{DriveID: "d", EnrollmentID: "enr-1", Token: "secret-token"})
			if (err == nil) != c.ok || (requests > 0) != c.ok {
				t.Errorf("err %v, %d requests", err, requests)
			}
			if err != nil && strings.Contains(err.Error(), "secret-token") {
				t.Error("the error has the token")
			}
		})
	}
}
