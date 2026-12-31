// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/client"
	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// authzVectors is Proto's contract-tests/hive_authz_invalidation.json without
// the part about consumers.
type authzVectors struct {
	OwnerLend struct {
		Principals []struct {
			ID, Kind, Access string
			DeviceUse        bool `json:"device_use"`
		}
		Grants []struct{ Owner, Kind, Serial, Agent string }
		Checks []struct {
			ID     string
			Caller *struct {
				Type, Principal string
				Capabilities    []string
			}
			Body   json.RawMessage
			Status int
			Answer json.RawMessage
		}
	} `json:"owner_lend"`
	Feed []struct {
		ID, Epoch      string
		DroppedThrough uint64 `json:"dropped_through,string"`
		Current        uint64 `json:"current,string"`
		Events         []json.RawMessage
		Query          json.RawMessage
		Live           []json.RawMessage
		Delivers       []json.RawMessage
	}
}

func loadAuthzVectors(t *testing.T) (v authzVectors) {
	t.Helper()
	raw, err := os.ReadFile("testdata/hive_authz_invalidation.json")
	must(t, err)
	must(t, json.Unmarshal(raw, &v))
	if len(v.OwnerLend.Checks) == 0 || len(v.Feed) == 0 {
		t.Fatal("no vectors")
	}
	return v
}

// unspecifiedAccessStore reads the access of one agent as neither active nor
// disabled, which the database can't hold.
type unspecifiedAccessStore struct {
	domain.Store
	agentID string
}

func (s unspecifiedAccessStore) GetAgent(ctx context.Context, id string) (*domain.Agent, error) {
	a, err := s.Store.GetAgent(ctx, id)
	if err == nil && id == s.agentID {
		a.Access.State = ""
	}
	return a, err
}

func TestOwnerLendVectors(t *testing.T) {
	v := loadAuthzVectors(t).OwnerLend
	forEachTestStore(t, func(t *testing.T, base domain.Store) {
		ctx := context.Background()
		e := newDBPolicyEnvOn(t, unspecifiedAccessStore{base, "agt_unspecified"}, []string{"root-admin"})
		must(t, base.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "users", Team: "*", Principals: []string{"u-1"}, Capabilities: []string{"device:use"}}))
		for _, p := range v.Principals {
			if p.Kind == "user" {
				must(t, base.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: p.ID}))
				continue
			}
			must(t, base.CreateAgent(ctx, &domain.Agent{ID: p.ID, Name: p.ID, TeamID: e.teamA.ID}))
			if p.DeviceUse {
				must(t, base.CreatePolicyRule(ctx, &domain.PolicyRule{ID: "use-" + p.ID, Team: "self", Principals: []string{p.ID}, Capabilities: []string{"device:use"}}))
			}
			if p.Access == "AGENT_ACCESS_STATE_DISABLED" {
				must(t, base.SetAgentAccess(ctx, p.ID, domain.AgentAccess{State: domain.AgentAccessDisabled}))
			}
		}
		for _, g := range v.Grants {
			must(t, base.ReplaceDeviceGrants(ctx, domain.DeviceRef{Owner: g.Owner, Kind: g.Kind, Serial: g.Serial}, []domain.DeviceGrant{{AgentID: g.Agent}}))
		}
		grants := func() (n int) {
			all, err := base.ListOwnerDeviceGrants(ctx, "u-1")
			must(t, err)
			for _, d := range all {
				n += len(d.Grants)
			}
			return n
		}
		had := grants()
		for _, c := range v.Checks {
			t.Run(c.ID, func(t *testing.T) {
				token := ""
				if c.Caller != nil {
					token = "caller"
					method := map[string]string{"service": "mtls", "agent": "mtls", "user": hiveauth.AuthMethodOIDC}[c.Caller.Type]
					e.tokens[token] = hiveauth.Identity{Subject: c.Caller.Principal, Username: c.Caller.Principal, AuthMethod: method}
					for i, capability := range c.Caller.Capabilities {
						team := "*"
						if name, ok := strings.CutSuffix(capability, "@team"); ok {
							capability, team = name, "team-a"
						}
						// Written past the REST API: the check has to notice.
						id := fmt.Sprint("caller-", i)
						must(t, base.CreatePolicyRule(ctx, &domain.PolicyRule{ID: id, Team: team, Principals: []string{c.Caller.Principal}, Capabilities: []string{capability}}))
						defer func() { must(t, base.DeletePolicyRule(ctx, id)) }()
					}
				}
				out := e.expect(c.Status, http.MethodPost, "/v1/authz/check", token, c.Body)
				if c.Answer == nil {
					return
				}
				var got, want hivev1.CheckAuthzResponse
				var body struct {
					Allowed bool
					Reason  string
				}
				must(t, json.Unmarshal(out, &body))
				got.Allowed, got.Reason = body.Allowed, body.Reason
				must(t, wire.Unmarshal(c.Answer, &want))
				if !proto.Equal(&got, &want) {
					t.Errorf("answer %s, want %s", out, c.Answer)
				}
			})
		}
		if n := grants(); n != had {
			t.Errorf("%d standing grants, had %d", n, had)
		}
	})
}

func TestOwnerLend_RefusesPeopleAndAgentsWithEverything(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		e.tokens["svc-tok"] = hiveauth.Identity{Subject: "svc", Username: "svc", AuthMethod: hiveauth.AuthMethodAPIKey}
		e.tokens["scoped-tok"] = hiveauth.Identity{Subject: "svc", Username: "svc", AuthMethod: hiveauth.AuthMethodAPIKey, Scopes: []string{"task:read"}}
		// An API key may carry the name of an agent instead of its ID.
		e.tokens["named-tok"] = hiveauth.Identity{Subject: e.agentA.Name, Username: e.agentA.Name, AuthMethod: hiveauth.AuthMethodAPIKey}
		e.grant("svc", "*", "authz:check")
		for _, p := range []string{e.agentA.ID, e.agentA.Name, "carol"} {
			e.grant(p, "*", "*")
		}
		e.grant(e.opsName, "team-a", "device:use")
		body := func(principal string) map[string]any {
			return map[string]any{"capability": "device:use", "owner_lend": true, "principal": principal, "resource": carolDevice()}
		}
		for _, token := range []string{"root-tok", "carol-tok", "agent-tok", "named-tok", "ops-tok", "scoped-tok"} {
			e.expect(http.StatusForbidden, http.MethodPost, "/v1/authz/check", token, body(e.opsName))
			e.expect(http.StatusForbidden, http.MethodGet, "/v1/authz/invalidations/stream", token, nil)
		}
		e.expect(http.StatusUnauthorized, http.MethodGet, "/v1/authz/invalidations/stream", "", nil)
		e.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/authz/invalidations/stream?after_seq=-1", "svc-tok", nil)

		for principal, want := range map[string]string{
			e.opsName: ReasonOwnerLend, "agent:" + e.opsName: ReasonOwnerLend,
			"nobody": ReasonUnknownPrincipal, "user:" + e.opsName: ReasonUnknownPrincipal,
		} {
			if allowed, reason := e.authzCheck("svc-tok", body(principal)); reason != want || allowed != (want == ReasonOwnerLend) {
				t.Errorf("%s = %v, %q, want %q", principal, allowed, reason, want)
			}
		}
		// The owner gets nothing for being the owner.
		must(t, store.UpsertOIDCPrincipal(context.Background(), &domain.OIDCPrincipal{Subject: "sub-carol"}))
		if allowed, reason := e.authzCheck("svc-tok", body("sub-carol")); allowed || reason != ReasonMissingCapability {
			t.Errorf("owner = %v, %q", allowed, reason)
		}
		e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/authz/check", "svc-tok", body("user:svc"))
	})
}

// lockedTokens is a validator whose tokens can be revoked while it is used.
type lockedTokens struct {
	mu  sync.Mutex
	ids mapTokenValidator
}

func (l *lockedTokens) Validate(ctx context.Context, token string) (hiveauth.Identity, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ids.Validate(ctx, token)
}

func (l *lockedTokens) revoke(token string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.ids, token)
}

type streamEnv struct {
	*dbPolicyEnv
	tokens *lockedTokens
	http   *httptest.Server
}

// newStreamEnv serves store over HTTP with short timeouts, as a stream must
// outlive them, to the service svc.
func newStreamEnv(t *testing.T, store domain.Store) *streamEnv {
	t.Helper()
	e := &streamEnv{dbPolicyEnv: newDBPolicyEnvOn(t, store, []string{"root-admin"})}
	e.tokens = &lockedTokens{ids: e.dbPolicyEnv.tokens}
	e.tokens.ids["svc-tok"] = hiveauth.Identity{Subject: "svc", Username: "svc", AuthMethod: "mtls"}
	health := NewHealthService()
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"}, Health: health, Store: store,
		Provisioning: NewProvisioningService(store, health, 10), streamCheck: 50 * time.Millisecond,
	})
	e.http = httptest.NewUnstartedServer(nil)
	e.http.Config = e.srv
	e.srv.ReadTimeout, e.srv.WriteTimeout = 300*time.Millisecond, 300*time.Millisecond
	e.http.Start()
	t.Cleanup(e.http.Close)
	must(t, store.CreatePolicyRule(context.Background(), &domain.PolicyRule{ID: "svc", Team: "*", Principals: []string{"svc"}, Capabilities: []string{"authz:check"}}))
	return e
}

func (e *streamEnv) watch(epoch string, after uint64) *client.AuthzInvalidationStream {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	e.t.Cleanup(cancel)
	s, err := client.New(e.http.URL, "svc-tok").WatchAuthzInvalidations(ctx, &hivev1.StreamAuthzInvalidationsRequest{Epoch: epoch, AfterSeq: after})
	must(e.t, err)
	e.t.Cleanup(func() { _ = s.Close() })
	return s
}

func nextInvalidation(t *testing.T, s *client.AuthzInvalidationStream) *hivev1.AuthzInvalidationEvent {
	t.Helper()
	ev, err := s.Next()
	must(t, err)
	if ev.GetOccurredAt() == nil {
		t.Errorf("no occurred_at: %v", ev)
	}
	return ev
}

func wantGap(t *testing.T, ev *hivev1.AuthzInvalidationEvent, epoch string, high uint64) {
	t.Helper()
	if ev.GetKind() != hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_GAP || ev.GetSeq() != 0 || ev.GetEpoch() != epoch || ev.GetHighWaterSeq() != high {
		t.Fatalf("got %v, want a gap through %d of %s", ev, high, epoch)
	}
}

// feedStore is an invalidation log in memory.
type feedStore struct {
	domain.Store
	mu   sync.Mutex
	page domain.AuthzInvalidationPage
	wake chan struct{}
}

func (s *feedStore) WatchAuthzInvalidations() (<-chan struct{}, func()) { return s.wake, func() {} }

func (s *feedStore) ReadAuthzInvalidations(_ context.Context, after uint64, limit int) (*domain.AuthzInvalidationPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.page
	p.Events = nil
	for _, e := range s.page.Events {
		if e.Seq > after && len(p.Events) < limit {
			p.Events = append(p.Events, e)
		}
	}
	return &p, nil
}

func (s *feedStore) add(t *testing.T, raw json.RawMessage) {
	t.Helper()
	var ev hivev1.AuthzInvalidationEvent
	must(t, wire.Unmarshal(raw, &ev))
	kind := map[hivev1.AuthzInvalidationKind]domain.AuthzInvalidationKind{
		hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_DEVICE_GRANT:    domain.InvalidateDeviceGrant,
		hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_AGENT_ACCESS:    domain.InvalidateAgentAccess,
		hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_TEAM_MEMBERSHIP: domain.InvalidateTeamMembership,
		hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_POLICY:          domain.InvalidatePolicy,
	}[ev.GetKind()]
	if kind == "" {
		t.Fatalf("event %v", &ev)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.page.Events = append(s.page.Events, domain.AuthzInvalidation{
		Seq: ev.GetSeq(), OccurredAt: ev.GetOccurredAt().AsTime(), Kind: kind, AgentID: ev.GetAgentId(), TeamID: ev.GetTeamId(),
		Device: domain.DeviceRef{Owner: ev.GetOwner(), Kind: ev.GetDeviceKind(), Serial: ev.GetDeviceSerial()},
	})
	s.page.LastSeq = max(s.page.LastSeq, ev.GetSeq())
}

func TestAuthzInvalidationFeedVectors(t *testing.T) {
	for _, c := range loadAuthzVectors(t).Feed {
		t.Run(c.ID, func(t *testing.T) {
			base, err := openTestStore(t)
			must(t, err)
			t.Cleanup(func() { base.Close() })
			store := &feedStore{Store: base, wake: make(chan struct{}, 1)}
			for _, raw := range c.Events {
				store.add(t, raw)
			}
			store.page.Epoch, store.page.LastSeq, store.page.DroppedThrough = c.Epoch, c.Current, c.DroppedThrough
			var q hivev1.StreamAuthzInvalidationsRequest
			must(t, wire.Unmarshal(c.Query, &q))
			s := newStreamEnv(t, store).watch(q.GetEpoch(), q.GetAfterSeq())
			for i, raw := range c.Delivers {
				if i == len(c.Delivers)-len(c.Live) {
					for _, l := range c.Live {
						store.add(t, l)
					}
					store.wake <- struct{}{}
				}
				var want hivev1.AuthzInvalidationEvent
				must(t, wire.Unmarshal(raw, &want))
				got := nextInvalidation(t, s)
				if want.GetKind() == hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_GAP {
					got.OccurredAt = want.GetOccurredAt() // when it was sent
				}
				if !proto.Equal(got, &want) {
					t.Errorf("event %d = %v, want %v", i, got, &want)
				}
			}
		})
	}
}

// Changes made over REST reach an open stream, and by then the check has them.
func TestAuthzInvalidationStream_Live(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newStreamEnv(t, store)
		s := e.watch("", 0)
		first := nextInvalidation(t, s)
		epoch, seq := first.GetEpoch(), first.GetHighWaterSeq()
		wantGap(t, first, epoch, seq)
		time.Sleep(700 * time.Millisecond) // past the server's timeouts

		const (
			device = hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_DEVICE_GRANT
			access = hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_AGENT_ACCESS
			team   = hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_TEAM_MEMBERSHIP
			pol    = hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_POLICY
		)
		agent := e.agentA.ID
		check := func(want string) {
			t.Helper()
			if _, reason := e.authzCheck("svc-tok", map[string]any{"capability": "device:use", "principal": agent, "resource": carolDevice()}); reason != want {
				t.Errorf("check = %q, want %q", reason, want)
			}
		}
		// Owner-lend goes by the policy, so it shows whether the cache is fresh.
		checkLend := func(want string) {
			t.Helper()
			if _, reason := e.authzCheck("svc-tok", map[string]any{"capability": "device:use", "owner_lend": true, "principal": agent, "resource": carolDevice()}); reason != want {
				t.Errorf("owner-lend check = %q, want %q", reason, want)
			}
		}
		expect := func(kind hivev1.AuthzInvalidationKind, set *hivev1.AuthzInvalidationEvent) {
			t.Helper()
			got := nextInvalidation(t, s)
			seq++
			set.Epoch, set.Seq, set.Kind, set.OccurredAt = epoch, seq, kind, got.GetOccurredAt()
			if !proto.Equal(got, set) {
				t.Fatalf("got %v, want %v", got, set)
			}
		}
		carols := func() *hivev1.AuthzInvalidationEvent {
			return &hivev1.AuthzInvalidationEvent{Owner: "sub-carol", DeviceKind: "android", DeviceSerial: "R58M123"}
		}

		// Written past this server, so its policy cache is stale.
		must(t, store.CreatePolicyRule(context.Background(), &domain.PolicyRule{ID: "use", Team: "self", Principals: []string{agent}, Capabilities: []string{"device:use"}}))
		expect(pol, &hivev1.AuthzInvalidationEvent{})
		checkLend(ReasonOwnerLend)
		check(ReasonNotGranted)
		e.expect(http.StatusOK, http.MethodPut, deviceGrantsPath, "carol-tok", map[string]any{"grants": []map[string]string{{"kind": "agent", "id": agent}}})
		expect(device, carols())
		check(ReasonGrantedAgent)
		must(t, store.SetAgentAccess(context.Background(), agent, domain.AgentAccess{State: domain.AgentAccessDisabled}))
		expect(access, &hivev1.AuthzInvalidationEvent{AgentId: agent})
		check(ReasonMissingCapability)
		must(t, store.SetAgentAccess(context.Background(), agent, domain.AgentAccess{State: domain.AgentAccessActive}))
		expect(access, &hivev1.AuthzInvalidationEvent{AgentId: agent})
		e.expect(http.StatusNoContent, http.MethodDelete, deviceGrantsPath, "carol-tok", nil)
		expect(device, carols())
		check(ReasonNotGranted)
		must(t, store.CreateTeam(context.Background(), &domain.Team{ID: "tm-b", Name: "team-b"}))
		a, err := store.GetAgent(context.Background(), agent)
		must(t, err)
		a.TeamID = "tm-b"
		must(t, store.UpdateAgent(context.Background(), a))
		expect(team, &hivev1.AuthzInvalidationEvent{AgentId: agent, TeamId: e.teamA.ID})
		expect(team, &hivev1.AuthzInvalidationEvent{AgentId: agent, TeamId: "tm-b"})
		must(t, store.DeletePolicyRule(context.Background(), "use"))
		expect(pol, &hivev1.AuthzInvalidationEvent{})
		checkLend(ReasonMissingCapability)
		check(ReasonNotGranted)

		// Resuming, and positions that Hive can't go on from.
		resumed := e.watch(epoch, seq-1)
		if got := nextInvalidation(t, resumed); got.GetSeq() != seq {
			t.Errorf("resumed with %v, want seq %d", got, seq)
		}
		wantGap(t, nextInvalidation(t, e.watch(epoch, seq+1)), epoch, seq)
		wantGap(t, nextInvalidation(t, e.watch("another", seq-1)), epoch, seq)
	})
}

// A stream that connects while changes are committed gets each exactly once.
func TestAuthzInvalidationStream_ReplayToLive(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newStreamEnv(t, store)
		p, err := store.ReadAuthzInvalidations(context.Background(), 0, 1)
		must(t, err)
		const writers, each, watchers = 4, 25, 4
		var wg sync.WaitGroup
		for w := range writers {
			wg.Go(func() {
				for i := range each {
					d := domain.DeviceRef{Owner: "sub-carol", Kind: "usb", Serial: fmt.Sprint(w, "-", i)}
					if err := store.ReplaceDeviceGrants(context.Background(), d, nil); err != nil {
						t.Error(err)
					}
				}
			})
		}
		for range watchers {
			s := e.watch(p.Epoch, p.LastSeq)
			wg.Go(func() {
				seen := map[string]bool{}
				for want := p.LastSeq + 1; want <= p.LastSeq+writers*each; want++ {
					ev, err := s.Next()
					if err != nil || ev.GetSeq() != want || seen[ev.GetDeviceSerial()] {
						t.Errorf("got %v, %v, want seq %d", ev, err, want)
						return
					}
					seen[ev.GetDeviceSerial()] = true
				}
			})
		}
		wg.Wait()
	})
}

// The stream ends once the caller may no longer have it.
func TestAuthzInvalidationStream_Ends(t *testing.T) {
	for name, end := range map[string]func(e *streamEnv) error{
		"capability":  func(e *streamEnv) error { return e.store.DeletePolicyRule(context.Background(), "svc") },
		"credentials": func(e *streamEnv) error { e.tokens.revoke("svc-tok"); return nil },
		"became an agent": func(e *streamEnv) error {
			return e.store.CreateAgent(context.Background(), &domain.Agent{ID: "svc", Name: "svc", TeamID: e.teamA.ID})
		},
		"shutdown": func(e *streamEnv) error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return e.srv.Shutdown(ctx)
		},
	} {
		t.Run(name, func(t *testing.T) {
			store, err := openTestStore(t)
			must(t, err)
			t.Cleanup(func() { store.Close() })
			e := newStreamEnv(t, store)
			s := e.watch("", 0)
			nextInvalidation(t, s)
			must(t, end(e))
			if ev, err := s.Next(); !errors.Is(err, io.EOF) {
				t.Errorf("got %v, %v, want the end of the stream", ev, err)
			}
		})
	}
}

func TestAuthzInvalidationStream_Headers(t *testing.T) {
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	e := newStreamEnv(t, store)
	req, err := http.NewRequest(http.MethodGet, e.http.URL+"/v1/authz/invalidations/stream", nil)
	must(t, err)
	req.Header.Set("Authorization", "Bearer svc-tok")
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer res.Body.Close()
	if ct, cc := res.Header.Get("Content-Type"), res.Header.Get("Cache-Control"); res.StatusCode != http.StatusOK || ct != "text/event-stream" || cc != "private, no-store" {
		t.Errorf("%d, %q, %q", res.StatusCode, ct, cc)
	}
	buf, text := make([]byte, 1024), ""
	for !strings.Contains(text, ": keepalive\n\n") {
		n, err := res.Body.Read(buf)
		must(t, err)
		text += string(buf[:n])
	}
	if lines := strings.Split(text, "\n"); !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "data: {") }) {
		t.Errorf("no event in %q", text)
	}
}
