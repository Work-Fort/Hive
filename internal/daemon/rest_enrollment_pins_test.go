// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// pinEnv serves an enrollment of agt-1 to nodes over real connections. Its
// requests are valid for node-1, so only the peer's certificate decides.
type pinEnv struct {
	*enrollEnv
	nodes *testCA
	dir   *hiveauth.NodeDirectory
	base  string
	roots *x509.CertPool
	// action is "sign", which repeats one request, or "renew", which asks for
	// the successor of serial with a new request every time.
	action string
	sign   obj
	serial any
}

// forEachPinAction runs test for both routes of node enrollment.
func forEachPinAction(t *testing.T, test func(t *testing.T, action string)) {
	for _, action := range []string{"sign", "renew"} {
		t.Run(action, func(t *testing.T) { test(t, action) })
	}
}

func newPinEnv(t *testing.T, action string, keys ...*ecdsa.PrivateKey) *pinEnv {
	t.Helper()
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	p := &pinEnv{nodes: newTestCA(t, "nodes"), action: action}
	p.dir = testNodes(t, p.nodes, "", keys...)
	p.enrollEnv = newEnrollEnv(t, store, false, func(o *EnrollmentOptions) { o.Nodes = p.dir })
	p.base, p.roots = serveMTLS(t, store, p.svc, p.ca.ca, p.nodes)
	if action == "renew" {
		p.serial = p.enrolled()["cert_serial"]
		return p
	}
	p.ready()
	p.enroll("k-enr")
	csr, fp := testCSR(t, "agt-1", nil)
	p.sign = p.signBody(csr, fp, p.node.token())
	return p
}

func (p *pinEnv) body() []byte {
	p.t.Helper()
	body := p.sign
	if p.action == "renew" {
		body = p.renewBody(p.serial)
	}
	raw, err := json.Marshal(replaceAll(map[string]any(body), p.ids))
	must(p.t, err)
	return raw
}

// setPins is what a restart with other pins does, with the connections kept.
func (p *pinEnv) setPins(keys ...*ecdsa.PrivateKey) {
	p.t.Helper()
	*p.dir = *testNodes(p.t, p.nodes, "", keys...)
}

func (p *pinEnv) client(cert tls.Certificate, change func(*http.Transport)) *http.Client {
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: p.roots, ServerName: "hive.test", Certificates: []tls.Certificate{cert}, ClientSessionCache: tls.NewLRUClientSessionCache(4)}}
	if change != nil {
		change(tr)
	}
	p.t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}

// want sends the request and fails unless the node is accepted and gets a
// certificate, or is denied and nothing is signed.
func (p *pinEnv) want(what string, c *http.Client, accepted bool) (reused, resumed bool) {
	p.t.Helper()
	signed := p.ca.count()
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused = i.Reused }})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"/v1/node-enrollment/"+p.action, bytes.NewReader(p.body()))
	must(p.t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	must(p.t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	must(p.t, err)
	var out map[string]any
	must(p.t, json.Unmarshal(raw, &out))
	if accepted {
		cert, _ := out["certificate"].(map[string]any)
		if resp.StatusCode != 200 || cert == nil {
			p.t.Fatalf("%s: HTTP %d %v, want accepted", what, resp.StatusCode, out)
		}
		if p.action == "renew" {
			if cert["cert_serial"] == p.serial {
				p.t.Errorf("%s: the renewal returned the old certificate", what)
			}
			p.serial, signed = cert["cert_serial"], signed+1
		} else {
			signed = 1 // Repeating the request signs nothing more.
		}
	}
	if !accepted && (resp.StatusCode != 403 || out["code"] != "PROVISIONING_ERROR_CODE_DELEGATION_DENIED") {
		p.t.Errorf("%s: HTTP %d %v, want denied", what, resp.StatusCode, out)
	}
	if n := p.ca.count(); n != signed {
		p.t.Errorf("%s: %d certificates signed, want %d", what, n, signed)
	}
	return reused, resp.TLS.DidResume
}

func TestNodePins_Keys(t *testing.T) {
	forEachPinAction(t, func(t *testing.T, action string) {
		key, node1 := testKey(t), []string{"node-1." + testNamespace}
		p := newPinEnv(t, action, key)
		refuse := func(what string, cert tls.Certificate) {
			t.Helper()
			p.want(what, p.client(cert, nil), false)
		}
		// Refused before and after node-1 got a certificate.
		for range 2 {
			refuse("rekeyed certificate of the same CA", p.nodes.leaf(t, "node-1", node1))
			refuse("node-2 as node-1", p.nodes.leafFor(t, node2Key(), "node-1", node1))
			refuse("node-1's key as node-2", p.nodes.leafFor(t, key, "node-2", []string{"node-2." + testNamespace}))
			refuse("node-2 for node-1's enrollment", p.nodes.leafFor(t, node2Key(), "node-2", []string{"node-2." + testNamespace}))
			refuse("service with the node's key", p.ca.ca.leafFor(t, key, "service-other", []string{"service-other"}))
			refuse("server certificate", p.nodes.leafFor(t, key, "node-1", node1, x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth))
			p.want("node-1", p.client(p.nodes.leafFor(t, key, "node-1", node1), nil), true)
		}

		// The same key in a new certificate, also from a new intermediate CA.
		p.want("renewed", p.client(p.nodes.leafFor(t, key, "node-1", node1), nil), true)
		for _, name := range []string{"intermediate-1", "intermediate-2"} {
			ca := issueTestCA(t, name, p.nodes)
			chain := func(k *ecdsa.PrivateKey) tls.Certificate {
				cert := ca.leafFor(t, k, "node-1", node1)
				cert.Certificate = append(cert.Certificate, ca.cert.Raw)
				return cert
			}
			p.want("renewed by "+name, p.client(chain(key), nil), true)
			p.want("rekeyed by "+name, p.client(chain(testKey(t)), nil), false)
		}
	})
}

func TestNodePins_Rotation(t *testing.T) {
	forEachPinAction(t, func(t *testing.T, action string) {
		oldKey, newKey, names := testKey(t), testKey(t), []string{"node-1." + testNamespace}
		p := newPinEnv(t, action, oldKey)
		oldCert, newCert := p.nodes.leafFor(t, oldKey, "node-1", names), p.nodes.leafFor(t, newKey, "node-1", names)
		open := p.client(oldCert, nil)
		// Every request is a new connection, resumed after the first.
		resuming := p.client(oldCert, func(tr *http.Transport) { tr.DisableKeepAlives = true })
		p.want("old key", open, true)
		p.want("old key", resuming, true)
		p.want("new key before the rotation", p.client(newCert, nil), false)

		p.setPins(oldKey, newKey)
		p.want("old key in the overlap", open, true)
		p.want("new key in the overlap", p.client(newCert, nil), true)
		if _, resumed := p.want("resumed in the overlap", resuming, true); !resumed {
			t.Error("the session was not resumed")
		}

		p.setPins(newKey)
		if reused, _ := p.want("old key on an open connection", open, false); !reused {
			t.Error("the connection was not reused")
		}
		if _, resumed := p.want("old key in a resumed session", resuming, false); !resumed {
			t.Error("the session was not resumed")
		}
		p.want("old key on a new connection", p.client(oldCert, nil), false)
		p.want("new key", p.client(newCert, nil), true)
	})
}

const testSuffix = "agents.example.internal"

// TestEnrollment_FQDN: with --mtls-san-suffix the certificate's names are both
// the full DNS name, and the principal is still the bare ID.
func TestEnrollment_FQDN(t *testing.T) {
	const fqdn = "agt-1." + testSuffix
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		nodes := newTestCA(t, "nodes")
		e := newEnrollEnv(t, store, false, func(o *EnrollmentOptions) { o.Nodes = testNodes(t, nodes, testSuffix) })
		base, roots := serveMTLS(t, store, e.svc, e.ca.ca, nodes, testSuffix)
		e.ready()
		e.enroll("k-enr")
		if req := e.node.requests[0]; req.GetPrincipalId() != "agt-1" || req.GetSubjectCommonName() != fqdn || !slices.Equal(req.GetDnsSans(), []string{fqdn}) {
			t.Errorf("request to the node = %v", req)
		}
		if rec, err := store.GetAgentEnrollment(ctx, e.ids["enr-1"]); err != nil || rec.AgentID != "agt-1" || rec.CommonName != fqdn || rec.DNSName != fqdn {
			t.Errorf("record = %+v, %v", rec, err)
		}
		for _, cn := range []string{"agt-1", "agt-2." + testSuffix} {
			csr, fp := testCSR(t, cn, func(r *x509.CertificateRequest) { r.DNSNames = []string{fqdn} })
			if status, out := e.asNode("node-1", "sign", e.signBody(csr, fp, e.node.token())); status != 400 {
				t.Errorf("common name %s: %d %v", cn, status, out)
			}
		}

		// request has a certificate for fqdn signed, and returns it with its key.
		request := func(action string, serial any) (tls.Certificate, map[string]any) {
			t.Helper()
			key := testKey(t)
			csr, fp := csrFor(t, key, fqdn, nil)
			body := e.signBody(csr, fp, "")
			if serial != nil {
				body["current_cert_serial"] = serial
			} else {
				body["enrollment_token"] = e.node.token()
			}
			status, out := e.asNode("node-1", action, body)
			cert, _ := out["certificate"].(map[string]any)
			if status != 200 || cert == nil {
				t.Fatalf("%s: %d %v", action, status, out)
			}
			return tls.Certificate{Certificate: [][]byte{mustDER(t, cert["certificate_pem"].(string))}, PrivateKey: key}, cert
		}
		plain := func(cert tls.Certificate) int {
			t.Helper()
			client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "hive.test", Certificates: []tls.Certificate{cert}}}}
			resp, err := client.Get(base + "/v1/teams")
			must(t, err)
			resp.Body.Close()
			return resp.StatusCode
		}
		check := func(what string, cert tls.Certificate) {
			t.Helper()
			state := connState(t, cert, e.ca.ca)
			leaf := state.PeerCertificates[0]
			if leaf.Subject.CommonName != fqdn || !slices.Equal(leaf.DNSNames, []string{fqdn}) {
				t.Errorf("%s: names %s, %v", what, leaf.Subject.CommonName, leaf.DNSNames)
			}
			if id, err := hiveauth.ExtractMTLSIdentity(state, testSuffix); err != nil || id.CanonicalName() != "agt-1" {
				t.Errorf("%s: identity %v, %v", what, id, err)
			}
			// 403: Hive knows the agent, which has no rights here.
			if status := plain(cert); status != 403 {
				t.Errorf("%s: HTTP %d, want 403", what, status)
			}
		}
		first, issued := request("sign", nil)
		check("first certificate", first)
		next, _ := request("renew", issued["cert_serial"])
		check("renewed certificate", next)

		// The common name doesn't stand in for a missing DNS name.
		if id, err := hiveauth.ExtractMTLSIdentity(connState(t, e.ca.ca.leaf(t, fqdn, []string{"agt-1.elsewhere.test"}), e.ca.ca), testSuffix); err == nil {
			t.Errorf("identity %v from the common name", id)
		}

		e.ok("enrollments/"+e.ids["enr-1"]+"/revoke", obj{"idempotency_key": "k-rev", "enrollment_id": "enr-1"})
		// Certificates of the same second are revoked in any order.
		if !slices.Equal(slices.Sorted(slices.Values(e.ca.revoked)), []string{"0a1b", "0a1c"}) {
			t.Errorf("revoked %v", e.ca.revoked)
		}
		for what, cert := range map[string]tls.Certificate{"first": first, "renewed": next} {
			if status := plain(cert); status != 401 {
				t.Errorf("%s certificate after the revocation: HTTP %d, want 401", what, status)
			}
		}
		e.sessionsClosed()
		e.wantState("REVOKED", false)
	})
}

// An enrollment from before the common name was the full DNS name keeps its
// names, also for renewals.
func TestEnrollment_OldRecordKeepsBareCommonName(t *testing.T) {
	const fqdn = "agt-1." + testSuffix
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		e := newEnrollEnv(t, store, false, func(o *EnrollmentOptions) { o.Nodes = testNodes(t, newTestCA(t, "nodes"), testSuffix) })
		e.ready()
		w, err := store.GetAgentWakeSpec(ctx, "agt-1")
		must(t, err)
		call := domain.ProvisioningCall{OperationID: "op-old", RequestHash: "h", PlanID: "p", RunID: "r", StepID: "s"}
		call.Caller, call.TeamID, call.Operation, call.IdempotencyKey = "service-flow", "team-a", domain.OpEnrollAgent, "k-old"
		old, _, err := store.BeginAgentEnrollment(ctx, call, &domain.AgentEnrollment{
			ID: "enr-old", AgentID: "agt-1", TeamID: "team-a", Status: domain.EnrollmentPending, Mode: domain.EnrollmentHostCSR,
			NodeID: w.NodeID, NodeURL: w.NodeURL, DriveID: w.SecretsDrive, CommonName: "agt-1", DNSName: fqdn,
		})
		must(t, err)
		e.ids["enr-1"] = old.ID
		_, err = e.svc.dispatch(ctx, old.ID, false)
		must(t, err)
		if req := e.node.requests[0]; req.GetSubjectCommonName() != "agt-1" || !slices.Equal(req.GetDnsSans(), []string{fqdn}) {
			t.Errorf("request to the node = %v", req)
		}
		sans := func(r *x509.CertificateRequest) { r.DNSNames = []string{fqdn} }
		serial := any(nil)
		for _, action := range []string{"sign", "renew"} {
			csr, fp := testCSR(t, "agt-1", sans)
			body := e.signBody(csr, fp, "")
			if serial != nil {
				body["current_cert_serial"] = serial
			} else {
				body["enrollment_token"] = e.node.token()
			}
			status, out := e.asNode("node-1", action, body)
			cert, _ := out["certificate"].(map[string]any)
			if status != 200 || cert == nil {
				t.Fatalf("%s: %d %v", action, status, out)
			}
			serial = cert["cert_serial"]
			block, _ := pem.Decode([]byte(cert["certificate_pem"].(string)))
			leaf, err := x509.ParseCertificate(block.Bytes)
			must(t, err)
			if leaf.Subject.CommonName != "agt-1" || !slices.Equal(leaf.DNSNames, []string{fqdn}) {
				t.Errorf("%s: names %s, %v", action, leaf.Subject.CommonName, leaf.DNSNames)
			}
		}
		if rec, err := store.GetAgentEnrollment(ctx, old.ID); err != nil || rec.CommonName != "agt-1" || !strings.HasPrefix(rec.DNSName, "agt-1.") {
			t.Errorf("record = %+v, %v", rec, err)
		}
	})
}
