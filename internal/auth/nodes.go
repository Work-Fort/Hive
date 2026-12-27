// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// NodeEnrollmentPath is the prefix of the routes that only a node's own
// enrollment certificate opens.
const NodeEnrollmentPath = "/v1/node-enrollment/"

var oidSubjectAltName = asn1.ObjectIdentifier{2, 5, 29, 17}

// EnrollmentNode is one node that may hold agents' credentials.
type EnrollmentNode struct {
	ID string
	// ClientSAN is the only name in the node's enrollment certificate. It is
	// in the reserved namespace.
	ClientSAN string
	// ServerSAN is a name in the server certificate of this node's Nexus that
	// no other node's has.
	ServerSAN string
	// ClientSPKIPins are the keys that the node's enrollment certificate may
	// have, as SPKIPin returns them: one, or two while the key is replaced. The
	// CA alone doesn't bind a name to a key: step-ca's rekey gives a holder of
	// the certificate another one for any key.
	ClientSPKIPins []string
}

// maxSPKIPins allows the old and the new key during a rotation.
const maxSPKIPins = 2

// SPKIPin returns the lowercase hex SHA-256 digest of the certificate's DER
// SubjectPublicKeyInfo. It stays the same when a certificate is renewed with
// its key.
func SPKIPin(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:])
}

func validSPKIPin(pin string) bool {
	b, err := hex.DecodeString(pin)
	return err == nil && len(b) == sha256.Size && pin == strings.ToLower(pin)
}

// pinned reports whether the node may use the certificate's key.
func (n EnrollmentNode) pinned(cert *x509.Certificate) bool {
	got, ok := []byte(SPKIPin(cert)), 0
	for _, pin := range n.ClientSPKIPins {
		ok |= subtle.ConstantTimeCompare(got, []byte(pin))
	}
	return ok == 1
}

// NodeDirectory maps certificates to nodes. It is configuration on purpose: no
// API call can add a node.
type NodeDirectory struct {
	roots       *x509.CertPool
	namespace   string
	agentSuffix string
	nodes       map[string]EnrollmentNode
	now         func() time.Time
}

// NewNodeDirectory trusts the CA certificates in caPEM for the enrollment
// certificates of nodes. Every name below the DNS name namespace is reserved
// for them. agentSuffix is the SAN suffix of agent certificates, if any.
func NewNodeDirectory(caPEM []byte, namespace, agentSuffix string, nodes []EnrollmentNode) (*NodeDirectory, error) {
	d := &NodeDirectory{roots: x509.NewCertPool(), namespace: dnsName(namespace), agentSuffix: dnsName(agentSuffix), nodes: map[string]EnrollmentNode{}, now: time.Now}
	if !d.roots.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("no CA certificate for node enrollment")
	}
	if d.namespace == "" || len(nodes) == 0 {
		return nil, errors.New("node enrollment needs a namespace and at least one node")
	}
	if d.agentSuffix != "" && (d.agentSuffix == d.namespace || strings.HasSuffix(d.agentSuffix, "."+d.namespace)) {
		return nil, errors.New("the node enrollment namespace must not contain the agents' names")
	}
	names, pins := map[string]bool{}, map[string]bool{}
	for _, n := range nodes {
		n.ClientSAN, n.ServerSAN = dnsName(n.ClientSAN), dnsName(n.ServerSAN)
		if n.ID == "" || n.ServerSAN == "" || !d.inNamespace(n.ClientSAN) || n.ClientSAN == d.namespace {
			return nil, fmt.Errorf("node %q needs a client name below the node enrollment namespace and a server name", n.ID)
		}
		if _, dup := d.nodes[n.ID]; dup || names["c:"+n.ClientSAN] || names["s:"+n.ServerSAN] {
			return nil, fmt.Errorf("node %q shares its ID or a name with another node", n.ID)
		}
		if len(n.ClientSPKIPins) == 0 || len(n.ClientSPKIPins) > maxSPKIPins {
			return nil, fmt.Errorf("node %q needs 1 to %d SPKI pins, not %d", n.ID, maxSPKIPins, len(n.ClientSPKIPins))
		}
		n.ClientSPKIPins = slices.Clone(n.ClientSPKIPins)
		for _, pin := range n.ClientSPKIPins {
			if !validSPKIPin(pin) {
				return nil, fmt.Errorf("node %q: an SPKI pin must be a SHA-256 digest of 64 lowercase hex characters", n.ID)
			}
			if pins[pin] {
				return nil, fmt.Errorf("node %q repeats an SPKI pin, its own or another node's", n.ID)
			}
			pins[pin] = true
		}
		names["c:"+n.ClientSAN], names["s:"+n.ServerSAN] = true, true
		d.nodes[n.ID] = n
	}
	return d, nil
}

func dnsName(s string) string { return strings.ToLower(strings.Trim(strings.TrimSpace(s), ".")) }

func (d *NodeDirectory) inNamespace(name string) bool {
	name = dnsName(name)
	return name == d.namespace || strings.HasSuffix(name, "."+d.namespace)
}

// Has reports whether the node is configured.
func (d *NodeDirectory) Has(nodeID string) bool {
	if d == nil {
		return false
	}
	_, ok := d.nodes[nodeID]
	return ok
}

// Reserved reports whether an agent with this ID would get a name that belongs
// to node certificates.
func (d *NodeDirectory) Reserved(agentID string) bool {
	return d != nil && (d.inNamespace(agentID) || d.inNamespace(d.AgentDNSName(agentID)))
}

// AgentDNSName is the only DNS name in the certificate of an agent.
func (d *NodeDirectory) AgentDNSName(agentID string) string {
	if d.agentSuffix == "" {
		return agentID
	}
	return agentID + "." + d.agentSuffix
}

// IsNodeCertificate reports whether cert has a reserved name. Such a
// certificate authenticates nobody outside NodeEnrollmentPath.
func (d *NodeDirectory) IsNodeCertificate(cert *x509.Certificate) bool {
	return d != nil && (d.inNamespace(cert.Subject.CommonName) || slices.ContainsFunc(cert.DNSNames, d.inNamespace))
}

// ClientNode returns the node whose enrollment certificate the peer
// presented. A certificate with further names or uses, such as one that nodes
// share, or with a key that isn't pinned for the node is refused.
func (d *NodeDirectory) ClientNode(state *tls.ConnectionState) (string, error) {
	if d == nil || state == nil || len(state.VerifiedChains) == 0 || len(state.PeerCertificates) == 0 {
		return "", errors.New("node enrollment certificate required")
	}
	leaf, intermediates := state.PeerCertificates[0], x509.NewCertPool()
	for _, c := range state.PeerCertificates[1:] {
		intermediates.AddCert(c)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots: d.roots, Intermediates: intermediates, CurrentTime: d.now(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		return "", errors.New("not issued for node enrollment")
	}
	if leaf.IsCA || len(leaf.UnknownExtKeyUsage) > 0 || !slices.Equal(leaf.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
		return "", errors.New("the certificate has other uses than client authentication")
	}
	if len(leaf.DNSNames) != 1 || !OnlyDNSNames(leaf.Extensions, 1) {
		return "", errors.New("the certificate must name exactly one node")
	}
	for id, n := range d.nodes {
		if n.ClientSAN != dnsName(leaf.DNSNames[0]) {
			continue
		}
		if !n.pinned(leaf) {
			return "", fmt.Errorf("the certificate of node %q has a key that isn't pinned", id)
		}
		return id, nil
	}
	return "", errors.New("the certificate names no configured node")
}

// VerifyServer returns a check that the server of a connection is nodeID, for
// tls.Config.VerifyConnection. It adds to the ordinary verification.
func (d *NodeDirectory) VerifyServer(nodeID string) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		if !d.Has(nodeID) || len(state.VerifiedChains) == 0 || len(state.PeerCertificates) == 0 {
			return errors.New("the peer is not the designated node")
		}
		found := false
		for _, name := range state.PeerCertificates[0].DNSNames {
			for id, n := range d.nodes {
				if n.ServerSAN != dnsName(name) {
					continue
				}
				if id != nodeID {
					return errors.New("the peer's certificate names another node")
				}
				found = true
			}
		}
		if !found {
			return errors.New("the peer is not the designated node")
		}
		return nil
	}
}

// OnlyDNSNames reports whether the subject alternative names among exts are
// exactly n DNS names. Go drops name types that it doesn't know, so parsed
// certificates and requests don't show them.
func OnlyDNSNames(exts []pkix.Extension, n int) bool {
	count := 0
	for _, ext := range exts {
		if !ext.Id.Equal(oidSubjectAltName) {
			continue
		}
		var names []asn1.RawValue
		if rest, err := asn1.Unmarshal(ext.Value, &names); err != nil || len(rest) > 0 {
			return false
		}
		for _, v := range names {
			if v.Class != asn1.ClassContextSpecific || v.Tag != 2 {
				return false
			}
			count++
		}
	}
	return count == n
}

type nodeContextKey struct{}

// ContextWithNode returns ctx for a request that nodeID's enrollment
// certificate authenticated.
func ContextWithNode(ctx context.Context, nodeID string) context.Context {
	return context.WithValue(ctx, nodeContextKey{}, nodeID)
}

// NodeFromContext returns the authenticated node, "" for none.
func NodeFromContext(ctx context.Context) string {
	id, _ := ctx.Value(nodeContextKey{}).(string)
	return id
}
