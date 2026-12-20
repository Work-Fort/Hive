// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"slices"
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

// setDefaultKeeper restarts the test server with a default keeper.
func (e *signInEnv) setDefaultKeeper(name string) {
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"}, Health: NewHealthService(),
		Store: e.store, Provisioning: NewProvisioningService(e.store, NewHealthService(), 10), DefaultKeeper: name,
	})
}

func (e *signInEnv) account(method, path string, want int, body map[string]any) providerAccountResponse {
	e.t.Helper()
	raw := e.expect(want, method, "/v1/catalog/accounts"+path, "root-tok", body)
	if want != http.StatusOK && want != http.StatusCreated {
		return providerAccountResponse{}
	}
	return decodeJSON[providerAccountResponse](e.t, raw)
}

type signInEnv struct {
	*dbPolicyEnv
	now *time.Time
}

func newSignInEnv(t *testing.T) *signInEnv {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	return seedSignInEnv(t, e)
}

func seedSignInEnv(t *testing.T, e *dbPolicyEnv) *signInEnv {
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

	// The keeper is an admin-only account field, on the kinds with a sign-in.
	e.expect(http.StatusUnprocessableEntity, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "c2", "kind": "agy-acp", "credential_ref": "c2", "keeper": "keeper-a"})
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
	e.expect(http.StatusUnprocessableEntity, http.MethodPatch, "/v1/catalog/accounts/gpt-a", root, map[string]any{"kind": "agy-acp"})
	e.expect(http.StatusOK, http.MethodPatch, "/v1/catalog/accounts/gpt-a", root, map[string]any{"kind": "agy-acp", "keeper": ""})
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

func TestSignIn_ListKeptAccounts(t *testing.T) {
	e := newSignInEnv(t)
	list := func(token string) []keptSignIn {
		t.Helper()
		raw := e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-ins", token, nil)
		if strings.TrimSpace(string(raw)) == "null" {
			t.Errorf("list as %s is null, want []", token)
		}
		return decodeJSON[[]keptSignIn](t, raw)
	}
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "a-second", "kind": "openai-chatgpt", "credential_ref": "folder-2", "keeper": "keeper-a"})
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "nobody", "kind": "openai-chatgpt", "credential_ref": "nobody"})

	want := []keptSignIn{
		{Account: "a-second", Kind: "openai-chatgpt", CredentialRef: "folder-2", State: "sign_in_required"},
		{Account: "gpt-a", Kind: "openai-chatgpt", CredentialRef: "gpt-a", State: "sign_in_required"},
	}
	for _, token := range []string{"keeper-a-tok", "keeper-a-key-tok"} {
		if got := list(token); !slices.Equal(got, want) {
			t.Errorf("list as %s = %+v", token, got)
		}
	}
	if got := list("keeper-b-tok"); len(got) != 1 || got[0].Account != "gpt-b" {
		t.Errorf("list of the other keeper = %+v", got)
	}
	// Not even an admin sees accounts it does not keep.
	for _, token := range []string{"root-tok", "agent-tok"} {
		if got := list(token); len(got) != 0 {
			t.Errorf("list as %s = %+v, want none", token, got)
		}
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/sign-ins", "keeper-a-other-key-tok", nil)

	// The list follows deliveries, reports, reassignment and deletion.
	base := "/v1/catalog/accounts/gpt-a/sign-in"
	e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.request("r1", nil))
	e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r1", "sealed": sealedA})
	if got := list("keeper-a-tok"); got[1].State != "waiting_for_receiver" || got[1].Connected {
		t.Errorf("after delivery = %+v", got)
	}
	e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok", map[string]any{"state": "connected", "connected": true, "request_id": "r1"})
	if got := list("keeper-a-tok"); got[1].State != "connected" || !got[1].Connected {
		t.Errorf("after report = %+v", got)
	}
	e.account(http.MethodPatch, "/a-second", http.StatusOK, map[string]any{"keeper": "keeper-b"})
	e.account(http.MethodDelete, "/gpt-a", http.StatusNoContent, nil)
	if got := list("keeper-a-tok"); len(got) != 0 {
		t.Errorf("after reassignment and deletion = %+v", got)
	}
	if got := list("keeper-b-tok"); len(got) != 2 {
		t.Errorf("new keeper's list = %+v", got)
	}
}

func TestSignIn_AccountDefaults(t *testing.T) {
	e := newSignInEnv(t)
	settings := func() string {
		t.Helper()
		raw := e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-in-settings", "root-tok", nil)
		return decodeJSON[struct {
			DefaultKeeper string `json:"default_keeper"`
		}](t, raw).DefaultKeeper
	}
	create := func(want int, body map[string]any) providerAccountResponse {
		t.Helper()
		return e.account(http.MethodPost, "", want, body)
	}
	check := func(what string, a providerAccountResponse, credential, keeper string) {
		t.Helper()
		if a.CredentialRef != credential || a.Keeper != keeper {
			t.Errorf("%s: credential_ref %q keeper %q, want %q and %q", what, a.CredentialRef, a.Keeper, credential, keeper)
		}
	}

	// Without a default keeper the account has none.
	if got := settings(); got != "" {
		t.Errorf("default keeper = %q, want none", got)
	}
	check("no default", create(http.StatusCreated, map[string]any{"name": "bare", "kind": "openai-chatgpt"}), "bare", "")

	e.setDefaultKeeper("keeper-a")
	if got := settings(); got != "keeper-a" {
		t.Errorf("default keeper = %q", got)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/sign-in-settings", "agent-tok", nil)
	check("defaults", create(http.StatusCreated, map[string]any{"name": "chatgpt", "kind": "openai-chatgpt"}), "chatgpt", "keeper-a")
	check("second", create(http.StatusCreated, map[string]any{"name": "chatgpt-2", "kind": "openai-chatgpt", "credential_ref": "", "keeper": ""}), "chatgpt-2", "keeper-a")
	check("explicit", create(http.StatusCreated, map[string]any{"name": "own", "kind": "openai-chatgpt", "credential_ref": "folder", "keeper": "keeper-b"}), "folder", "keeper-b")

	// Other kinds get no defaults.
	create(http.StatusUnprocessableEntity, map[string]any{"name": "c2", "kind": "claude-acp"})
	check("other kind", create(http.StatusCreated, map[string]any{"name": "c3", "kind": "claude-acp", "credential_ref": "c3"}), "c3", "")

	// Existing accounts keep what they have, also without a keeper.
	patch := func(name string, body map[string]any) providerAccountResponse {
		t.Helper()
		return e.account(http.MethodPatch, "/"+name, http.StatusOK, body)
	}
	check("existing", patch("gpt-b", map[string]any{"description": "x"}), "gpt-b", "keeper-b")
	check("existing without keeper", patch("bare", map[string]any{"description": "x"}), "bare", "")
	check("cleared keeper", patch("chatgpt", map[string]any{"keeper": ""}), "chatgpt", "")

	// Changing the kind works like creating.
	check("new kind", patch("c3", map[string]any{"kind": "openai-chatgpt", "credential_ref": ""}), "c3", "keeper-a")
}

func TestSignIn_CredentialCollisions(t *testing.T) {
	e := newSignInEnv(t)
	inventory := func(source string, refs ...string) {
		t.Helper()
		if _, err := e.store.ReplaceCredentialInventory(context.Background(), source, refs, *e.now); err != nil {
			t.Fatal(err)
		}
	}
	create := func(want int, name, credential string) {
		t.Helper()
		e.account(http.MethodPost, "", want, map[string]any{"name": name, "kind": "openai-chatgpt", "credential_ref": credential})
	}
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "other", "kind": "claude-acp", "credential_ref": "folder"})
	// gpt-a's folder exists by now, so the inventory lists it too.
	inventory(domain.CredentialSourceAuthShare, "claude-work", "gpt-a")
	inventory(domain.CredentialSourceSecret, "api-key")

	// Another account's credential and a listed login, generated or explicit.
	create(http.StatusConflict, "folder", "")
	create(http.StatusConflict, "mine", "folder")
	create(http.StatusConflict, "claude-work", "")
	create(http.StatusConflict, "mine", "claude-work")
	create(http.StatusCreated, "api-key", "") // Secrets are not folders in the share.

	patch := func(name string, want int, body map[string]any) {
		t.Helper()
		e.account(http.MethodPatch, "/"+name, want, body)
	}
	patch("gpt-a", http.StatusConflict, map[string]any{"credential_ref": "claude-work"})
	patch("gpt-a", http.StatusConflict, map[string]any{"credential_ref": "gpt-b"})
	patch("gpt-a", http.StatusOK, map[string]any{"credential_ref": "gpt-a", "description": "own name"})
	patch("gpt-b", http.StatusOK, map[string]any{"credential_ref": "free"})
	// Becoming a ChatGPT account claims the folder like creating one.
	patch("other", http.StatusOK, map[string]any{"credential_ref": "claude-work"})
	patch("other", http.StatusConflict, map[string]any{"kind": "openai-chatgpt"})

	// Other kinds may share a login.
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "shared", "kind": "claude-acp", "credential_ref": "claude-work"})

	// An account that already shares a name stays valid.
	if err := e.store.CreateProviderAccount(context.Background(), &domain.ProviderAccount{
		Name: "legacy", Kind: domain.AccountKindOpenAIChatGPT, CredentialRef: "claude-work", Keeper: "keeper-a"}); err != nil {
		t.Fatal(err)
	}
	patch("legacy", http.StatusOK, map[string]any{"credential_ref": "claude-work", "description": "x"})
}

func TestSignIn_KeeperReportsModels(t *testing.T) {
	e := newSignInEnv(t)
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "nobody", "kind": "openai-chatgpt"})
	put := func(account, token string, want int) {
		t.Helper()
		e.expect(want, http.MethodPut, "/v1/catalog/accounts/"+account+"/models", token, map[string]any{"models": []map[string]any{{"id": "gpt-x"}}})
	}
	put("gpt-a", "keeper-a-tok", http.StatusOK)
	put("gpt-a", "keeper-a-key-tok", http.StatusOK)
	put("gpt-a", "root-tok", http.StatusOK)
	for _, account := range []string{"gpt-b", "nobody", "claude", "missing"} {
		put(account, "keeper-a-tok", http.StatusForbidden)
	}
	put("gpt-a", "keeper-a-other-key-tok", http.StatusForbidden)
	put("gpt-a", "agent-tok", http.StatusForbidden)
	// The keeper reads its own account's models, with the kind, and no other.
	got := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts/gpt-a/models", "keeper-a-tok", nil))
	if got.Kind != "openai-chatgpt" || len(got.Models) != 1 {
		t.Errorf("keeper read = %+v", got)
	}
	e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts/gpt-a/models", "keeper-a-key-tok", nil)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/gpt-a/models", "keeper-a-other-key-tok", nil)
	for _, account := range []string{"gpt-b", "nobody", "claude", "missing"} {
		e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/"+account+"/models", "keeper-a-tok", nil)
	}
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/gpt-a/models", "agent-tok", nil)
}

func TestSignIn_ClaudeKeeperReportsModelsOnly(t *testing.T) {
	e := newSignInEnv(t)
	e.tokens["keeper-c-tok"] = hiveauth.Identity{Subject: "keeper-c", Username: "keeper-c", AuthMethod: "mtls"}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", "root-tok",
		map[string]any{"name": "claude-k", "kind": "claude-acp", "credential_ref": "claude-k", "keeper": "keeper-c"})
	// An explicit keeper only: nothing is defaulted for claude-acp.
	if raw := string(e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/accounts/claude", "root-tok", nil)); strings.Contains(raw, `"keeper"`) {
		t.Errorf("claude account got a keeper: %s", raw)
	}
	m := "/v1/catalog/accounts/claude-k/models"
	body := map[string]any{"complete": true, "models": []map[string]any{{"id": "claude-sonnet-5-5"}}}
	e.expect(http.StatusOK, http.MethodPut, m, "keeper-c-tok", body)
	got := decodeJSON[catalogModelsResponse](t, e.expect(http.StatusOK, http.MethodGet, m, "keeper-c-tok", nil))
	if got.Kind != "claude-acp" || len(got.Models) != 1 {
		t.Errorf("claude keeper read = %+v", got)
	}
	// Not another account, not an ordinary agent.
	e.expect(http.StatusForbidden, http.MethodPut, "/v1/catalog/accounts/claude/models", "keeper-c-tok", body)
	e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/claude/models", "keeper-c-tok", nil)
	e.expect(http.StatusForbidden, http.MethodPut, m, "agent-tok", body)
	e.expect(http.StatusForbidden, http.MethodGet, m, "agent-tok", nil)
	// Not the sign-in: every route refuses a Claude account, and the list
	// leaves it out.
	base := "/v1/catalog/accounts/claude-k/sign-in"
	e.expect(http.StatusForbidden, http.MethodPut, base+"/request", "keeper-c-tok", e.request("r1", map[string]any{"account_id": "claude-k"}))
	e.expect(http.StatusForbidden, http.MethodGet, base+"/sealed", "keeper-c-tok", nil)
	e.expect(http.StatusForbidden, http.MethodPut, base+"/state", "keeper-c-tok", map[string]any{"state": "connected", "connected": true})
	if raw := string(e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-ins", "keeper-c-tok", nil)); strings.Contains(raw, "claude-k") {
		t.Errorf("sign-ins lists a Claude account: %s", raw)
	}
}
