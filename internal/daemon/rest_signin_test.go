// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const restSignInKey = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"

// setSignInClock pins the sign-in clock for the test.
func setSignInClock(t *testing.T, at *time.Time) {
	t.Helper()
	prev := signInNow
	signInNow = func() time.Time { return *at }
	t.Cleanup(func() { signInNow = prev })
}

type signInEnv struct {
	*dbPolicyEnv
	now *time.Time
}

func newSignInEnv(t *testing.T) *signInEnv {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	now := time.Now().UTC().Truncate(time.Second)
	setSignInClock(t, &now)
	e.tokens["keeper-a-tok"] = hiveauth.Identity{Subject: "keeper-a", Username: "keeper-a", AuthMethod: "mtls"}
	e.tokens["keeper-b-tok"] = hiveauth.Identity{Subject: "keeper-b", Username: "keeper-b", AuthMethod: "mtls"}
	e.tokens["keeper-a-key-tok"] = hiveauth.Identity{Subject: "keeper-a", Username: "keeper-a", AuthMethod: "api_key", Scopes: []string{"account:keep"}}
	e.tokens["keeper-a-other-key-tok"] = hiveauth.Identity{Subject: "keeper-a", Username: "keeper-a", AuthMethod: "api_key", Scopes: []string{"memory:read"}}
	root := "root-tok"
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "gpt-a", "kind": "openai-chatgpt", "credential_ref": "gpt-a", "keeper": "keeper-a"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "gpt-b", "kind": "openai-chatgpt", "credential_ref": "gpt-b", "keeper": "keeper-b"})
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "claude", "kind": "claude-acp", "credential_ref": "claude"})
	return &signInEnv{dbPolicyEnv: e, now: &now}
}

func (e *signInEnv) request(id string, over map[string]any) map[string]any {
	r := map[string]any{"version": 1, "request_id": id, "account_id": "gpt-a", "public_key": restSignInKey,
		"host_id": "urn:uuid:host-a", "expires_at": e.now.Add(24 * time.Hour)}
	for k, v := range over {
		r[k] = v
	}
	return r
}

func (e *signInEnv) state(account string) signInResponse {
	e.t.Helper()
	return decodeJSON[signInResponse](e.t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts/"+account+"/sign-in", "root-tok", nil))
}

func (e *signInEnv) sealed(token string, want int) signInSealedBody {
	e.t.Helper()
	raw := e.expect(want, http.MethodGet, "/v1/catalog/accounts/gpt-a/sign-in/sealed", token, nil)
	if want != http.StatusOK {
		return signInSealedBody{}
	}
	return decodeJSON[signInSealedBody](e.t, raw)
}

const sealedA = "c2VhbGVkLWZvci1h"

func TestSignIn_KeeperAuthorization(t *testing.T) {
	e := newSignInEnv(t)
	base := "/v1/catalog/accounts/gpt-a/sign-in"

	// The keeper is an admin-only account field, on its kind only.
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "c2", "kind": "claude-acp", "credential_ref": "c2", "keeper": "keeper-a"})
	e.expect(http.StatusForbidden, http.MethodPatch, "/v1/catalog/accounts/gpt-a", "keeper-a-tok", map[string]any{"keeper": "keeper-b"})
	if raw := string(e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts/gpt-a", "root-tok", nil)); !strings.Contains(raw, `"keeper":"keeper-a"`) {
		t.Errorf("admin account view lacks keeper: %s", raw)
	}

	// Keeper of A cannot act on B, unknown accounts or other kinds.
	e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.request("r1", nil))
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/catalog/accounts/gpt-b/sign-in/request", "keeper-a-tok",
		e.request("r1", map[string]any{"account_id": "gpt-b"}))
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/gpt-b/sign-in/sealed", "keeper-a-tok", nil)
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/catalog/accounts/gpt-b/sign-in/state", "keeper-a-tok",
		map[string]any{"state": "connected", "connected": true})
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/nope/sign-in/sealed", "keeper-a-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/claude/sign-in/sealed", "keeper-a-tok", nil)

	// The keeper gets no other access, not even the app calls.
	e.expect(http.StatusForbidden, http.MethodGet, base, "keeper-a-tok", nil)
	e.expect(http.StatusForbidden, http.MethodPost, base+"/sealed", "keeper-a-tok", map[string]any{"request_id": "r1", "sealed": sealedA})
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts", "keeper-a-tok", nil)

	// A scoped API key needs account:keep.
	e.expect(http.StatusForbidden, http.MethodGet, base+"/sealed", "keeper-a-other-key-tok", nil)
	e.sealed("keeper-a-key-tok", http.StatusNoContent)

	// The app delivers; a non-keeper admin cannot read the encrypted data.
	e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r1", "sealed": sealedA})
	e.expect(http.StatusForbidden, http.MethodGet, base+"/sealed", "root-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, base+"/sealed", "keeper-b-tok", nil)
	if raw := string(e.expect(http.StatusOK, http.MethodGet, base, "root-tok", nil)); strings.Contains(raw, sealedA) {
		t.Errorf("app view leaks the encrypted data: %s", raw)
	}
	if got := e.sealed("keeper-a-key-tok", http.StatusOK); got.Sealed != sealedA || got.RequestID != "r1" {
		t.Errorf("keeper sealed = %+v", got)
	}

	// Accounts of other kinds have no sign-in.
	e.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/catalog/accounts/claude/sign-in", "root-tok", nil)
	e.expect(http.StatusNotFound, http.MethodGet, "/v1/catalog/accounts/nope/sign-in", "root-tok", nil)
}

func TestSignIn_Flow(t *testing.T) {
	e := newSignInEnv(t)
	base := "/v1/catalog/accounts/gpt-a/sign-in"
	k, root := "keeper-a-tok", "root-tok"

	// No sign-in yet: no request, the button stays disabled.
	if s := e.state("gpt-a"); s.State != domain.SignInStateSignInRequired || s.Request != nil || s.UpdatedAt != nil || s.Connected {
		t.Fatalf("initial state = %+v", s)
	}
	e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r1", "sealed": sealedA})

	// Request validation.
	for name, over := range map[string]map[string]any{
		"account_id":    {"account_id": "gpt-b"},
		"public_key":    {"public_key": "ssh-ed25519 AAAA"},
		"expired":       {"expires_at": e.now.Add(-time.Minute)},
		"over 48 hours": {"expires_at": e.now.Add(49 * time.Hour)},
	} {
		if code, out := e.do(http.MethodPut, base+"/request", k, e.request("r1", over)); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: PUT request = %d (%s)", name, code, out)
		}
	}
	e.expect(http.StatusOK, http.MethodPut, base+"/request", k,
		e.request("r1", map[string]any{"client_id": "app_1", "subject": "user-1"}))
	s := e.state("gpt-a")
	if s.Request == nil || s.Request.RequestID != "r1" || s.Request.PublicKey != restSignInKey || s.Request.Subject != "user-1" || s.UpdatedAt == nil {
		t.Fatalf("state with request = %+v", s)
	}

	// Wrong request, bad content, then a delivery and a repeated one.
	e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r0", "sealed": sealedA})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r1", "sealed": "not base64!"})
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, base+"/sealed", root,
		map[string]any{"request_id": "r1", "sealed": strings.Repeat("A", 87388)})
	out := decodeJSON[signInResponse](t, e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", root,
		map[string]any{"request_id": "r1", "sealed": sealedA}))
	if out.State != domain.SignInStateWaitingForReceiver || out.Connected {
		t.Fatalf("after delivery = %+v", out)
	}
	e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r1", "sealed": sealedA})

	// Reading does not delete.
	e.sealed(k, http.StatusOK)
	e.sealed(k, http.StatusOK)

	// After 10 minutes the delivery is gone and the same request is retried.
	*e.now = e.now.Add(domain.SignInDeliveryTTL + time.Second)
	e.sealed(k, http.StatusNoContent)
	if s := e.state("gpt-a"); s.State != domain.SignInStateSignInRequired || s.Request == nil {
		t.Fatalf("after expiry = %+v", s)
	}
	e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r1", "sealed": sealedA})

	// A replaced request drops the delivery; a late report for r1 leaves r2 alone.
	e.expect(http.StatusOK, http.MethodPut, base+"/request", k, e.request("r2", nil))
	e.sealed(k, http.StatusNoContent)
	e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r1", "sealed": sealedA})
	e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r2", "sealed": sealedA})
	e.expect(http.StatusOK, http.MethodPut, base+"/state", k,
		map[string]any{"state": "failed", "connected": false, "reason": "late", "request_id": "r1"})
	if s := e.state("gpt-a"); s.Request == nil || s.Request.RequestID != "r2" || s.State != domain.SignInStateWaitingForReceiver {
		t.Fatalf("late report touched the new request: %+v", s)
	}
	e.sealed(k, http.StatusOK)

	// The report closes the request and deletes the encrypted data.
	e.expect(http.StatusOK, http.MethodPut, base+"/state", k, map[string]any{"state": "connected", "connected": true, "request_id": "r2"})
	e.sealed(k, http.StatusNoContent)
	if s := e.state("gpt-a"); s.State != domain.SignInStateConnected || !s.Connected || s.Request != nil {
		t.Fatalf("after report = %+v", s)
	}
	e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r2", "sealed": sealedA})

	// A failed second sign-in keeps connected.
	e.expect(http.StatusOK, http.MethodPut, base+"/request", k, e.request("r3", nil))
	e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r3", "sealed": sealedA})
	e.expect(http.StatusOK, http.MethodPut, base+"/state", k,
		map[string]any{"state": "failed", "connected": true, "reason": "another ChatGPT account", "request_id": "r3"})
	if s := e.state("gpt-a"); s.State != domain.SignInStateFailed || !s.Connected || s.Reason != "another ChatGPT account" {
		t.Fatalf("after failed sign-in = %+v", s)
	}
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, base+"/state", k, map[string]any{"state": "waiting_for_receiver"})

	// An expired request takes no delivery and is not shown.
	e.expect(http.StatusOK, http.MethodPut, base+"/request", k, e.request("r4", map[string]any{"expires_at": e.now.Add(time.Hour)}))
	*e.now = e.now.Add(2 * time.Hour)
	e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": "r4", "sealed": sealedA})
	if s := e.state("gpt-a"); s.Request != nil {
		t.Fatalf("expired request shown: %+v", s.Request)
	}
}

func TestSignIn_EncryptedDataRemoval(t *testing.T) {
	e := newSignInEnv(t)
	ctx := context.Background()
	base := "/v1/catalog/accounts/gpt-a/sign-in"
	k, root := "keeper-a-tok", "root-tok"
	deliver := func(id string) {
		t.Helper()
		e.expect(http.StatusOK, http.MethodPut, base+"/request", k, e.request(id, nil))
		e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", root, map[string]any{"request_id": id, "sealed": sealedA})
	}

	// The sweeper deletes an uncollected delivery after 10 minutes.
	deliver("r1")
	sweeper := NewSweeperService(e.store)
	if n, err := sweeper.SweepSignInDeliveries(ctx); err != nil || n != 0 {
		t.Fatalf("early sweep = %d, %v", n, err)
	}
	if _, err := e.store.UpdateAccountSignIn(ctx, "gpt-a", func(si *domain.AccountSignIn) error {
		si.Delivery.DeliveredAt = time.Now().UTC().Add(-domain.SignInDeliveryTTL - time.Second)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := sweeper.SweepSignInDeliveries(ctx); err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v", n, err)
	}
	if si, err := e.store.GetAccountSignIn(ctx, "gpt-a"); err != nil || si.Delivery != nil || si.Request == nil {
		t.Fatalf("after sweep = %+v, %v", si, err)
	}

	// A new keeper deletes the sign-in; so does a new kind.
	deliver("r2")
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/gpt-a", root, map[string]any{"keeper": "keeper-b"})
	if _, err := e.store.GetAccountSignIn(ctx, "gpt-a"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("sign-in after keeper change err = %v", err)
	}
	e.sealed(k, http.StatusForbidden)
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/gpt-a", root, map[string]any{"keeper": "keeper-a"})
	deliver("r3")
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, "/v1/catalog/accounts/gpt-a", root, map[string]any{"kind": "anthropic-api"})
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/gpt-a", root, map[string]any{"kind": "anthropic-api", "keeper": ""})
	if _, err := e.store.GetAccountSignIn(ctx, "gpt-a"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("sign-in after kind change err = %v", err)
	}

	// Deleting the account deletes the sign-in.
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/gpt-a", root, map[string]any{"kind": "openai-chatgpt", "keeper": "keeper-a"})
	deliver("r4")
	e.expect(http.StatusNoContent, http.MethodDelete, "/v1/catalog/accounts/gpt-a", root, nil)
	if _, err := e.store.GetAccountSignIn(ctx, "gpt-a"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("sign-in after account deletion err = %v", err)
	}
}
