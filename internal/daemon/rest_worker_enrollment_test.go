// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const workerSuffix = "agents.example.com"

// fakeLeases stands in for Flow.
type fakeLeases struct {
	mu     sync.Mutex
	leases map[string]domain.WorkerLease
	err    error
	calls  int
}

func (f *fakeLeases) WorkerLease(_ context.Context, attemptID string) (domain.WorkerLease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return domain.WorkerLease{}, f.err
	}
	l, ok := f.leases[attemptID]
	if !ok {
		return l, domain.ErrNotFound
	}
	return l, nil
}

func (f *fakeLeases) set(change func(*fakeLeases)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeLeases) change(attempt string, change func(*domain.WorkerLease)) {
	f.set(func(f *fakeLeases) {
		l := f.leases[attempt]
		change(&l)
		f.leases[attempt] = l
	})
}

func (f *fakeLeases) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// workerEnv is an enrollEnv with the agent example-dev in the worker pool.
type workerEnv struct {
	*enrollEnv
	leases *fakeLeases
	keys   map[string]*ecdsa.PrivateKey // by attempt
}

const workerGrant = `, {"team": "team-a", "principals": ["agent:service-flow", "agent:service-flow-2"], "capabilities": ["agent:worker-enroll"]}`

func newWorkerEnv(t *testing.T, store domain.Store, lookup bool, change ...func(*EnrollmentOptions)) *workerEnv {
	t.Helper()
	w := &workerEnv{leases: &fakeLeases{leases: map[string]domain.WorkerLease{}}, keys: map[string]*ecdsa.PrivateKey{}}
	change = append([]func(*EnrollmentOptions){func(o *EnrollmentOptions) {
		o.Leases, o.Nodes = w.leases, testNodes(t, newTestCA(t, "nodes"), workerSuffix)
	}}, change...)
	w.enrollEnv = newEnrollEnv(t, store, lookup, change...)
	w.ca.usages = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	w.policy.p = parsePolicy(t, workerGrant)
	w.newAgent("example-dev")
	w.eligible("example-dev", true)
	return w
}

func (w *workerEnv) newAgent(id string) {
	w.t.Helper()
	must(w.t, w.store.CreateAgent(context.Background(), &domain.Agent{ID: id, Name: id, TeamID: "team-a"}))
}

func (w *workerEnv) eligible(agent string, on bool) {
	w.t.Helper()
	status, out := w.call("user:admin", http.MethodPut, "/v1/agents/"+agent+"/worker-pool-eligibility", obj{"agent_id": agent, "worker_pool_eligible": on})
	if status != 200 || (out["worker_pool_eligible"] == true) != on {
		w.t.Fatalf("eligibility of %s: HTTP %d %v", agent, status, out)
	}
}

// lease gives the attempt ("att-x") an active lease of example-dev on node-1.
func (w *workerEnv) lease(attempt string, left time.Duration) {
	w.leases.set(func(f *fakeLeases) {
		f.leases[attempt] = domain.WorkerLease{
			WorkerAttempt: domain.WorkerAttempt{AttemptID: attempt, AgentID: "example-dev", LeaseGeneration: 1, NodeID: "node-1", DriveID: driveOf(attempt)},
			Active:        true, ExpiresAt: w.now().Add(left),
		}
	})
}

func driveOf(attempt string) string { return "drv-" + strings.TrimPrefix(attempt, "att-") }
func wenOf(attempt string) string   { return "wen-" + strings.TrimPrefix(attempt, "att-") }

func beginBody(attempt string) obj {
	return obj{"idempotency_key": "begin-" + attempt + "-1", "agent_id": "example-dev", "attempt_id": attempt, "lease_generation": "1", "node_id": "node-1", "secrets_drive_id": driveOf(attempt)}
}

func (w *workerEnv) begin(caller string, body obj) (int, map[string]any) {
	w.t.Helper()
	status, out := w.call(caller, http.MethodPost, "/v1/worker-enrollments", body)
	if e, ok := out["enrollment"].(map[string]any); ok {
		w.ids[wenOf(e["attempt_id"].(string))] = e["enrollment_id"].(string)
		return status, e
	}
	return status, out
}

// pending begins the attempt's enrollment under a lease of an hour.
func (w *workerEnv) pending(attempt string) {
	w.t.Helper()
	w.lease(attempt, time.Hour)
	if status, out := w.begin("service-flow", beginBody(attempt)); status != 200 || out["status"] != workerStatus("PENDING") {
		w.t.Fatalf("begin %s: HTTP %d %v", attempt, status, out)
	}
}

func workerStatus(s string) string { return "WORKER_ATTEMPT_ENROLLMENT_STATUS_" + s }

func (w *workerEnv) wantRefused(what string, status int, code string, got int, out map[string]any) {
	w.t.Helper()
	if got != status || out["code"] != "PROVISIONING_ERROR_CODE_"+code {
		w.t.Fatalf("%s: HTTP %d %v, want %d %s", what, got, out, status, code)
	}
}

// tokenOf is the last token that the node got for the attempt.
func (w *workerEnv) tokenOf(attempt string) string {
	w.node.mu.Lock()
	defer w.node.mu.Unlock()
	token := ""
	for _, r := range w.node.requests {
		if r.EnrollmentID == w.ids[wenOf(attempt)] {
			token = r.Token
		}
	}
	return token
}

// request is the signing request that the node makes for the attempt.
func (w *workerEnv) request(attempt string) obj {
	w.t.Helper()
	if w.keys[attempt] == nil {
		w.keys[attempt] = testKey(w.t)
	}
	csr, fp := csrFor(w.t, w.keys[attempt], "example-dev."+workerSuffix, nil)
	return obj{"enrollment_id": wenOf(attempt), "node_id": "node-1", "agent_id": "example-dev", "drive_id": driveOf(attempt), "csr_pem": csr, "csr_fingerprint": fp, "enrollment_token": w.tokenOf(attempt)}
}

// signed has the attempt enrolled, and returns its request and certificate.
func (w *workerEnv) signed(attempt string) (body obj, cert map[string]any) {
	w.t.Helper()
	w.pending(attempt)
	body = w.request(attempt)
	status, out := w.asNode("node-1", "sign", body)
	if status != 200 || out["status"] != "AGENT_ENROLLMENT_STATUS_ENROLLED" {
		w.t.Fatalf("sign for %s: HTTP %d %v", attempt, status, out)
	}
	return body, out["certificate"].(map[string]any)
}

func (w *workerEnv) read(attempt string) map[string]any {
	w.t.Helper()
	status, out := w.call("service-flow", http.MethodPost, "/v1/worker-enrollments/"+wenOf(attempt)+"/status", obj{"enrollment_id": wenOf(attempt)})
	if status != 200 {
		w.t.Fatalf("status of %s: HTTP %d %v", attempt, status, out)
	}
	return out["enrollment"].(map[string]any)
}

func (w *workerEnv) want(attempt, status string) map[string]any {
	w.t.Helper()
	got := w.read(attempt)
	if got["status"] != workerStatus(status) {
		w.t.Fatalf("%s = %v, want %s", attempt, got, status)
	}
	return got
}

func (w *workerEnv) retire(attempt string) map[string]any {
	w.t.Helper()
	status, out := w.call("service-flow", http.MethodPost, "/v1/worker-enrollments/"+wenOf(attempt)+"/retire", obj{"idempotency_key": "retire-" + attempt, "enrollment_id": wenOf(attempt), "attempt_id": attempt})
	if status != 200 {
		w.t.Fatalf("retire %s: HTTP %d %v", attempt, status, out)
	}
	return out["enrollment"].(map[string]any)
}

func (w *workerEnv) work() { w.svc.work(context.Background()) }

func (w *workerEnv) wantRevoked(serials ...any) {
	w.t.Helper()
	w.ca.mu.Lock()
	defer w.ca.mu.Unlock()
	if !slices.EqualFunc(slices.Sorted(slices.Values(w.ca.revoked)), serials, func(got string, want any) bool { return want == got }) {
		w.t.Errorf("revoked %v, want %v", w.ca.revoked, serials)
	}
}

func (w *workerEnv) privileged(agent string) {
	w.policy.p = parsePolicy(w.t, workerGrant+`, {"team": "*", "principals": ["agent:`+agent+`"], "capabilities": ["policy:admin"]}`)
}

// TestWorkerEnrollmentVectors runs Proto's contract-tests/worker_enrollment.json
// with real signing requests. Calls of Hive to Flow set what the fake Flow
// answers; calls to Nexus have Hive do its background work.
func TestWorkerEnrollmentVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/worker_enrollment.json")
	must(t, err)
	type step struct {
		Kind, Caller, Route string
		Request             map[string]any
		Expect              struct {
			HTTPStatus int            `json:"http_status"`
			Response   map[string]any `json:"response"`
		}
	}
	var file struct {
		Vectors []struct {
			ID    string
			Given []string
			Steps []step
		}
	}
	must(t, json.Unmarshal(raw, &file))
	if len(file.Vectors) != 32 {
		t.Fatalf("%d vectors", len(file.Vectors))
	}
	flowOff := func(w *workerEnv) { w.leases.set(func(f *fakeLeases) { f.err = errors.New("HTTP 500") }) }
	nothing := func(*workerEnv) {}
	// events has what the events of a vector mean for Hive. The steps from
	// during[0] to before during[1] happen while the CA signs.
	cases := map[string]struct {
		events []func(*workerEnv)
		during [2]int
	}{
		"concurrent-attempts-retire-one":    {events: []func(*workerEnv){nothing, func(w *workerEnv) { w.leases.change("att-a", func(l *domain.WorkerLease) { l.Active = false }) }}},
		"cancel-during-signing":             {events: []func(*workerEnv){nothing, nothing}, during: [2]int{1, 4}},
		"lease-ends-during-signing":         {events: []func(*workerEnv){nothing}, during: [2]int{1, 3}},
		"eligibility-lost-during-signing":   {events: []func(*workerEnv){nothing, nothing}, during: [2]int{1, 5}},
		"lease-unreadable-after-signing":    {events: []func(*workerEnv){flowOff}, during: [2]int{1, 2}},
		"lease-unreadable-before-signing":   {events: []func(*workerEnv){flowOff}},
		"lease-below-ca-minimum-at-signing": {events: []func(*workerEnv){func(w *workerEnv) { w.pass(56 * time.Minute) }}},
		"lease-not-readable":                {events: []func(*workerEnv){flowOff}},
		"cleanup-without-eligibility": {events: []func(*workerEnv){func(w *workerEnv) {
			must(w.t, w.store.DeleteAgent(context.Background(), "example-dev", domain.Actor{}))
		}}},
		"enroll-binds-leaf":            {events: []func(*workerEnv){nothing}},
		"flow-checks-its-own-record":   {events: []func(*workerEnv){nothing, nothing, nothing}},
		"unknown-outcome":              {},
		"enrollment-failed":            {},
		"worker-pool-privileged-agent": {},
	}
	for _, v := range file.Vectors {
		t.Run(v.ID, func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				w := newWorkerEnv(t, store, false)
				w.clock = time.Date(2026, 12, 28, 18, 0, 0, 0, time.UTC)
				w.newAgent("other-dev")
				w.eligible("other-dev", true)
				w.newAgent("example-lead")
				must(t, store.PutAgentWakeSpec(context.Background(), &domain.AgentWakeSpec{AgentID: "example-lead", NodeURL: w.nodeURL, NodeID: "node-1"}))
				w.lease("att-a", time.Hour)
				w.lease("att-b", time.Hour)
				requests := map[string]obj{}
				sha := map[string]any{} // by real enrollment ID
				for _, g := range v.Given {
					switch {
					case strings.HasPrefix(g, "wen-a is PENDING"):
						w.pending("att-a")
					case strings.HasPrefix(g, "att-a is ENROLLED"), strings.HasPrefix(g, "att-b is ENROLLED"):
						body, cert := w.signed(g[:5])
						requests[g[:5]] = body
						sha[w.ids[wenOf(g[:5])]] = cert["cert_sha256"]
						if strings.Contains(g, "Two thirds") {
							w.pass(40 * time.Minute)
						}
					case strings.Contains(g, "not in the worker pool"):
						w.eligible("example-dev", false)
					case strings.Contains(g, "the CA then refused to sign"):
						w.pending("att-a")
						w.ca.signErr = fmt.Errorf("%w: policy", domain.ErrIssuerRefused)
						status, out := w.asNode("node-1", "sign", w.request("att-a"))
						w.wantRefused("refused by the CA", 403, "DELEGATION_DENIED", status, out)
					case strings.Contains(g, "att-a was cancelled"):
						w.leases.change("att-a", func(l *domain.WorkerLease) { l.Active = false })
					}
				}
				w.ca.lose = v.ID == "unknown-outcome"
				c := cases[v.ID]
				events := 0
				var run func(i int)
				run = func(i int) {
					s := v.Steps[i]
					if s.Kind == "event" {
						if events >= len(c.events) {
							t.Fatalf("step %d: event is not covered", i)
						}
						c.events[events](w)
						events++
						return
					}
					method, path, _ := strings.Cut(s.Route, " ")
					caller := strings.Fields(s.Caller)[0]
					if caller == "hive" {
						if strings.HasSuffix(path, "/lease") {
							w.leases.set(func(f *fakeLeases) {
								f.err = nil
								attempt := strings.Split(path, "/")[3]
								delete(f.leases, attempt)
								if r := s.Expect.Response; s.Expect.HTTPStatus == 200 {
									l := domain.WorkerLease{WorkerAttempt: domain.WorkerAttempt{AttemptID: attempt, AgentID: r["agent_id"].(string), NodeID: r["node_id"].(string), DriveID: r["drive_id"].(string)}, Active: r["active"] == true}
									fmt.Sscan(r["lease_generation"].(string), &l.LeaseGeneration) //nolint:errcheck
									if at, ok := r["lease_expires_at"].(string); ok {
										l.ExpiresAt, _ = time.Parse(time.RFC3339, at)
									}
									f.leases[attempt] = l
								}
							})
						} else if strings.HasSuffix(path, "/retire") {
							w.work()
						}
						return
					}
					want := s.Expect.Response
					enr, _ := want["enrollment"].(map[string]any)
					if enr != nil && enr["status"] == workerStatus("RETIRED") {
						w.work()
					}
					body := obj{}
					for k, x := range s.Request {
						body[k] = x
					}
					if fp, ok := body["csr_fingerprint"].(string); ok {
						attempt := "att-" + strings.TrimPrefix(body["enrollment_id"].(string), "wen-")
						real := requests[fp]
						if real == nil && strings.HasSuffix(path, "/sign") && requests[attempt] != nil {
							real = requests[attempt] // from given: the same request again
						}
						if real == nil {
							real = w.request(attempt)
							requests[fp] = real
						}
						body["csr_pem"], body["csr_fingerprint"] = real["csr_pem"], real["csr_fingerprint"]
						if body["enrollment_token"] != nil {
							body["enrollment_token"] = real["enrollment_token"]
						}
					}
					switch {
					case strings.HasPrefix(caller, "node-"):
						caller = "node:" + caller
					case caller == "flow":
						caller = "service-flow"
					case caller == "another":
						caller = "service-flow-2"
					case caller == "an":
						caller = "user:admin"
					}
					status, got := w.call(caller, method, path, body)
					if status != s.Expect.HTTPStatus {
						t.Fatalf("step %d: HTTP %d %v, want %d", i, status, got, s.Expect.HTTPStatus)
					}
					if e, ok := got["enrollment"].(map[string]any); ok {
						// The examples stand for what Hive and the CA made.
						id := e["enrollment_id"].(string)
						w.ids[enr["enrollment_id"].(string)] = id
						if (e["cert_sha256"] != nil) != (enr["cert_sha256"] != nil) || (sha[id] != nil && e["cert_sha256"] != sha[id]) || (e["cert_serial"] != nil) != (e["cert_sha256"] != nil) {
							t.Errorf("step %d: certificate of %v, want %v", i, e, sha[id])
						}
						if enr["detail"] != nil && e["detail"] != enr["detail"] {
							t.Errorf("step %d: detail %v, want %v", i, e["detail"], enr["detail"])
						}
						enr = copyOf(enr)
						enr["enrollment_id"] = id
						delete(enr, "cert_sha256")
						delete(enr, "cert_serial")
						want = map[string]any{"enrollment": enr}
					} else {
						want = copyOf(want)
						if want["operation_id"] != nil && got["operation_id"] != w.ids[want["operation_id"].(string)] {
							t.Errorf("step %d: operation_id %v", i, got["operation_id"])
						}
						if want["enrollment_id"] != nil && got["enrollment_id"] != w.ids[want["enrollment_id"].(string)] {
							t.Errorf("step %d: enrollment_id %v", i, got["enrollment_id"])
						}
						delete(want, "operation_id")
						delete(want, "enrollment_id")
						cert, _ := got["certificate"].(map[string]any)
						if (cert != nil) != (want["certificate"] != nil) {
							t.Fatalf("step %d: certificate %v", i, cert)
						}
						if cert != nil {
							if cert["not_after"] != want["certificate"].(map[string]any)["not_after"] {
								t.Errorf("step %d: ends %v", i, cert["not_after"])
							}
							sha[got["enrollment_id"].(string)] = cert["cert_sha256"]
							delete(want, "certificate")
						}
					}
					if d := contains(want, got, ""); d != "" {
						t.Fatalf("step %d: %s in %v", i, d, got)
					}
				}
				for i := 0; i < len(v.Steps); i++ {
					if d := c.during; d[1] > 0 && i == d[0] {
						w.ca.duringSign = func() {
							for j := d[0]; j < d[1]; j++ {
								run(j)
							}
						}
						i = d[1]
					}
					run(i)
				}
				if events != len(c.events) {
					t.Errorf("%d events, want %d", events, len(c.events))
				}
				// Nobody else's certificate is ever revoked.
				if v.ID == "concurrent-attempts-retire-one" {
					w.wantRevoked("0a1b")
				}
			})
		})
	}
}

// copyOf is a shallow copy of m.
func copyOf(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Two attempts of one agent work side by side over real connections. Retiring
// one closes only its own certificate, also on a connection that is open.
func TestWorkerEnrollment_ConcurrentAttempts(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		w := newWorkerEnv(t, store, false)
		base, roots := serveMTLS(t, store, w.svc, w.ca.ca, newTestCA(t, "nodes"), "."+workerSuffix)
		clients, certs := map[string]*http.Client{}, map[string]map[string]any{}
		for _, a := range []string{"att-a", "att-b"} {
			_, cert := w.signed(a)
			certs[a] = cert
			leaf, err := x509.ParseCertificate(mustDER(t, cert["certificate_pem"].(string)))
			must(t, err)
			name := "example-dev." + workerSuffix
			if leaf.Subject.CommonName != name || !slices.Equal(leaf.DNSNames, []string{name}) || !slices.Equal(leaf.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
				t.Errorf("leaf of %s: %v %v %v", a, leaf.Subject, leaf.DNSNames, leaf.ExtKeyUsage)
			}
			sum := sha256.Sum256(leaf.Raw)
			if got := w.want(a, "ENROLLED"); got["cert_sha256"] != hex.EncodeToString(sum[:]) || got["cert_serial"] != cert["cert_serial"] {
				t.Errorf("%s = %v", a, got)
			}
			c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "hive.test", Certificates: []tls.Certificate{{Certificate: [][]byte{leaf.Raw}, PrivateKey: w.keys[a]}}}}}
			defer c.CloseIdleConnections()
			clients[a] = c
		}
		if certs["att-a"]["cert_sha256"] == certs["att-b"]["cert_sha256"] {
			t.Fatal("both attempts have the same certificate")
		}
		use := func(attempt string) int {
			resp, err := clients[attempt].Get(base + "/v1/teams")
			must(t, err)
			resp.Body.Close()
			return resp.StatusCode
		}
		// 403: Hive knows the agent, which has no rights here.
		if a, b := use("att-a"), use("att-b"); a != 403 || b != 403 {
			t.Fatalf("before: %d and %d", a, b)
		}
		if got := w.retire("att-a"); got["status"] != workerStatus("RETIREMENT_PENDING") {
			t.Errorf("retire = %v", got)
		}
		for range 2 {
			if a, b := use("att-a"), use("att-b"); a != 401 || b != 403 {
				t.Errorf("after: %d and %d", a, b)
			}
			w.work()
		}
		w.want("att-a", "RETIRED")
		w.want("att-b", "ENROLLED")
		w.wantRevoked(certs["att-a"]["cert_serial"])
		if w.node.retired != 1 {
			t.Errorf("the node retired %d credentials", w.node.retired)
		}
	})
}

func TestWorkerEnrollment_SigningIsFenced(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		w := newWorkerEnv(t, store, false)
		w.pending("att-b")
		w.pending("att-a")
		good := w.request("att-a")
		with := func(k string, v any) obj {
			b := copyOf(good)
			b[k] = v
			return b
		}
		w.wantDenied("another drive", "sign", with("drive_id", "drv-b"))
		w.wantDenied("another agent", "sign", with("agent_id", "other-dev"))
		w.wantDenied("another attempt", "sign", with("enrollment_id", "wen-b"))
		w.wantDenied("another attempt's token", "sign", with("enrollment_token", w.tokenOf("att-b")))
		w.wantDenied("no token", "sign", with("enrollment_token", ""))
		if status, out := w.asNode("node-2", "sign", with("node_id", "node-2")); status != 403 {
			t.Errorf("another node: %d %v", status, out)
		}
		if status, _ := w.asNode("node-1", "sign", with("csr_fingerprint", strings.Repeat("0", 64))); status != 400 {
			t.Errorf("another fingerprint: %d", status)
		}
		// Every part of the lease counts again right before the signing.
		saved := w.leases.leases["att-a"]
		for name, change := range map[string]func(*domain.WorkerLease){
			"attempt":    func(l *domain.WorkerLease) { l.AttemptID = "att-b" },
			"agent":      func(l *domain.WorkerLease) { l.AgentID = "other-dev" },
			"generation": func(l *domain.WorkerLease) { l.LeaseGeneration = 2 },
			"node":       func(l *domain.WorkerLease) { l.NodeID = "node-2" },
			"drive":      func(l *domain.WorkerLease) { l.DriveID = "drv-b" },
			"inactive":   func(l *domain.WorkerLease) { l.Active = false },
			"expired":    func(l *domain.WorkerLease) { l.ExpiresAt = w.now() },
			"no expiry":  func(l *domain.WorkerLease) { l.ExpiresAt = time.Time{} },
		} {
			w.leases.change("att-a", change)
			w.wantDenied("lease: "+name, "sign", good)
			w.leases.change("att-a", func(l *domain.WorkerLease) { *l = saved })
		}
		if w.ca.count() != 0 {
			t.Fatalf("the CA signed %d times", w.ca.count())
		}
		_, first := w.asNode("node-1", "sign", good)
		if first["certificate"] == nil {
			t.Fatalf("sign = %v", first)
		}
		if _, again := w.asNode("node-1", "sign", with("enrollment_token", "")); fmt.Sprint(again) != fmt.Sprint(first) {
			t.Errorf("same request = %v", again)
		}
		w.wantDenied("another key", "sign", func() obj { w.keys["att-a"] = nil; return w.request("att-a") }())
		renew := with("current_cert_serial", first["certificate"].(map[string]any)["cert_serial"])
		delete(renew, "enrollment_token")
		w.leases.change("att-a", func(l *domain.WorkerLease) { l.ExpiresAt = l.ExpiresAt.Add(time.Hour) })
		w.wantDenied("renewal", "renew", renew)
		w.want("att-a", "ENROLLED")
		w.leases.change("att-a", func(l *domain.WorkerLease) { l.Active = false })
		w.wantDenied("same request after the cancellation", "sign", good)
		if w.ca.count() != 1 {
			t.Errorf("the CA signed %d times", w.ca.count())
		}
	})
}

// The token ends by itself, and Hive gives the node another one.
func TestWorkerEnrollment_NodeIsAskedAgain(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		w := newWorkerEnv(t, store, false)
		w.lease("att-a", time.Hour)
		must(t, w.svc.checkNode(context.Background(), w.nodeURL, "node-1")) // still good when the node goes away
		w.node.set(func(n *fakeNode) { n.off = true })
		if status, out := w.begin("service-flow", beginBody("att-a")); status != 200 || out["status"] != workerStatus("PENDING") || out["detail"] == nil {
			t.Fatalf("node away: %d %v", status, out)
		}
		w.node.set(func(n *fakeNode) { n.off = false })
		// A replay starts nothing.
		w.begin("service-flow", beginBody("att-a"))
		if w.tokenOf("att-a") != "" {
			t.Fatal("a replay sent a token")
		}
		w.work()
		first := w.tokenOf("att-a")
		w.work()
		if first == "" || w.tokenOf("att-a") != first {
			t.Fatalf("token %q, then %q", first, w.tokenOf("att-a"))
		}
		rec, err := store.GetWorkerEnrollment(context.Background(), w.ids["wen-a"])
		must(t, err)
		if rec.TokenHash == "" || rec.TokenHash == first || strings.Contains(fmt.Sprint(w.read("att-a")), first) {
			t.Error("the token is stored or shown in plaintext")
		}
		w.pass(enrollmentTokenTTL)
		w.wantDenied("expired token", "sign", w.request("att-a"))
		w.work()
		if status, out := w.asNode("node-1", "sign", w.request("att-a")); status != 200 {
			t.Errorf("sign: %d %v", status, out)
		}
		w.pending("att-b")
		w.node.set(func(n *fakeNode) { n.status = domain.DriveCredentialStopped })
		w.work()
		w.want("att-b", "FAILED")
	})
}

func TestWorkerEnrollment_OnlyTheWorkerPool(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		w := newWorkerEnv(t, store, false)
		w.lease("att-a", time.Hour)
		denied := func(what, caller string) {
			t.Helper()
			status, out := w.begin(caller, beginBody("att-a"))
			w.wantRefused(what, 403, "DELEGATION_DENIED", status, out)
		}
		// The caller needs a rule that names it and the capability.
		denied("administrator", "user:admin")
		denied("holder of *", "service-other")
		denied("bootstrap admin", "boot")
		denied("the agent itself", "example-dev")
		for name, rule := range map[string]string{
			"no rule":               ``,
			"provisioning:delegate": `, {"team": "team-a", "principals": ["agent:service-flow"], "capabilities": ["provisioning:delegate"]}`,
			"wildcard principal":    `, {"team": "team-a", "principals": ["*", "service-*"], "capabilities": ["agent:worker-enroll"]}`,
			"another team":          `, {"team": "team-b", "principals": ["agent:service-flow"], "capabilities": ["agent:worker-enroll"]}`,
		} {
			w.policy.p = parsePolicy(t, rule)
			denied(name, "service-flow")
		}
		if n := w.leases.count(); n != 0 {
			t.Errorf("Flow was asked %d times for callers without the right", n)
		}
		w.policy.p = parsePolicy(t, workerGrant)

		// The agent must be in the pool, on, without a wake spec or admin rights.
		// Each is checked to admit and to sign.
		must(t, store.PutAgentWakeSpec(ctx, &domain.AgentWakeSpec{AgentID: "example-dev", NodeURL: w.nodeURL, NodeID: "node-1"}))
		denied("wake spec", "service-flow")
		must(t, store.DeleteAgentWakeSpec(ctx, "example-dev"))
		sw := func(on bool) {
			step := domain.SwitchOff
			if on {
				step = domain.SwitchOn
			}
			a, err := store.GetAgent(ctx, "example-dev")
			must(t, err)
			a.Switch.Enabled, a.Switch.Step, a.Switch.ChangedAt = on, step, time.Now()
			must(t, store.UpdateAgentSwitch(ctx, "example-dev", &a.Switch))
		}
		sw(false)
		denied("agent switched off", "service-flow")
		sw(true)
		access := func(state domain.AgentAccessState) {
			must(t, store.SetAgentAccess(ctx, "example-dev", domain.AgentAccess{State: state}))
		}
		access(domain.AgentAccessDisabled)
		denied("access disabled", "service-flow")
		access(domain.AgentAccessActive)
		w.privileged("example-dev")
		denied("privileged agent", "service-flow")
		w.policy.p = parsePolicy(t, workerGrant)
		w.eligible("example-dev", false)
		denied("not in the pool", "service-flow")
		w.eligible("example-dev", true)

		w.pending("att-a")
		body := w.request("att-a")
		w.privileged("example-dev")
		w.wantDenied("privileged agent", "sign", body)
		w.policy.p = parsePolicy(t, workerGrant)
		must(t, store.PutAgentWakeSpec(ctx, &domain.AgentWakeSpec{AgentID: "example-dev", NodeURL: w.nodeURL, NodeID: "node-1"}))
		w.wantDenied("wake spec", "sign", body)
		must(t, store.DeleteAgentWakeSpec(ctx, "example-dev"))
		sw(false)
		w.wantDenied("agent switched off", "sign", body)
		sw(true)
		access(domain.AgentAccessDisabled)
		w.wantDenied("access disabled", "sign", body)
		access(domain.AgentAccessActive)
		must(t, store.UpdateAgent(ctx, &domain.Agent{ID: "example-dev", Name: "example-dev", TeamID: "team-b"}))
		w.wantDenied("agent of another team now", "sign", body)
		must(t, store.UpdateAgent(ctx, &domain.Agent{ID: "example-dev", Name: "example-dev", TeamID: "team-a"}))
		if w.ca.count() != 0 {
			t.Errorf("the CA signed %d times", w.ca.count())
		}
		if status, out := w.asNode("node-1", "sign", body); status != 200 {
			t.Errorf("sign: %d %v", status, out)
		}
	})
}

func TestWorkerPoolEligibility(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		w := newWorkerEnv(t, store, false)
		w.newAgent("agt-2")
		w.newAgent("boot")
		set := func(caller, agent string, on bool) (int, map[string]any) {
			return w.call(caller, http.MethodPut, "/v1/agents/"+agent+"/worker-pool-eligibility", obj{"agent_id": agent, "worker_pool_eligible": on})
		}
		// person-1 manages the team's agents, which isn't enough.
		for _, caller := range []string{"user:person-1", "service-flow", "agt-2"} {
			status, out := set(caller, "agt-2", true)
			w.wantRefused(caller, 403, "DELEGATION_DENIED", status, out)
		}
		must(t, store.PutAgentWakeSpec(context.Background(), &domain.AgentWakeSpec{AgentID: "agt-2", NodeURL: w.nodeURL, NodeID: "node-1"}))
		for _, agent := range []string{"agt-2", "boot", "nobody"} {
			status, out := set("user:admin", agent, true)
			w.wantRefused(agent, 403, "DELEGATION_DENIED", status, out)
		}
		w.eligible("agt-2", false) // always possible
		// policy:manage may change the pool, but not add a super-admin.
		must(t, store.DeleteAgentWakeSpec(context.Background(), "agt-2"))
		w.policy.p = parsePolicy(t, `, {"team": "*", "principals": ["user:manager"], "capabilities": ["policy:manage"]}`)
		if status, out := set("user:manager", "agt-2", true); status != 200 {
			t.Errorf("policy:manage: %d %v", status, out)
		}
		status, out := set("user:manager", "boot", true)
		w.wantRefused("policy:manage adding a super-admin", 403, "DELEGATION_DENIED", status, out)
		w.eligible("agt-2", false)
		if status, _ := w.call("user:admin", http.MethodPut, "/v1/agents/agt-2/worker-pool-eligibility", obj{"agent_id": "example-dev", "worker_pool_eligible": true}); status != 400 {
			t.Errorf("another agent in the body: %d", status)
		}
		for agent, want := range map[string]any{"example-dev": true, "agt-2": nil} {
			if status, out := w.call("user:admin", http.MethodGet, "/v1/agents/"+agent+"/worker-pool-eligibility", nil); status != 200 || out["worker_pool_eligible"] != want {
				t.Errorf("%s: %d %v", agent, status, out)
			}
		}
		if status, _ := w.call("service-flow", http.MethodGet, "/v1/agents/agt-2/worker-pool-eligibility", nil); status != 403 {
			t.Errorf("without agent:read: %d", status)
		}
	})
}

// The expiry comes from the lease and Hive's limit, never from the caller.
func TestWorkerEnrollment_Expiry(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		w := newWorkerEnv(t, store, false, func(o *EnrollmentOptions) { o.WorkerCertMaxTTL = 2 * time.Hour })
		for attempt, c := range map[string]struct{ lease, want time.Duration }{
			"att-short": {30 * time.Minute, 30 * time.Minute}, "att-long": {100 * time.Hour, 2 * time.Hour},
		} {
			w.lease(attempt, c.lease)
			body := beginBody(attempt)
			for _, k := range []string{"cert_not_after", "not_after", "expires_at", "lease_expires_at"} {
				body[k] = w.now().Add(1000 * time.Hour).Format(time.RFC3339)
			}
			if status, out := w.begin("service-flow", body); status != 200 {
				t.Fatalf("%s: %d %v", attempt, status, out)
			}
			_, out := w.asNode("node-1", "sign", w.request(attempt))
			want := w.now().Add(c.want).UTC().Format(time.RFC3339)
			if got := out["certificate"].(map[string]any)["not_after"]; got != want {
				t.Errorf("%s ends %v, want %v", attempt, got, want)
			}
		}
	})
}

func TestWorkerEnrollment_BadRequests(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	w := newWorkerEnv(t, store, false)
	w.lease("att-a", time.Hour)
	for _, k := range []string{"idempotency_key", "agent_id", "attempt_id", "lease_generation", "node_id", "secrets_drive_id"} {
		body := beginBody("att-a")
		delete(body, k)
		status, out := w.begin("service-flow", body)
		w.wantRefused("without "+k, 400, "INVALID_CONTEXT", status, out)
	}
	long := beginBody("att-a")
	long["idempotency_key"] = strings.Repeat("k", 129)
	status, out := w.begin("service-flow", long)
	w.wantRefused("long key", 400, "INVALID_CONTEXT", status, out)
	unknown := beginBody("att-a")
	unknown["agent_id"] = "nobody"
	status, out = w.begin("service-flow", unknown)
	w.wantRefused("unknown agent", 403, "DELEGATION_DENIED", status, out)
	if w.leases.count() != 0 {
		t.Error("Flow was asked")
	}
	// A node that Hive can't reach or doesn't know: nothing is admitted.
	w.node.set(func(n *fakeNode) { n.shared = true })
	status, out = w.begin("service-flow", beginBody("att-a"))
	w.wantRefused("node can't enroll", 503, "UNAVAILABLE", status, out)
	w.leases.change("att-a", func(l *domain.WorkerLease) { l.NodeID = "node-9" })
	other := beginBody("att-a")
	other["node_id"] = "node-9"
	status, out = w.begin("service-flow", other)
	w.wantRefused("unknown node", 503, "UNAVAILABLE", status, out)
	w.svc.Leases = nil
	status, out = w.begin("service-flow", beginBody("att-a"))
	w.wantRefused("no Flow", 503, "UNAVAILABLE", status, out)
	if list, err := store.ListOpenWorkerEnrollments(context.Background()); err != nil || len(list) != 0 {
		t.Errorf("admitted %v, %v", list, err)
	}
}

// What fails while cleaning up is tried again until both the CA and the node
// have confirmed, whichever answers first.
func TestWorkerEnrollment_CleanupIsRepeated(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		ctx := context.Background()
		w := newWorkerEnv(t, store, false)
		_, a := w.signed("att-a")
		_, b := w.signed("att-b")
		// att-a: the CA is off. att-b: the node is.
		w.ca.revokeErr = errors.New("off")
		w.retire("att-a")
		w.work()
		w.work()
		if w.node.retired != 1 {
			t.Errorf("the node retired %d times", w.node.retired)
		}
		w.want("att-a", "RETIREMENT_PENDING")
		w.ca.revokeErr = nil
		w.node.set(func(n *fakeNode) { n.off = true })
		w.retire("att-b")
		w.work()
		w.want("att-a", "RETIRED")
		w.want("att-b", "RETIREMENT_PENDING")
		w.node.set(func(n *fakeNode) { n.off, n.retireErr = false, &fakeRemoteError{status: http.StatusConflict} })
		w.work()
		w.want("att-b", "RETIREMENT_PENDING")
		w.node.set(func(n *fakeNode) { n.retireErr = &fakeRemoteError{status: http.StatusNotFound} })
		w.work()
		w.want("att-b", "RETIRED")
		w.wantRevoked(a["cert_serial"], b["cert_serial"])

		// A CA that stays off: the end of the certificate counts instead.
		w.signed("att-c")
		w.ca.revokeErr = errors.New("off")
		w.retire("att-c")
		w.work()
		w.pass(time.Hour + time.Minute)
		w.work()
		w.want("att-c", "RETIREMENT_PENDING")
		w.pass(2 * time.Minute)
		w.work()
		w.want("att-c", "RETIRED")

		// The ID of a removed agent waits for the certificates of its workers.
		must(t, store.DeleteAgent(ctx, "example-dev", domain.Actor{}))
		if err := store.CreateAgent(ctx, &domain.Agent{ID: "example-dev", Name: "again", TeamID: "team-a"}); !errors.Is(err, domain.ErrHasDependencies) {
			t.Errorf("the ID was reused: %v", err)
		}
	})
}

// Run cleans up right after the call, without waiting for the next minute.
func TestWorkerEnrollment_RunRetires(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	w := newWorkerEnv(t, store, false)
	w.signed("att-a")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); w.svc.Run(ctx) }()
	w.retire("att-a")
	deadline := time.Now().Add(10 * time.Second)
	for w.read("att-a")["status"] != workerStatus("RETIRED") {
		if time.Now().After(deadline) {
			t.Fatal("not retired")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

// Without a call Hive retires what has ended.
func TestWorkerEnrollment_EndsByItself(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		w := newWorkerEnv(t, store, false)
		w.signed("att-a")
		w.pending("att-b")
		w.pending("att-c")
		w.leases.change("att-a", func(l *domain.WorkerLease) { l.Active = false })
		w.leases.change("att-b", func(l *domain.WorkerLease) { l.Active = false })
		saved := w.leases.leases
		w.leases.set(func(f *fakeLeases) { f.err = errors.New("off") })
		before := w.leases.count()
		w.work()
		if n := w.leases.count() - before; n != 1 {
			t.Errorf("Flow was asked %d times while it is off", n)
		}
		w.want("att-b", "PENDING")
		w.leases.set(func(f *fakeLeases) { f.err, f.leases = nil, saved })
		w.work()
		w.want("att-a", "ENROLLED") // Flow retires it, or it expires
		w.want("att-b", "RETIRED")
		w.want("att-c", "PENDING")
		w.wantRevoked()
		w.pass(time.Hour + time.Second)
		w.work()
		w.want("att-c", "RETIRED")
		if got := w.read("att-a"); got["status"] == workerStatus("ENROLLED") {
			t.Errorf("expired = %v", got)
		}
	})
}

// Hive hands out exactly what it asked for, and has the rest revoked.
func TestWorkerEnrollment_WrongCertificate(t *testing.T) {
	name := "example-dev." + workerSuffix
	for what, change := range map[string]func(*fakeCA){
		"also serverAuth":  func(c *fakeCA) { c.usages = append(c.usages, x509.ExtKeyUsageServerAuth) },
		"only serverAuth":  func(c *fakeCA) { c.usages = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth} },
		"any usage":        func(c *fakeCA) { c.usages = []x509.ExtKeyUsage{x509.ExtKeyUsageAny} },
		"no usage":         func(c *fakeCA) { c.usages = nil },
		"another SAN":      func(c *fakeCA) { c.names = []string{"other-dev." + workerSuffix} },
		"wildcard SAN":     func(c *fakeCA) { c.names = []string{"*." + workerSuffix} },
		"further SAN":      func(c *fakeCA) { c.names = []string{name, "admin." + workerSuffix} },
		"longer than that": func(c *fakeCA) { c.longer = time.Second },
	} {
		t.Run(what, func(t *testing.T) {
			store, err := openTestStore(t)
			must(t, err)
			t.Cleanup(func() { store.Close() })
			w := newWorkerEnv(t, store, false)
			w.pending("att-a")
			change(w.ca)
			w.wantDenied(what, "sign", w.request("att-a"))
			if got := w.want("att-a", "RETIREMENT_PENDING"); got["cert_sha256"] != nil || got["detail"] == nil {
				t.Errorf("enrollment = %v", got)
			}
			w.work()
			w.wantRevoked("0a1b")
			w.want("att-a", "RETIRED")
		})
	}
	t.Run("another key", func(t *testing.T) {
		store, err := openTestStore(t)
		must(t, err)
		t.Cleanup(func() { store.Close() })
		w := newWorkerEnv(t, store, false)
		w.pending("att-a")
		w.ca.otherKey = &testKey(t).PublicKey
		if status, out := w.asNode("node-1", "sign", w.request("att-a")); status != 200 || out["status"] != "AGENT_ENROLLMENT_STATUS_UNKNOWN_OUTCOME" || out["certificate"] != nil {
			t.Fatalf("sign: %d %v", status, out)
		}
		w.retire("att-a")
		w.work()
		w.wantRevoked() // it may be somebody else's
		w.want("att-a", "RETIREMENT_PENDING")
	})
}

// A crash between the request to the CA and its record.
func TestWorkerEnrollment_LostAnswer(t *testing.T) {
	for _, lookup := range []bool{false, true} {
		t.Run(fmt.Sprintf("lookup %v", lookup), func(t *testing.T) {
			forEachTestStore(t, func(t *testing.T, store domain.Store) {
				ctx := context.Background()
				w := newWorkerEnv(t, store, lookup)
				w.pending("att-a")
				body := w.request("att-a")
				_, sg, dispatch, err := store.BeginWorkerSigning(ctx, domain.WorkerSigningClaim{
					OperationID: "ca-op-1", EnrollmentID: w.ids["wen-a"], NodeID: "node-1", AgentID: "example-dev", DriveID: "drv-a", CSRFingerprint: body["csr_fingerprint"].(string),
					TokenHash: hashToken(w.tokenOf("att-a")), MaxNotAfter: w.now().Add(time.Hour), Now: w.now(), Lease: signingLease,
				})
				must(t, err)
				if !dispatch {
					t.Fatal("nothing to sign")
				}
				_, err = w.ca.SignCSR(ctx, domain.CSRSigning{OperationID: sg.OperationID, CSRPEM: body["csr_pem"].(string), CommonName: "example-dev." + workerSuffix, DNSNames: []string{"example-dev." + workerSuffix}, NotAfter: sg.MaxNotAfter})
				must(t, err)
				status, out := w.asNode("node-1", "sign", body)
				w.wantRefused("while it may still sign", 409, "OPERATION_IN_PROGRESS", status, out)
				w.work()
				w.want("att-a", "PENDING")
				w.pass(signingLease)
				w.work()
				if lookup {
					// The certificate is known now, and nobody got it.
					w.wantRevoked("0a1b")
					w.want("att-a", "RETIRED")
					return
				}
				w.want("att-a", "UNKNOWN_OUTCOME")
				if _, out := w.asNode("node-1", "sign", body); out["status"] != "AGENT_ENROLLMENT_STATUS_UNKNOWN_OUTCOME" {
					t.Errorf("same request = %v", out)
				}
				w.retire("att-a")
				w.work()
				w.want("att-a", "RETIREMENT_PENDING")
				w.pass(time.Hour + enrollmentSkew)
				w.work()
				w.want("att-a", "RETIRED")
				if w.ca.count() != 1 {
					t.Errorf("the CA signed %d times", w.ca.count())
				}
			})
		})
	}
}

// Persistent agents and workers don't get in each other's way.
func TestWorkerEnrollment_PersistentUntouched(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		w := newWorkerEnv(t, store, false)
		w.policy.p = parsePolicy(t, workerGrant)
		w.ready()
		w.enroll("k-enr")
		w.refused(409, "RESOURCE_IN_USE", "agents/agt-1/enrollment", w.enrollBody("k-second"))
		w.signed("att-a")
		// Neither kind of route finds the other kind.
		status, out := w.call("service-flow", http.MethodPost, "/v1/worker-enrollments/enr-1/status", obj{"enrollment_id": "enr-1"})
		w.wantRefused("persistent enrollment", 403, "DELEGATION_DENIED", status, out)
		w.refused(403, "DELEGATION_DENIED", "enrollments/"+w.ids["wen-a"]+"/revoke", obj{"idempotency_key": "k", "enrollment_id": "wen-a"})
		w.refused(400, "INVALID_CONTEXT", "agents/example-dev/enrollment", obj{"idempotency_key": "k-w", "agent_id": "example-dev", "secrets_drive_id": "drv-a"})
	})
}
