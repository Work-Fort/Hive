// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nexusv1 "github.com/Work-Fort/Proto/gen/go/workfort/nexus/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/policy"
)

// testCA signs certificates.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t testing.TB, name string) *testCA {
	t.Helper()
	return issueTestCA(t, name, nil)
}

// issueTestCA returns an intermediate CA of parent, or a root without one.
func issueTestCA(t testing.TB, name string, parent *testCA) *testCA {
	t.Helper()
	key := testKey(t)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(1000 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	if parent == nil {
		parent = &testCA{cert: tpl, key: key}
	}
	der := parent.sign(t, tpl, &key.PublicKey)
	cert, err := x509.ParseCertificate(der)
	must(t, err)
	return &testCA{cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca *testCA) sign(t testing.TB, tpl *x509.Certificate, pub any) []byte {
	t.Helper()
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.cert, pub, ca.key)
	must(t, err)
	return der
}

// leaf returns a client certificate, for further uses with usages.
func (ca *testCA) leaf(t testing.TB, cn string, dns []string, usages ...x509.ExtKeyUsage) tls.Certificate {
	t.Helper()
	return ca.leafFor(t, testKey(t), cn, dns, usages...)
}

func testKey(t testing.TB) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	return key
}

// leafFor is leaf for a key that exists.
func (ca *testCA) leafFor(t testing.TB, key *ecdsa.PrivateKey, cn string, dns []string, usages ...x509.ExtKeyUsage) tls.Certificate {
	t.Helper()
	if usages == nil {
		usages = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der := ca.sign(t, &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn}, DNSNames: dns, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: usages, KeyUsage: x509.KeyUsageDigitalSignature, IPAddresses: []net.IP{}}, &key.PublicKey)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func testCSR(t testing.TB, cn string, change func(*x509.CertificateRequest)) (csrPEM, fingerprint string) {
	t.Helper()
	return csrFor(t, testKey(t), cn, change)
}

func csrFor(t testing.TB, key *ecdsa.PrivateKey, cn string, change func(*x509.CertificateRequest)) (csrPEM, fingerprint string) {
	t.Helper()
	tpl := &x509.CertificateRequest{Subject: pkix.Name{CommonName: cn}, DNSNames: []string{cn}}
	if change != nil {
		change(tpl)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, tpl, key)
	must(t, err)
	sum := sha256.Sum256(der)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), hex.EncodeToString(sum[:])
}

// fakeCA is a domain.CSRIssuer with a real CA key.
type fakeCA struct {
	t  testing.TB
	ca *testCA
	e  *enrollEnv

	mu      sync.Mutex
	signed  map[string]*domain.IssuedCertificate // by operation
	signErr error
	// lose signs and then loses the answer.
	lose       bool
	names      []string // other names than asked for
	revokeErr  error
	revoked    []string
	duringSign func()
}

func (c *fakeCA) Check(context.Context) error { return nil }

func (c *fakeCA) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.signed)
}

func (c *fakeCA) SignCSR(_ context.Context, r domain.CSRSigning) (*domain.IssuedCertificate, error) {
	if c.duringSign != nil {
		c.duringSign()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.signErr != nil {
		return nil, c.signErr
	}
	block, _ := pem.Decode([]byte(r.CSRPEM))
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	must(c.t, err)
	names := r.DNSNames
	if c.names != nil {
		names = c.names
	}
	// The first serial is that of the vectors.
	der := c.ca.sign(c.t, &x509.Certificate{SerialNumber: big.NewInt(int64(0x0a1b + len(c.signed))), Subject: pkix.Name{CommonName: r.CommonName}, DNSNames: names, NotBefore: c.e.now().Add(-time.Minute), NotAfter: r.NotAfter}, csr.PublicKey)
	out := &domain.IssuedCertificate{CertificatePEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), CAPEM: string(c.ca.pem)}
	c.signed[r.OperationID] = out
	if c.lose {
		return nil, errors.New("connection reset")
	}
	return out, nil
}

func (c *fakeCA) RevokeSerial(_ context.Context, serial string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revokeErr != nil {
		return c.revokeErr
	}
	c.revoked = append(c.revoked, serial)
	return nil
}

// lookupCA can also look up an operation.
type lookupCA struct{ *fakeCA }

func (c lookupCA) LookupOperation(_ context.Context, op string) (*domain.IssuedCertificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cert := c.signed[op]; cert != nil {
		return cert, nil
	}
	return nil, errors.New("no such operation")
}

// fakeNode is the credential API of a verified node.
type fakeNode struct {
	mu       sync.Mutex
	off      bool
	shared   bool
	refuse   bool
	status   nexusv1.DriveCredentialStatus // 0: none
	tokens   []string
	requests []*nexusv1.EnrollDriveCredentialRequest
	retired  int
}

func (n *fakeNode) set(change func(*fakeNode)) {
	n.mu.Lock()
	defer n.mu.Unlock()
	change(n)
}

func (n *fakeNode) token() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.tokens) == 0 {
		return ""
	}
	return n.tokens[len(n.tokens)-1]
}

func (n *fakeNode) lock() (func(), error) {
	n.mu.Lock()
	if n.off {
		n.mu.Unlock()
		return func() {}, errors.New("no route to host")
	}
	return n.mu.Unlock, nil
}

func (n *fakeNode) CSRIssuer(context.Context) (*nexusv1.CsrIssuerCapability, error) {
	unlock, err := n.lock()
	defer unlock()
	if n.shared {
		return &nexusv1.CsrIssuerCapability{UnavailableReason: "shared_certificate"}, err
	}
	return &nexusv1.CsrIssuerCapability{Available: true, NodeId: "node-1"}, err
}

func (n *fakeNode) EnrollDriveCredential(_ context.Context, req *nexusv1.EnrollDriveCredentialRequest) (*nexusv1.DriveCredential, error) {
	unlock, err := n.lock()
	defer unlock()
	if err != nil {
		return nil, err
	}
	if n.refuse {
		return nil, &nexus.APIError{Status: 403}
	}
	n.tokens, n.requests, n.status = append(n.tokens, req.GetEnrollmentToken()), append(n.requests, req), nexusv1.DriveCredentialStatus_DRIVE_CREDENTIAL_STATUS_PENDING
	return &nexusv1.DriveCredential{Status: n.status}, nil
}

func (n *fakeNode) DriveCredentialStatus(context.Context, string, string) (*nexusv1.DriveCredential, error) {
	unlock, err := n.lock()
	defer unlock()
	if err != nil || n.status == 0 {
		return nil, err
	}
	return &nexusv1.DriveCredential{Status: n.status}, nil
}

func (n *fakeNode) RetireDriveCredential(context.Context, *nexusv1.RetireDriveCredentialRequest) (*nexusv1.DriveCredential, error) {
	unlock, err := n.lock()
	defer unlock()
	if err == nil {
		n.retired++
	}
	return nil, err
}

// enrollEnv is a provEnv whose Hive enrolls agents on node-1.
type enrollEnv struct {
	*provEnv
	ca    *fakeCA
	node  *fakeNode
	svc   *EnrollmentService
	clock time.Time
	mu    sync.Mutex
}

func (e *enrollEnv) now() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.clock
}

func (e *enrollEnv) pass(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clock = e.clock.Add(d)
}

const testNamespace = "nodes.enroll.test"

// node2Key is the enrollment key of node-2 in every test.
var node2Key = sync.OnceValue(func() *ecdsa.PrivateKey {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return key
})

// pinOf is the pin of the key.
func pinOf(t testing.TB, key *ecdsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	must(t, err)
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// testNodes has node-1 with the keys, and node-2 with the key of node2Key. Give
// no key where no node connects.
func testNodes(t testing.TB, ca *testCA, suffix string, keys ...*ecdsa.PrivateKey) *hiveauth.NodeDirectory {
	t.Helper()
	if len(keys) == 0 {
		keys = []*ecdsa.PrivateKey{testKey(t)}
	}
	var pins []string
	for _, k := range keys {
		pins = append(pins, pinOf(t, k))
	}
	d, err := hiveauth.NewNodeDirectory(ca.pem, testNamespace, suffix, []hiveauth.EnrollmentNode{
		{ID: "node-1", ClientSAN: "node-1." + testNamespace, ServerSAN: "nexus-1.test", ClientSPKIPins: pins},
		{ID: "node-2", ClientSAN: "node-2." + testNamespace, ServerSAN: "nexus-2.test", ClientSPKIPins: []string{pinOf(t, node2Key())}},
	})
	must(t, err)
	return d
}

func newEnrollEnv(t *testing.T, store domain.Store, lookup bool, change ...func(*EnrollmentOptions)) *enrollEnv {
	t.Helper()
	e := &enrollEnv{node: &fakeNode{}, clock: time.Now().Truncate(time.Second)}
	e.ca = &fakeCA{t: t, ca: newTestCA(t, "agents"), e: e, signed: map[string]*domain.IssuedCertificate{}}
	opts := EnrollmentOptions{
		Issuer: e.ca, Nodes: testNodes(t, newTestCA(t, "nodes"), ""), Now: e.now,
		Node: func(_, nodeID string) (NodeCredentials, error) {
			if nodeID != "node-1" {
				return nil, errors.New("another node")
			}
			return e.node, nil
		},
	}
	if lookup {
		opts.Issuer = lookupCA{e.ca}
	}
	for _, c := range change {
		c(&opts)
	}
	e.svc = NewEnrollmentService(store, opts)
	e.provEnv = newProvEnv(t, store, func(c *ServerConfig) { c.Enrollment = e.svc })
	return e
}

// ready creates agt-1 with a secrets drive on node-1.
func (e *enrollEnv) ready() {
	e.t.Helper()
	e.agent("k-agent", "agt-1", nil)
	e.ok("agents/agt-1/runtime", runtimeBody("k-rt", obj{}, "secrets"))
	e.ids["drv-sec"] = e.drive()
}

func (e *enrollEnv) drive() string {
	e.t.Helper()
	w, err := e.store.GetAgentWakeSpec(context.Background(), "agt-1")
	must(e.t, err)
	return w.SecretsDrive
}

func (e *enrollEnv) enrollBody(key string) obj {
	return obj{"idempotency_key": key, "agent_id": "agt-1", "secrets_drive_id": e.drive()}
}

// enroll returns the enrollment of the answer, and remembers it as enr-1.
func (e *enrollEnv) enroll(key string) map[string]any {
	e.t.Helper()
	out := e.ok("agents/agt-1/enrollment", e.enrollBody(key))["enrollment"].(map[string]any)
	e.ids["enr-1"] = out["enrollment_id"].(string)
	return out
}

func (e *enrollEnv) state() map[string]any {
	e.t.Helper()
	return e.ok("enrollments/"+e.ids["enr-1"]+"/status", obj{"enrollment_id": "enr-1"})["enrollment"].(map[string]any)
}

func (e *enrollEnv) wantState(status string, blocked bool) map[string]any {
	e.t.Helper()
	got := e.state()
	if got["status"] != "AGENT_ENROLLMENT_STATUS_"+status || (got["reactivation_blocked"] == true) != blocked {
		e.t.Fatalf("enrollment = %v, want %s, blocked %v", got, status, blocked)
	}
	return got
}

func (e *enrollEnv) signBody(csr, fp, token string) obj {
	b := obj{"enrollment_id": "enr-1", "node_id": "node-1", "agent_id": "agt-1", "drive_id": "drv-sec", "csr_pem": csr, "csr_fingerprint": fp}
	if token != "" {
		b["enrollment_token"] = token
	}
	return b
}

func (e *enrollEnv) asNode(node, action string, body obj) (int, map[string]any) {
	e.t.Helper()
	return e.call("node:"+node, http.MethodPost, "/v1/node-enrollment/"+action, body)
}

// wantDenied fails unless node-1's request is denied.
func (e *enrollEnv) wantDenied(what, action string, body obj) {
	e.t.Helper()
	if status, out := e.asNode("node-1", action, body); status != 403 || out["code"] != "PROVISIONING_ERROR_CODE_DELEGATION_DENIED" {
		e.t.Fatalf("%s: HTTP %d %v, want denied", what, status, out)
	}
}

// enrolled enrolls agt-1 and returns the answer to its signing request.
func (e *enrollEnv) enrolled() map[string]any {
	e.t.Helper()
	e.ready()
	e.enroll("k-enr")
	csr, fp := testCSR(e.t, "agt-1", nil)
	status, out := e.asNode("node-1", "sign", e.signBody(csr, fp, e.node.token()))
	if status != 200 || out["status"] != "AGENT_ENROLLMENT_STATUS_ENROLLED" {
		e.t.Fatalf("sign: HTTP %d %v", status, out)
	}
	return out["certificate"].(map[string]any)
}

func (e *enrollEnv) renewBody(serial any) obj {
	csr, fp := testCSR(e.t, "agt-1", nil)
	b := e.signBody(csr, fp, "")
	b["current_cert_serial"] = serial
	return b
}

func (e *enrollEnv) wantWake(ok bool) {
	e.t.Helper()
	if err := e.store.MarkAgentUsed(context.Background(), "agt-1"); (err == nil) != ok {
		e.t.Fatalf("wake: %v, want allowed %v", err, ok)
	}
}

func (e *enrollEnv) sessionsClosed() {
	e.t.Helper()
	must(e.t, e.store.ConfirmSessionsClosed(context.Background(), e.ids["enr-1"], e.now()))
}

// replaceAll replaces the strings of ids in v.
func replaceAll(v any, ids map[string]string) any {
	switch v := v.(type) {
	case string:
		if to, ok := ids[v]; ok {
			return to
		}
	case map[string]any:
		for k := range v {
			v[k] = replaceAll(v[k], ids)
		}
	case []any:
		for i := range v {
			v[i] = replaceAll(v[i], ids)
		}
	}
	return v
}

// TestEnrollmentVectors runs the enroll-* vectors of Proto's
// contract-tests/project_provisioning.json, with real signing requests in
// place of the examples. Calls to Nexus's routes are Nexus's to pass; what
// Hive does for them is in the hooks.
func TestEnrollmentVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/project_provisioning.json")
	must(t, err)
	var file struct {
		Vectors []struct {
			ID    string
			Steps []struct {
				Kind, Caller, Route string
				Request             map[string]any
				Expect              struct {
					HTTPStatus int            `json:"http_status"`
					Response   map[string]any `json:"response"`
				}
			}
		}
	}
	must(t, json.Unmarshal(raw, &file))

	// crash records a signing that the CA did, but not its answer.
	crash := func(e *enrollEnv) {
		ctx := context.Background()
		_, sg, dispatch, err := e.store.BeginSigning(ctx, domain.SigningClaim{
			OperationID: "ca-op-1", EnrollmentID: e.ids["enr-1"], NodeID: "node-1", AgentID: "agt-1", DriveID: e.ids["drv-sec"],
			CSRFingerprint: e.ids[strings.Repeat("a", 64)], TokenHash: hashToken(e.node.token()), Now: e.now(), MaxNotAfter: e.now().Add(24 * time.Hour),
		})
		must(e.t, err)
		if !dispatch {
			e.t.Fatal("nothing to sign")
		}
		_, err = e.ca.SignCSR(ctx, domain.CSRSigning{OperationID: sg.OperationID, CSRPEM: e.ids[exampleCSR], CommonName: "agt-1", DNSNames: []string{"agt-1"}, NotAfter: sg.MaxNotAfter})
		must(e.t, err)
	}
	pending := func(e *enrollEnv) { e.ready(); e.enroll("k-enr") }
	revoke := func(e *enrollEnv) {
		e.ok("enrollments/"+e.ids["enr-1"]+"/revoke", obj{"idempotency_key": "k-rev", "enrollment_id": "enr-1"})
	}
	type hooks struct {
		lookup bool
		given  func(*enrollEnv)
		events []func(*enrollEnv)
		after  func(*enrollEnv)
	}
	nothingSigned := func(e *enrollEnv) {
		if e.ca.count() != 0 {
			e.t.Error("the CA signed")
		}
	}
	cases := map[string]hooks{
		"enroll-crash-after-issue-recovered": {lookup: true, given: pending, events: []func(*enrollEnv){crash}, after: func(e *enrollEnv) {
			if e.ca.count() != 1 {
				e.t.Errorf("%d certificates, want 1", e.ca.count())
			}
		}},
		"enroll-crash-after-issue-unknown": {given: pending, events: []func(*enrollEnv){crash}, after: func(e *enrollEnv) {
			if e.ca.count() != 1 {
				e.t.Errorf("%d certificates, want 1", e.ca.count())
			}
			e.refused(409, "RESOURCE_IN_USE", "agents/agt-1/enrollment", e.enrollBody("k-again"))
			e.pass(25 * time.Hour)
			e.enroll("k-later")
		}},
		"enroll-node-mismatch-redeem": {given: pending, after: func(e *enrollEnv) {
			nothingSigned(e)
			csr, fp := testCSR(e.t, "agt-1", nil)
			if status, out := e.asNode("node-1", "sign", e.signBody(csr, fp, e.node.token())); status != 200 {
				e.t.Errorf("the token was used up: %d %v", status, out)
			}
		}},
		// Hive's half is TestVerifiedNode: it sends node-2 nothing.
		"enroll-node-mismatch-receive": {},
		"enroll-shared-certificate-unavailable": {given: func(e *enrollEnv) {
			must(e.t, e.store.CreateRole(context.Background(), &domain.Role{ID: "role-lead", Name: "lead"}))
			e.node.set(func(n *fakeNode) { n.shared = true })
		}, after: func(e *enrollEnv) {
			e.ready()
			e.refused(503, "UNAVAILABLE", "agents/agt-1/enrollment", e.enrollBody("k-enr"))
		}},
		"enroll-cancel-revokes-first": {given: func(e *enrollEnv) {
			e.ids[strings.Repeat("b", 64)] = e.enrolled()["cert_sha256"].(string)
			e.ca.revokeErr = errors.New("the CA is off")
			e.node.set(func(n *fakeNode) { n.off = true })
		}, events: []func(*enrollEnv){func(e *enrollEnv) {
			e.wantWake(false)
			if len(e.nexus.removed()) != 0 {
				e.t.Error("the drive is gone already")
			}
		}, func(e *enrollEnv) {
			if e.ca.count() != 1 {
				e.t.Error("the fenced agent got a certificate")
			}
			e.ca.revokeErr = nil
			e.svc.work(context.Background())
			e.sessionsClosed()
		}}, after: func(e *enrollEnv) {
			if !slices.Equal(e.ca.revoked, []string{"0a1b"}) || len(e.nexus.removed()) != 1 {
				e.t.Errorf("revoked %v, removed %v", e.ca.revoked, e.nexus.removed())
			}
		}},
		"enroll-old-host-denied": {given: func(e *enrollEnv) { e.enrolled() }, events: []func(*enrollEnv){func(e *enrollEnv) {
			old := e.ids["enr-1"]
			revoke(e)
			e.sessionsClosed()
			e.wantState("REVOKED", false)
			// node-2 isn't a node of this fake, so the new enrollment is on
			// another drive of node-1; the old one stays bound to the old drive.
			w, err := e.store.GetAgentWakeSpec(context.Background(), "agt-1")
			must(e.t, err)
			w.SecretsDrive = "drv-new"
			must(e.t, e.store.PutAgentWakeSpec(context.Background(), w))
			e.enroll("k-new")
			e.ids["enr-1"] = old
		}, func(e *enrollEnv) {
			block, _ := pem.Decode([]byte(slices.Collect(maps.Values(e.ca.signed))[0].CertificatePEM))
			cert, err := x509.ParseCertificate(block.Bytes)
			must(e.t, err)
			if e.svc.CheckCertificate(context.Background(), cert) == nil {
				e.t.Error("Hive accepts the old certificate")
			}
		}}},
		"enroll-expired-certificate-old-session": {given: func(e *enrollEnv) {
			e.ids[strings.Repeat("b", 64)] = e.enrolled()["cert_sha256"].(string)
		}, events: []func(*enrollEnv){func(e *enrollEnv) {
			e.ca.revokeErr = errors.New("the CA is off")
			revoke(e)
			e.pass(25 * time.Hour)
		}, func(e *enrollEnv) {
			e.wantWake(false)
			e.refused(409, "RESOURCE_IN_USE", "agents/agt-1/enrollment", e.enrollBody("k-new"))
			e.sessionsClosed()
		}}, after: func(e *enrollEnv) {
			e.wantWake(true)
			e.enroll("k-new")
		}},
		"enroll-empty-token": {given: pending, after: nothingSigned},
	}
	seen := 0
	for _, v := range file.Vectors {
		if !strings.HasPrefix(v.ID, "enroll") {
			continue
		}
		h, ok := cases[v.ID]
		if !ok {
			t.Errorf("vector %s is not covered", v.ID)
			continue
		}
		seen++
		steps, err := json.Marshal(v.Steps)
		must(t, err)
		t.Run(v.ID, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				own := v
				own.Steps = nil
				must(t, json.Unmarshal(steps, &own.Steps))
				e := newEnrollEnv(t, store, h.lookup)
				for _, fp := range []string{"a", "c"} {
					csr, real := testCSR(t, "agt-1", nil)
					e.ids[strings.Repeat(fp, 64)] = real
					if fp == "a" {
						e.ids[exampleCSR] = csr
					} else {
						e.ids["renewal"] = csr
					}
				}
				if h.given != nil {
					h.given(e)
				}
				events := 0
				for i, s := range own.Steps {
					if s.Kind == "event" {
						if events < len(h.events) {
							h.events[events](e)
						}
						events++
						continue
					}
					method, path, _ := strings.Cut(s.Route, " ")
					if strings.HasPrefix(path, "/v1/drives/") {
						continue
					}
					if strings.HasSuffix(path, "/renew") {
						s.Request["csr_pem"] = "renewal"
					}
					if s.Request["enrollment_token"] != nil {
						s.Request["enrollment_token"] = e.node.token()
					}
					caller := strings.Fields(s.Caller)[0]
					if strings.HasPrefix(caller, "node-") {
						caller = "node:" + caller
					}
					status, got := e.call(caller, method, path, replaceAll(s.Request, e.ids))
					if status != s.Expect.HTTPStatus {
						t.Fatalf("step %d: HTTP %d %v, want %d", i, status, got, s.Expect.HTTPStatus)
					}
					want := replaceAll(s.Expect.Response, e.ids).(map[string]any)
					if cert, ok := want["certificate"].(map[string]any); ok {
						// The examples stand for what the CA made.
						c := got["certificate"].(map[string]any)
						sum := sha256.Sum256(mustDER(t, c["certificate_pem"].(string)))
						if c["cert_sha256"] != hex.EncodeToString(sum[:]) || c["ca_pem"] != string(e.ca.ca.pem) {
							t.Errorf("certificate = %v", c)
						}
						want["certificate"] = map[string]any{"cert_serial": cert["cert_serial"], "issuer_operation_id": cert["issuer_operation_id"]}
					} else if got["certificate"] != nil {
						t.Errorf("step %d: got a certificate: %v", i, got)
					}
					if strings.HasSuffix(path, "/preview") {
						agent := got["agents"].([]any)[0].(map[string]any)
						if agent["ready"] == true || !strings.Contains(fmt.Sprint(agent["blocked_reasons"]), "enrollment_unavailable") {
							t.Errorf("planned agent = %v", agent)
						}
						delete(want, "agents")
					}
					if d := contains(want, got, ""); d != "" {
						t.Fatalf("step %d: %s in %v", i, d, got)
					}
				}
				if events != len(h.events) && h.events != nil {
					t.Errorf("%d events, want %d", events, len(h.events))
				}
				if h.after != nil {
					h.after(e)
				}
			})
		})
	}
	if seen != len(cases) {
		t.Errorf("ran %d vectors, want %d", seen, len(cases))
	}
}

const exampleCSR = "-----BEGIN CERTIFICATE REQUEST-----\nexample\n-----END CERTIFICATE REQUEST-----\n"

func mustDER(t testing.TB, s string) []byte {
	t.Helper()
	block, _ := pem.Decode([]byte(s))
	if block == nil {
		t.Fatalf("no PEM in %q", s)
	}
	return block.Bytes
}

func TestEnrollment_TokenAndReplay(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newEnrollEnv(t, store, false)
		e.ready()
		wrong := e.enrollBody("k-x")
		wrong["secrets_drive_id"] = "drv-other"
		e.refused(400, "INVALID_CONTEXT", "agents/agt-1/enrollment", wrong)
		first := e.enroll("k-enr")
		req := e.node.requests[0]
		if first["status"] != "AGENT_ENROLLMENT_STATUS_PENDING" || first["node_id"] != "node-1" || strings.Contains(fmt.Sprint(first), e.node.token()) {
			t.Fatalf("enrollment = %v", first)
		}
		if req.GetNodeId() != "node-1" || req.GetPrincipalId() != "agt-1" || req.GetSubjectCommonName() != "agt-1" || !slices.Equal(req.GetDnsSans(), []string{"agt-1"}) {
			t.Errorf("request to the node = %v", req)
		}
		rec, err := store.GetAgentEnrollment(context.Background(), e.ids["enr-1"])
		must(t, err)
		if rec.TokenHash == "" || rec.TokenHash == e.node.token() {
			t.Error("the token is stored in plaintext")
		}
		// The node works on it: no second token. A lost one is replaced.
		if again := e.enroll("k-enr"); again["enrollment_id"] != first["enrollment_id"] || len(e.node.tokens) != 1 {
			t.Errorf("replay = %v with %d tokens", again, len(e.node.tokens))
		}
		e.node.set(func(n *fakeNode) { n.off = true })
		if out := e.enroll("k-enr"); out["status"] != "AGENT_ENROLLMENT_STATUS_PENDING" || out["detail"] == nil {
			t.Errorf("node off: %v", out)
		}
		old := e.node.token()
		e.node.set(func(n *fakeNode) { n.off, n.status = false, 0 })
		e.enroll("k-enr")
		csr, fp := testCSR(t, "agt-1", nil)
		if e.node.token() == old {
			t.Fatal("no new token")
		}
		e.wantDenied("replaced token", "sign", e.signBody(csr, fp, old))
		e.pass(enrollmentTokenTTL)
		e.wantDenied("expired token", "sign", e.signBody(csr, fp, e.node.token()))
		e.enroll("k-enr")

		// Exactly the enrollment's names.
		for name, change := range map[string]func(*x509.CertificateRequest){
			"other name": func(r *x509.CertificateRequest) { r.Subject.CommonName = "agt-2" },
			"further subject": func(r *x509.CertificateRequest) {
				r.Subject.Organization = []string{"x"}
			},
			"other SAN":   func(r *x509.CertificateRequest) { r.DNSNames = []string{"agt-2"} },
			"further SAN": func(r *x509.CertificateRequest) { r.DNSNames = append(r.DNSNames, "agt-2") },
			"URI SAN":     func(r *x509.CertificateRequest) { r.URIs = []*url.URL{{Scheme: "spiffe", Host: "x"}} },
			"IP SAN":      func(r *x509.CertificateRequest) { r.IPAddresses = []net.IP{net.IPv4(1, 2, 3, 4)} },
			"no SAN":      func(r *x509.CertificateRequest) { r.DNSNames = nil },
			"further extension": func(r *x509.CertificateRequest) {
				r.ExtraExtensions = []pkix.Extension{{Id: []int{2, 5, 29, 19}, Value: []byte{0x30, 3, 1, 1, 0xff}}}
			},
		} {
			bad, badFP := testCSR(t, "agt-1", change)
			if status, out := e.asNode("node-1", "sign", e.signBody(bad, badFP, e.node.token())); status != 400 {
				t.Errorf("%s: %d %v", name, status, out)
			}
		}
		if status, _ := e.asNode("node-1", "sign", e.signBody(csr, strings.Repeat("0", 64), e.node.token())); status != 400 {
			t.Errorf("wrong fingerprint: %d", status)
		}
		// The token still works, once.
		body := e.signBody(csr, fp, e.node.token())
		status, out := e.asNode("node-1", "sign", body)
		if status != 200 {
			t.Fatalf("sign: %d %v", status, out)
		}
		delete(body, "enrollment_token")
		if _, again := e.asNode("node-1", "sign", body); fmt.Sprint(again) != fmt.Sprint(out) || e.ca.count() != 1 {
			t.Errorf("same request = %v, want %v", again, out)
		}
		csr2, fp2 := testCSR(t, "agt-1", nil)
		e.wantDenied("used token", "sign", e.signBody(csr2, fp2, e.node.token()))
		if got := e.enroll("k-enr"); got["status"] != "AGENT_ENROLLMENT_STATUS_ENROLLED" || got["cert_serial"] != "0a1b" || got["revision"] != "2" {
			t.Errorf("enrollment = %v", got)
		}
		e.refused(409, "RESOURCE_IN_USE", "agents/agt-1/enrollment", e.enrollBody("k-second"))
	})
}

func TestEnrollment_Renewal(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		e := newEnrollEnv(t, store, false)
		first := e.enrolled()["cert_serial"]
		body := e.renewBody(first)
		_, out := e.asNode("node-1", "renew", body)
		next, _ := out["certificate"].(map[string]any)
		if next["cert_serial"] != "0a1c" {
			t.Fatalf("renewal = %v", out)
		}
		if _, again := e.asNode("node-1", "renew", body); fmt.Sprint(again) != fmt.Sprint(out) || e.ca.count() != 2 {
			t.Errorf("same renewal = %v", again)
		}
		e.wantDenied("old serial", "renew", e.renewBody(first))

		// A refusal of the CA leaves the current certificate, and can be repeated.
		e.ca.signErr = fmt.Errorf("%w: policy", domain.ErrIssuerRefused)
		body = e.renewBody("0a1c")
		if status, _ := e.asNode("node-1", "renew", body); status != 503 {
			t.Errorf("refused by the CA: %d", status)
		}
		e.wantState("ENROLLED", false)
		e.ca.signErr = nil
		if status, out := e.asNode("node-1", "renew", body); status != 200 {
			t.Fatalf("repeated renewal: %d %v", status, out)
		}

		// Assignment and switch are checked every time.
		w, err := store.GetAgentWakeSpec(ctx, "agt-1")
		must(t, err)
		moved := *w
		moved.NodeID = "node-2"
		must(t, store.PutAgentWakeSpec(ctx, &moved))
		e.wantDenied("moved agent", "renew", e.renewBody("0a1d"))
		must(t, store.PutAgentWakeSpec(ctx, w))
		sw := domain.AgentSwitch{Enabled: false, Step: domain.SwitchOff, ChangedAt: time.Now()}
		must(t, store.UpdateAgentSwitch(ctx, "agt-1", &sw))
		e.wantDenied("agent switched off", "renew", e.renewBody("0a1d"))
		sw.Enabled, sw.Step = true, domain.SwitchOn
		must(t, store.UpdateAgentSwitch(ctx, "agt-1", &sw))

		// A lost answer stops renewals until the certificate would have expired
		// or an operator settles it.
		e.ca.lose = true
		lost := e.renewBody("0a1d")
		for _, b := range []obj{lost, lost, e.renewBody("0a1d")} {
			status, out := e.asNode("node-1", "renew", b)
			if status != 200 || out["status"] != "AGENT_ENROLLMENT_STATUS_UNKNOWN_OUTCOME" || out["certificate"] != nil {
				t.Fatalf("lost answer: %d %v", status, out)
			}
		}
		e.ca.lose = false
		if e.ca.count() != 4 {
			t.Errorf("%d certificates, want 4", e.ca.count())
		}
		e.wantState("UNKNOWN_OUTCOME", false)
		_, err = store.ReconcileEnrollment(ctx, e.ids["enr-1"])
		must(t, err)
		if status, out := e.asNode("node-1", "renew", e.renewBody("0a1d")); status != 200 || out["certificate"] == nil {
			t.Errorf("after reconciling: %d %v", status, out)
		}

		// A certificate with other names is never handed out.
		e.ca.names = []string{"agt-1", "admin"}
		if _, out := e.asNode("node-1", "renew", e.renewBody("0a1f")); out["status"] != "AGENT_ENROLLMENT_STATUS_UNKNOWN_OUTCOME" {
			t.Errorf("wrong certificate: %v", out)
		}
	})
}

// A revocation that comes while the CA signs gets that certificate too.
func TestEnrollment_RevokedWhileSigning(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newEnrollEnv(t, store, false)
		first := e.enrolled()["cert_serial"]
		e.ca.duringSign = func() {
			if got := e.ok("enrollments/"+e.ids["enr-1"]+"/revoke", obj{"idempotency_key": "k-rev", "enrollment_id": "enr-1"}); !strings.Contains(fmt.Sprint(got), "REVOCATION_PENDING") {
				t.Errorf("revoke = %v", got)
			}
			if err := store.ConfirmSessionsClosed(context.Background(), e.ids["enr-1"], e.now()); err == nil {
				t.Error("closed while the CA still signs")
			}
		}
		e.wantDenied("fenced renewal", "renew", e.renewBody(first))
		e.svc.work(context.Background())
		if !slices.Equal(e.ca.revoked, []string{"0a1b", "0a1c"}) {
			t.Errorf("revoked %v", e.ca.revoked)
		}
		e.wantState("REVOCATION_PENDING", true)
		e.sessionsClosed()
		e.wantState("REVOKED", false)
	})
}

func TestEnrollment_ExpiryAndSessionGrace(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		e := newEnrollEnv(t, store, false, func(o *EnrollmentOptions) { o.SessionGrace = time.Hour })
		e.enrolled()
		e.ca.revokeErr = errors.New("off")
		// Deleting the agent fences too, and its ID stays blocked.
		must(t, store.DeleteAgent(ctx, "agt-1", domain.Actor{}))
		e.wantState("REVOCATION_PENDING", true)
		again := &domain.Agent{ID: "agt-1", Name: "agt-1", TeamID: "team-a"}
		if err := store.CreateAgent(ctx, again); !errors.Is(err, domain.ErrHasDependencies) {
			t.Errorf("the ID was reused: %v", err)
		}
		for _, step := range []struct {
			pass    time.Duration
			blocked bool
		}{{24*time.Hour + time.Minute, true}, {30 * time.Minute, true}, {45 * time.Minute, false}} {
			e.pass(step.pass)
			e.svc.work(ctx)
			if blocked, err := store.ReactivationBlocked(ctx, "agt-1"); err != nil || blocked != step.blocked {
				t.Fatalf("blocked = %v %v after %v", blocked, err, step.pass)
			}
		}
		must(t, store.CreateAgent(ctx, again))
	})
}

// The CA's revocation doesn't reach services, so it doesn't end the block early.
func TestEnrollment_RevokedAtCAStillBlocked(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newEnrollEnv(t, store, false, func(o *EnrollmentOptions) { o.SessionGrace = time.Hour })
		e.enrolled()
		e.ok("enrollments/"+e.ids["enr-1"]+"/revoke", obj{"idempotency_key": "k-rev", "enrollment_id": "enr-1"})
		if len(e.ca.revoked) != 1 {
			t.Fatalf("revoked %v", e.ca.revoked)
		}
		e.pass(23 * time.Hour)
		e.wantState("REVOCATION_PENDING", true)
		e.wantWake(false)
		e.pass(3 * time.Hour)
		e.svc.work(context.Background())
		e.wantState("REVOKED", false)
		e.wantWake(true)
	})
}

func TestEnrollment_OtherModes(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newProvEnv(t, store)
		e.agent("k-agent", "agt-1", nil)
		body := func(key string) obj { return obj{"idempotency_key": key, "agent_id": "agt-1"} }
		out := e.ok("agents/agt-1/enrollment", body("k"))["enrollment"].(map[string]any)
		if out["status"] != "AGENT_ENROLLMENT_STATUS_WAITING_FOR_USER" || out["mode"] != "ENROLLMENT_MODE_MANUAL" {
			t.Errorf("manual = %v", out)
		}
		id := out["enrollment_id"].(string)
		// Another team's service or person can't see it.
		b := obj{"enrollment_id": id, "context": execCtx("run-1")}
		b["context"].(map[string]any)["team_id"] = "team-b"
		e.policy.p = parsePolicy(t, `, {"team": "team-b", "principals": ["agent:service-flow"], "capabilities": ["provisioning:delegate"]}`)
		e.refused(403, "DELEGATION_DENIED", "enrollments/"+id+"/status", b)
		out = e.ok("enrollments/"+id+"/revoke", obj{"idempotency_key": "k-rev", "enrollment_id": id})["enrollment"].(map[string]any)
		if out["status"] != "AGENT_ENROLLMENT_STATUS_REVOKED" {
			t.Errorf("revoked = %v", out)
		}
	})
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		keys := memoryKeys{}
		svc := NewEnrollmentService(store, EnrollmentOptions{Local: keys})
		e := newProvEnv(t, store, func(c *ServerConfig) { c.Enrollment, c.LocalWorkers = svc, &domain.LocalMode{WorkerTeamID: "team-a"} })
		e.agent("k-agent", "agt-1", nil)
		body := obj{"idempotency_key": "k", "agent_id": "agt-1"}
		out := e.ok("agents/agt-1/enrollment", body)["enrollment"].(map[string]any)
		if out["status"] != "AGENT_ENROLLMENT_STATUS_ENROLLED" || out["mode"] != "ENROLLMENT_MODE_LOCAL_API_KEY" || out["node_id"] != nil || out["cert_serial"] != nil {
			t.Errorf("local = %v", out)
		}
		key := keys["agt-1"]
		validator := hiveauth.NewAPIKeyValidator(store)
		id, err := validator.Validate(context.Background(), key)
		if err != nil || id.CanonicalName() != "agt-1" || len(id.Scopes) == 0 || strings.Contains(fmt.Sprint(out), key) {
			t.Fatalf("key of %v: %v", id, err)
		}
		for _, s := range id.Scopes {
			if !policy.IsKnownCapability(s) || refusePrivilegedScopes([]string{s}) != nil {
				t.Errorf("scope %s", s)
			}
		}
		e.ok("agents/agt-1/enrollment", body)
		if keys["agt-1"] != key {
			t.Error("a replay replaced the key")
		}
		if got := e.ok("agents/agt-1/conditional-delete", e.cleanAgent("k-clean", "agt-1", "k-agent")); got["state"] != "PROVISIONING_STEP_STATE_SUCCEEDED" {
			t.Errorf("cleanup = %v", got)
		}
		if _, err := validator.Validate(context.Background(), key); err == nil || len(keys) != 0 {
			t.Errorf("the key still works: %v, left %d", err, len(keys))
		}
	})
}

type memoryKeys map[string]string

func (m memoryKeys) Write(id, key string) error { m[id] = key; return nil }
func (m memoryKeys) Remove(id string) error     { delete(m, id); return nil }

func TestEnrollment_ReservedNames(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	e := newEnrollEnv(t, store, false)
	for _, id := range []string{"node-1." + testNamespace, "NODE-9." + strings.ToUpper(testNamespace), testNamespace} {
		e.refused(403, "DELEGATION_DENIED", "agents", obj{"idempotency_key": "k", "agent": obj{"id": id, "name": "x", "team_id": "team-a"}})
		if status, _ := e.call("user:admin", http.MethodPost, "/v1/agents", obj{"id": id, "name": "x", "team_id": "team-a"}); status != 403 {
			t.Errorf("agent %s: %d", id, status)
		}
	}
	out := e.ok("preview", obj{"context": obj{"actor_issuer": testIssuer, "actor_subject": "person-1", "team_id": "team-a"}, "project_name": "orbit", "requested_audience": "AUDIENCE_SCOPE_TEAM"})
	if out["enrollment_mode"] != "ENROLLMENT_MODE_HOST_CSR_ENROLL" {
		t.Errorf("preview = %v", out)
	}
}

// TestNodeEnrollmentListener checks over real connections who opens which
// routes of the mTLS listener.
func TestNodeEnrollmentListener(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	agents, nodes := newTestCA(t, "agents"), newTestCA(t, "nodes")
	// All but one have the pinned key, so that each is refused for its own reason.
	key := testKey(t)
	dir := testNodes(t, nodes, "", key)
	base, roots := serveMTLS(t, store, NewEnrollmentService(store, EnrollmentOptions{Nodes: dir}), agents, nodes)

	n1 := "node-1." + testNamespace
	both := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}
	for name, c := range map[string]struct {
		cert tls.Certificate
		// node: accepted as node-1, so that the unknown enrollment decides.
		node  bool
		plain int
	}{
		"node":                        {nodes.leafFor(t, key, n1, []string{n1}), true, 401},
		"node with a service's name":  {nodes.leafFor(t, key, "service-other", []string{n1}), true, 401},
		"node name of the agents' CA": {agents.leafFor(t, key, n1, []string{n1}), false, 401},
		"service":                     {agents.leaf(t, "service-other", []string{"service-other"}), false, 200},
		"service of the nodes' CA":    {nodes.leafFor(t, key, "service-other", []string{"service-other"}), false, 401},
		"shared by two nodes":         {nodes.leafFor(t, key, n1, []string{n1, "node-2." + testNamespace}), false, 401},
		"unknown node":                {nodes.leafFor(t, key, "x", []string{"node-9." + testNamespace}), false, 401},
		"also a server certificate":   {nodes.leafFor(t, key, n1, []string{n1}, both...), false, 401},
		"key that is not pinned":      {nodes.leaf(t, n1, []string{n1}), false, 401},
		"key of another node":         {nodes.leafFor(t, node2Key(), n1, []string{n1}), false, 401},
	} {
		t.Run(name, func(t *testing.T) {
			node, err := dir.ClientNode(connState(t, c.cert, agents, nodes))
			if (err == nil) != c.node || (c.node && node != "node-1") {
				t.Errorf("node = %q %v", node, err)
			}
			client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "hive.test", Certificates: []tls.Certificate{c.cert}}}}
			defer client.CloseIdleConnections()
			resp, err := client.Get(base + "/v1/teams")
			must(t, err)
			resp.Body.Close()
			if resp.StatusCode != c.plain {
				t.Errorf("ordinary route: HTTP %d, want %d", resp.StatusCode, c.plain)
			}
			resp, err = client.Post(base+"/v1/node-enrollment/sign", "application/json", strings.NewReader(`{"enrollment_id":"enr-x","node_id":"node-1"}`))
			must(t, err)
			defer resp.Body.Close()
			var out map[string]any
			must(t, json.NewDecoder(resp.Body).Decode(&out))
			if resp.StatusCode != 403 || out["code"] != "PROVISIONING_ERROR_CODE_DELEGATION_DENIED" {
				t.Errorf("node route: HTTP %d %v", resp.StatusCode, out)
			}
		})
	}
}

// serveMTLS serves Hive's mTLS listener with svc.
func serveMTLS(t *testing.T, store domain.Store, svc *EnrollmentService, agents, nodes *testCA, sanSuffix ...string) (base string, roots *x509.CertPool) {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		must(t, os.WriteFile(p, b, 0o600))
		return p
	}
	server := agents.leaf(t, "hive", []string{"hive.test"}, x509.ExtKeyUsageServerAuth)
	keyDER, err := x509.MarshalPKCS8PrivateKey(server.PrivateKey)
	must(t, err)
	_, srv, err := NewServers(ServerConfig{
		Health: NewHealthService(), Store: store, Policy: &fixedPolicy{parsePolicy(t, "")}, Enrollment: svc,
		MTLSConfig: &hiveauth.MTLSConfig{
			Addr: "127.0.0.1:0", SANSuffix: strings.Join(sanSuffix, ""),
			CertFile: write("cert", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate[0]})),
			KeyFile:  write("key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})), ClientCAFile: write("ca", agents.pem), NodeCAPEM: nodes.pem,
		},
	})
	must(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	go srv.ServeTLS(ln, "", "") //nolint:errcheck
	t.Cleanup(func() { srv.Close() })
	roots = x509.NewCertPool()
	roots.AddCert(agents.cert)
	return "https://" + ln.Addr().String(), roots
}

// TestOldCertificateSessions: a certificate that expired or whose enrollment
// ended opens nothing, not even on a connection or TLS session from before.
func TestOldCertificateSessions(t *testing.T) {
	for _, how := range []string{"expired", "revoked"} {
		t.Run(how, func(t *testing.T) {
			store, err := openTestStore(t)
			must(t, err)
			t.Cleanup(func() { store.Close() })
			e := newEnrollEnv(t, store, false)
			base, roots := serveMTLS(t, store, e.svc, e.ca.ca, newTestCA(t, "nodes"))
			e.ready()
			e.enroll("k-enr")
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			must(t, err)
			notAfter := time.Now().Add(4 * time.Second).Truncate(time.Second)
			var der []byte
			if how == "expired" {
				der = e.ca.ca.sign(t, &x509.Certificate{SerialNumber: big.NewInt(99), Subject: pkix.Name{CommonName: "agt-1"}, DNSNames: []string{"agt-1"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: notAfter, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, &key.PublicKey)
			} else {
				csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "agt-1"}, DNSNames: []string{"agt-1"}}, key)
				must(t, err)
				sum := sha256.Sum256(csrDER)
				_, out := e.asNode("node-1", "sign", e.signBody(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})), hex.EncodeToString(sum[:]), e.node.token()))
				der = mustDER(t, out["certificate"].(map[string]any)["certificate_pem"].(string))
			}
			cfg := &tls.Config{RootCAs: roots, ServerName: "hive.test", ClientSessionCache: tls.NewLRUClientSessionCache(4), Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
			open := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
			defer open.CloseIdleConnections()
			get := func(c *http.Client) (status int, reused, resumed bool, err error) {
				ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused = i.Reused }})
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/teams", nil)
				must(t, err)
				resp, err := c.Do(req)
				if err != nil {
					return 0, reused, false, err
				}
				defer resp.Body.Close()
				_, err = io.Copy(io.Discard, resp.Body)
				return resp.StatusCode, reused, resp.TLS.DidResume, err
			}
			fresh := func() *http.Client {
				return &http.Client{Transport: &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}}
			}
			// 403: Hive knows the agent, which has no rights here.
			if status, _, _, err := get(open); err != nil || status != 403 {
				t.Fatalf("valid certificate: %d %v", status, err)
			}
			if status, _, resumed, err := get(fresh()); err != nil || status != 403 || !resumed {
				t.Fatalf("resumed session: %d, resumed %v, %v", status, resumed, err)
			}
			if how == "expired" {
				time.Sleep(time.Until(notAfter) + 1100*time.Millisecond)
				e.pass(time.Since(e.now())) // the service's clock stood still
			} else {
				e.ok("enrollments/"+e.ids["enr-1"]+"/revoke", obj{"idempotency_key": "k-rev", "enrollment_id": "enr-1"})
			}
			if status, reused, _, err := get(open); err != nil || status != 401 || !reused {
				t.Errorf("open connection: %d, reused %v, %v", status, reused, err)
			}
			if status, _, _, err := get(fresh()); err == nil && status != 401 {
				t.Errorf("new connection: %d", status)
			}
		})
	}
}

// connState is the server's view of a connection with cert.
func connState(t testing.TB, cert tls.Certificate, cas ...*testCA) *tls.ConnectionState {
	t.Helper()
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	must(t, err)
	pool := x509.NewCertPool()
	for _, ca := range cas {
		pool.AddCert(ca.cert)
	}
	chains, err := leaf.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	must(t, err)
	return &tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}, VerifiedChains: chains}
}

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
			_, err = client.EnrollDriveCredential(context.Background(), &nexusv1.EnrollDriveCredentialRequest{DriveId: "d", EnrollmentId: "enr-1", EnrollmentToken: "secret-token"})
			if (err == nil) != c.ok || (requests > 0) != c.ok {
				t.Errorf("err %v, %d requests", err, requests)
			}
			if err != nil && strings.Contains(err.Error(), "secret-token") {
				t.Error("the error has the token")
			}
		})
	}
}
