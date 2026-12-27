// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"testing"
	"time"
)

func TestNodeDirectory(t *testing.T) {
	dir := t.TempDir()
	ca, key, caPath := writeTestCA(t, dir, "nodes")
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		t.Fatal(err)
	}
	node := EnrollmentNode{ID: "n1", ClientSAN: "n1.nodes.test", ServerSAN: "nexus-1.test"}
	for name, c := range map[string]struct {
		namespace, suffix string
		nodes             []EnrollmentNode
	}{
		"no nodes":                    {"nodes.test", "", nil},
		"no namespace":                {"", "", []EnrollmentNode{node}},
		"agents inside the namespace": {"nodes.test", "agents.nodes.test", []EnrollmentNode{node}},
		"client name elsewhere":       {"other.test", "", []EnrollmentNode{node}},
		"no server name":              {"nodes.test", "", []EnrollmentNode{{ID: "n1", ClientSAN: "n1.nodes.test"}}},
		"same client name":            {"nodes.test", "", []EnrollmentNode{node, {ID: "n2", ClientSAN: "N1.nodes.test", ServerSAN: "nexus-2.test"}}},
		"same server name":            {"nodes.test", "", []EnrollmentNode{node, {ID: "n2", ClientSAN: "n2.nodes.test", ServerSAN: "nexus-1.test"}}},
	} {
		if _, err := NewNodeDirectory(caPEM, c.namespace, c.suffix, c.nodes); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	d, err := NewNodeDirectory(caPEM, "nodes.test", "agents.test", []EnrollmentNode{node})
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := writeSignedLeaf(t, dir, "n1", ca, key, "n1", []string{"n1.nodes.test"}, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	state := &tls.ConnectionState{PeerCertificates: []*x509.Certificate{pair.Leaf}, VerifiedChains: [][]*x509.Certificate{{pair.Leaf, ca}}}
	if id, err := d.ClientNode(state); err != nil || id != "n1" {
		t.Errorf("node = %q, %v", id, err)
	}
	// The connection may be older than the certificate's end.
	d.now = func() time.Time { return pair.Leaf.NotAfter.Add(time.Second) }
	if id, err := d.ClientNode(state); err == nil {
		t.Errorf("an expired certificate is node %q", id)
	}
}
