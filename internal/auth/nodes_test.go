// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"strings"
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
	certPath, keyPath := writeSignedLeaf(t, dir, "n1", ca, key, "n1", []string{"n1.nodes.test"}, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	pin, pin2, pin3 := SPKIPin(pair.Leaf), strings.Repeat("2a", 32), strings.Repeat("3b", 32)
	node := EnrollmentNode{ID: "n1", ClientSAN: "n1.nodes.test", ServerSAN: "nexus-1.test", ClientSPKIPins: []string{pin}}
	pinned := func(pins ...string) []EnrollmentNode {
		n := node
		n.ClientSPKIPins = pins
		return []EnrollmentNode{n}
	}
	other := func(client, server string, pins ...string) []EnrollmentNode {
		return []EnrollmentNode{node, {ID: "n2", ClientSAN: client, ServerSAN: server, ClientSPKIPins: pins}}
	}
	for name, c := range map[string]struct {
		namespace, suffix string
		nodes             []EnrollmentNode
	}{
		"no nodes":                    {"nodes.test", "", nil},
		"no namespace":                {"", "", []EnrollmentNode{node}},
		"agents inside the namespace": {"nodes.test", "agents.nodes.test", []EnrollmentNode{node}},
		"client name elsewhere":       {"other.test", "", []EnrollmentNode{node}},
		"no server name":              {"nodes.test", "", []EnrollmentNode{{ID: "n1", ClientSAN: "n1.nodes.test", ClientSPKIPins: []string{pin}}}},
		"same client name":            {"nodes.test", "", other("N1.nodes.test", "nexus-2.test", pin2)},
		"same server name":            {"nodes.test", "", other("n2.nodes.test", "nexus-1.test", pin2)},
		"no pin":                      {"nodes.test", "", pinned()},
		"empty pin":                   {"nodes.test", "", pinned("")},
		"second pin empty":            {"nodes.test", "", pinned(pin, "")},
		"three pins":                  {"nodes.test", "", pinned(pin, pin2, pin3)},
		"uppercase pin":               {"nodes.test", "", pinned(strings.ToUpper(pin2))},
		"short pin":                   {"nodes.test", "", pinned(pin[:62])},
		"long pin":                    {"nodes.test", "", pinned(pin + "00")},
		"pin that isn't hex":          {"nodes.test", "", pinned(strings.Repeat("g", 64))},
		"pin with a space":            {"nodes.test", "", pinned(" " + pin[1:])},
		"same pin twice":              {"nodes.test", "", pinned(pin, pin)},
		"same pin for two nodes":      {"nodes.test", "", other("n2.nodes.test", "nexus-2.test", pin2, pin)},
		"another node without a pin":  {"nodes.test", "", other("n2.nodes.test", "nexus-2.test")},
	} {
		if _, err := NewNodeDirectory(caPEM, c.namespace, c.suffix, c.nodes); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := NewNodeDirectory(caPEM, "nodes.test", "", other("n2.nodes.test", "nexus-2.test", pin2, pin3)); err != nil {
		t.Errorf("two nodes, one with two pins: %v", err)
	}
	d, err := NewNodeDirectory(caPEM, "nodes.test", "agents.test", []EnrollmentNode{node})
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
