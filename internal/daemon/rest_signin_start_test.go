// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

var startKinds = []string{domain.AccountKindClaudeACP, domain.AccountKindAgyACP, domain.AccountKindGitHubCopilot, domain.AccountKindGrokACP}

const (
	startURL  = "https://login.example.test/device?x=secret-link-part"
	startCode = "ABCD-1234"
)

func (e *signInEnv) startAccount(name, kind string, extra map[string]any) {
	e.t.Helper()
	m := map[string]any{"name": name, "kind": kind, "keeper": "keeper-a"}
	for k, v := range extra {
		m[k] = v
	}
	e.account(http.MethodPost, "", http.StatusCreated, m)
}

// startRequest is a keeper request answering startID.
func (e *signInEnv) startRequest(id, account, startID string, over map[string]any) map[string]any {
	m := e.request(id, map[string]any{"account_id": account, "start_id": startID, "url": startURL,
		"user_code": startCode, "needs_input": true, "expires_at": e.now.Add(30 * time.Minute)})
	for k, v := range over {
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	return m
}

func (e *signInEnv) start(account string, want int) signInResponse {
	e.t.Helper()
	raw := e.expect(want, http.MethodPost, "/v1/catalog/accounts/"+account+"/sign-in/start", "root-tok", nil)
	if want != http.StatusOK {
		return signInResponse{}
	}
	return decodeJSON[signInResponse](e.t, raw)
}

// pendingStart returns the start_id the keeper's list shows for account.
func (e *signInEnv) pendingStart(account string) string {
	e.t.Helper()
	got := decodeJSON[[]keptSignIn](e.t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-ins", "keeper-a-tok", nil))
	for _, k := range got {
		if k.Account == account {
			if k.StartID != "" && k.StartRequestedAt == nil {
				e.t.Errorf("%s: start_id without start_requested_at", account)
			}
			return k.StartID
		}
	}
	e.t.Fatalf("%s not in the keeper's list", account)
	return ""
}

func TestSignInStart_RoundTrip(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		for _, kind := range startKinds {
			name := "st-" + kind
			base := "/v1/catalog/accounts/" + name + "/sign-in"
			e.startAccount(name, kind, nil)
			acct, _ := store.GetProviderAccount(context.Background(), name)
			if acct.CredentialRef != name || acct.CredentialSource() != domain.CredentialSourceAuthShare {
				t.Fatalf("%s: ref %q source %q", kind, acct.CredentialRef, acct.CredentialSource())
			}
			if st := e.state(name); st.StartRequestedAt != nil || e.pendingStart(name) != "" {
				t.Fatalf("%s: start pending before a start", kind)
			}

			st := e.start(name, http.StatusOK)
			if st.StartRequestedAt == nil || st.Request != nil || st.State != "sign_in_required" {
				t.Fatalf("%s: after start = %+v", kind, st)
			}
			sid := e.pendingStart(name)
			if sid == "" {
				t.Fatalf("%s: keeper's list lacks the start", kind)
			}
			// The app never sees the start_id, the list never the link.
			raw := string(e.expect(http.StatusOK, http.MethodGet, base, "root-tok", nil))
			if strings.Contains(raw, sid) {
				t.Errorf("%s: app view shows the start_id", kind)
			}

			// An answer before the request is refused.
			e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r1", "sealed": sealedA})
			e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", name, sid, nil))
			if e.pendingStart(name) != "" {
				t.Errorf("%s: start survived the request", kind)
			}
			st = e.state(name)
			if st.StartRequestedAt != nil || st.Request == nil || st.Request.URL != startURL || st.Request.UserCode != startCode ||
				st.Request.NeedsInput == nil || !*st.Request.NeedsInput {
				t.Fatalf("%s: request = %+v", kind, st.Request)
			}
			if lst := string(e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-ins", "keeper-a-tok", nil)); strings.Contains(lst, "login.example") || strings.Contains(lst, startCode) {
				t.Errorf("%s: keeper's list shows the link: %s", kind, lst)
			}

			e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r1", "sealed": sealedA})
			got := decodeJSON[signInSealedBody](t, e.expect(http.StatusOK, http.MethodGet, base+"/sealed", "keeper-a-tok", nil))
			if got.Sealed != sealedA {
				t.Errorf("%s: sealed = %+v", kind, got)
			}
			e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok",
				map[string]any{"state": "connected", "connected": true, "request_id": "r1"})
			if st := e.state(name); !st.Connected || st.Request != nil {
				t.Errorf("%s: after result = %+v", kind, st)
			}
		}
	})
}

func TestSignInStart_SecondStartAndRetry(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.startAccount("c", domain.AccountKindClaudeACP, nil)
		base := "/v1/catalog/accounts/c/sign-in"

		// A request without a start is refused.
		e.expect(http.StatusConflict, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r0", "c", "nostart", nil))

		e.start("c", http.StatusOK)
		s1 := e.pendingStart("c")
		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "c", s1, nil))
		// The same request again succeeds, and keeps one request.
		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "c", s1, nil))
		// Another request on the used start does not.
		e.expect(http.StatusConflict, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1b", "c", s1, nil))

		// A second start drops the open request.
		st := e.start("c", http.StatusOK)
		if st.Request != nil || st.StartRequestedAt == nil {
			t.Fatalf("second start = %+v", st)
		}
		s2 := e.pendingStart("c")
		if s2 == s1 {
			t.Fatal("start_id reused")
		}
		e.expect(http.StatusConflict, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "c", s1, nil))
		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r2", "c", s2, nil))

		// A start also drops an uncollected delivery; state and connected stay.
		e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok", map[string]any{"state": "connected", "connected": true})
		e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r2", "sealed": sealedA})
		st = e.start("c", http.StatusOK)
		if !st.Connected || st.State != "connected" {
			t.Errorf("a start changed the state: %+v", st)
		}
		e.expect(http.StatusNoContent, http.MethodGet, base+"/sealed", "keeper-a-tok", nil)
	})
}

func TestSignInStart_Expiry(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.startAccount("c", domain.AccountKindAgyACP, nil)
		base := "/v1/catalog/accounts/c/sign-in"
		e.start("c", http.StatusOK)
		sid := e.pendingStart("c")
		*e.now = e.now.Add(domain.SignInStartTTL + time.Second)
		if e.pendingStart("c") != "" || e.state("c").StartRequestedAt != nil {
			t.Error("an expired start is still shown")
		}
		e.expect(http.StatusConflict, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "c", sid, nil))
	})
}

func TestSignInStart_NeedsInputAndLinks(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.startAccount("c", domain.AccountKindGitHubCopilot, nil)
		base := "/v1/catalog/accounts/c/sign-in"
		e.start("c", http.StatusOK)
		sid := e.pendingStart("c")

		long := "https://login.example.test/" + strings.Repeat("a", 4100)
		for name, over := range map[string]map[string]any{
			"http":      {"url": "http://login.example.test/x"},
			"no host":   {"url": "https:///path"},
			"user info": {"url": "https://user:pw@login.example.test/x"},
			"too long":  {"url": long},
			"no url":    {"url": nil},
			"no start":  {"start_id": nil},
			"long code": {"user_code": strings.Repeat("1", 65)},
			"ctl code":  {"user_code": "AB\x01CD"},
			"far":       {"expires_at": e.now.Add(2 * time.Hour)},
		} {
			code := http.StatusUnprocessableEntity
			e.expect(code, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "c", sid, over))
			_ = name
		}
		if e.pendingStart("c") != sid {
			t.Fatal("an invalid request used the start up")
		}

		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok",
			e.startRequest("r1", "c", sid, map[string]any{"needs_input": false, "user_code": nil}))
		st := e.state("c")
		if st.Request == nil || st.Request.NeedsInput == nil || *st.Request.NeedsInput || st.Request.UserCode != "" {
			t.Fatalf("request = %+v", st.Request)
		}
		e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r1", "sealed": sealedA})
	})
}

func TestSignInStart_FailedKeepsConnected(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.startAccount("c", domain.AccountKindClaudeACP, nil)
		base := "/v1/catalog/accounts/c/sign-in"
		e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok", map[string]any{"state": "connected", "connected": true})
		e.start("c", http.StatusOK)
		sid := e.pendingStart("c")
		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "c", sid, nil))
		e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok",
			map[string]any{"state": "failed", "connected": true, "reason": "timed out", "start_id": sid})
		st := e.state("c")
		if st.State != "failed" || !st.Connected || st.Request != nil || st.Reason != "timed out" {
			t.Fatalf("after failed = %+v", st)
		}
		// With connected false, it says so.
		e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok", map[string]any{"state": "failed", "connected": false})
		if e.state("c").Connected {
			t.Error("connected not reported false")
		}
	})
}

func TestSignInStart_ReportNamesStart(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.startAccount("c", domain.AccountKindAgyACP, nil)
		base := "/v1/catalog/accounts/c/sign-in"
		report := func(want int, state string, connected bool, reason, startID string) {
			t.Helper()
			e.expect(want, http.MethodPut, base+"/state", "keeper-a-tok",
				map[string]any{"state": state, "connected": connected, "reason": reason, "start_id": startID})
		}

		// The program fails before it prints a link: the start ends at once.
		e.start("c", http.StatusOK)
		s1 := e.pendingStart("c")
		report(http.StatusOK, "failed", false, "program not found", s1)
		if st := e.state("c"); st.State != "failed" || st.Reason != "program not found" || st.StartRequestedAt != nil || e.pendingStart("c") != "" {
			t.Fatalf("after an early failure = %+v", st)
		}
		e.expect(http.StatusConflict, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "c", s1, nil))

		// A late report about an older start changes nothing.
		e.start("c", http.StatusOK)
		s2 := e.pendingStart("c")
		report(http.StatusConflict, "connected", true, "late", s1)
		if st := e.state("c"); st.Reason != "program not found" || st.Connected || e.pendingStart("c") != s2 {
			t.Fatalf("a late report changed the sign-in: %+v", st)
		}

		// After the link, it closes the request, and not one of a newer start.
		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r2", "c", s2, nil))
		report(http.StatusConflict, "failed", false, "late", s1)
		if e.state("c").Request == nil {
			t.Fatal("a late report closed the newer request")
		}
		report(http.StatusOK, "connected", true, "", s2)
		if st := e.state("c"); !st.Connected || st.State != "connected" || st.Request != nil {
			t.Fatalf("after success = %+v", st)
		}

		// A report without an ID only updates the state: a failed renewal, or a
		// login that succeeded just as the user started again.
		plain := []map[string]any{{"state": "failed", "connected": false}, {"state": "connected", "connected": true}}
		e.start("c", http.StatusOK)
		sx := e.pendingStart("c")
		for _, b := range plain {
			e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok", b)
			if st := e.state("c"); e.pendingStart("c") != sx || st.State != b["state"] || st.Connected != b["connected"] {
				t.Errorf("report %v: start pending %v, state %+v", b, e.pendingStart("c") == sx, st)
			}
		}
		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r3", "c", sx, nil))
		for _, b := range plain {
			e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok", b)
			if st := e.state("c"); st.Request == nil || st.Request.RequestID != "r3" || st.State != b["state"] {
				t.Errorf("report %v closed the open request or kept the state: %+v", b, st)
			}
		}
		e.start("c", http.StatusOK)
		s3 := e.pendingStart("c")

		// An expired start is a conflict, other kinds refuse the field.
		*e.now = e.now.Add(domain.SignInStartTTL + time.Second)
		report(http.StatusConflict, "failed", false, "late", s3)
		e.expect(http.StatusUnprocessableEntity, http.MethodPut, "/v1/catalog/accounts/gpt-a/sign-in/state", "keeper-a-tok",
			map[string]any{"state": "failed", "connected": false, "start_id": s3})
	})
}

func TestSignInStart_Authorization(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.startAccount("c", domain.AccountKindClaudeACP, nil)
		base := "/v1/catalog/accounts/c/sign-in"
		// The keeper, other principals and ordinary agents may not start.
		for _, tok := range []string{"keeper-a-tok", "keeper-b-tok", "agent-tok"} {
			e.expect(http.StatusForbidden, http.MethodPost, base+"/start", tok, nil)
		}
		e.start("c", http.StatusOK)
		sid := e.pendingStart("c")
		for _, tok := range []string{"keeper-b-tok", "root-tok", "agent-tok"} {
			e.expect(http.StatusForbidden, http.MethodPut, base+"/request", tok, e.startRequest("r1", "c", sid, nil))
		}
		e.expect(http.StatusForbidden, http.MethodPut, base+"/request", "keeper-a-other-key-tok", e.startRequest("r1", "c", sid, nil))
		if got := decodeJSON[[]keptSignIn](t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-ins", "keeper-b-tok", nil)); len(got) != 1 || got[0].Account != "gpt-b" {
			t.Errorf("another principal's list = %+v", got)
		}
		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-key-tok", e.startRequest("r1", "c", sid, nil))
	})
}

// Grok's device login shows a link and a code and takes no answer.
func TestSignInStart_GrokDeviceLogin(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		const base = "/v1/catalog/accounts/grok/sign-in"
		e.startAccount("grok", domain.AccountKindGrokACP, nil)
		e.start("grok", http.StatusOK)
		sid := e.pendingStart("grok")
		e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "grok", sid, map[string]any{"needs_input": false}))
		st := e.state("grok")
		if st.Request == nil || st.Request.URL != startURL || st.Request.UserCode != startCode || (st.Request.NeedsInput != nil && *st.Request.NeedsInput) {
			t.Fatalf("request = %+v", st.Request)
		}
		e.expect(http.StatusConflict, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r1", "sealed": sealedA})
		e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok", map[string]any{"state": "connected", "connected": true, "start_id": sid})
		if st = e.state("grok"); !st.Connected || st.Request != nil {
			t.Errorf("after the report = %+v", st)
		}
	})
}

func TestSignInStart_OtherAccountsUnchanged(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.setDefaultKeeper("keeper-a")
		e.account(http.MethodPost, "", http.StatusCreated, apiKeyAccount("api", domain.AccountKindAnthropicAPI, "", map[string]any{"keeper": "keeper-a"}))
		for _, kind := range startKinds {
			e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "nk-" + kind, "kind": kind, "credential_ref": "nk-" + kind})
		}
		// ChatGPT, API key kinds and accounts without a keeper: 422 on start.
		for _, n := range []string{"gpt-a", "api", "nk-" + domain.AccountKindClaudeACP, "nk-" + domain.AccountKindAgyACP, "nk-" + domain.AccountKindGitHubCopilot, "nk-" + domain.AccountKindGrokACP} {
			e.start(n, http.StatusUnprocessableEntity)
		}
		// The four fields are refused for them, and the old request works.
		for _, n := range []string{"gpt-a", "api"} {
			base := "/v1/catalog/accounts/" + n + "/sign-in"
			for _, over := range []map[string]any{{"start_id": "s1"}, {"url": startURL}, {"user_code": "X"}, {"needs_input": true}, {"needs_input": false}} {
				over["account_id"] = n
				e.expect(http.StatusUnprocessableEntity, http.MethodPut, base+"/request", "keeper-a-tok", e.request("r1", over))
			}
			e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.request("r1", map[string]any{"account_id": n}))
			st := e.state(n)
			if st.Request == nil || st.Request.NeedsInput != nil || st.Request.URL != "" {
				t.Errorf("%s: request = %+v", n, st.Request)
			}
			e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r1", "sealed": sealedA})
		}
		// Without a keeper the program kinds have no sign-in and a plain credential source.
		a, _ := store.GetProviderAccount(context.Background(), "nk-"+domain.AccountKindAgyACP)
		if a.HasSignIn() || a.CredentialSource() != domain.CredentialSourceAuthShare {
			t.Errorf("keeperless agy = %v %q", a.HasSignIn(), a.CredentialSource())
		}
		cp, _ := store.GetProviderAccount(context.Background(), "nk-"+domain.AccountKindGitHubCopilot)
		if cp.HasSignIn() || cp.CredentialSource() != "" {
			t.Errorf("keeperless copilot = %v %q", cp.HasSignIn(), cp.CredentialSource())
		}
		// No default keeper is ever filled in, on creation or on a kind change.
		if a.Keeper != "" {
			t.Errorf("keeper filled in: %q", a.Keeper)
		}
		m := e.account(http.MethodPatch, "/api", http.StatusOK, map[string]any{"keeper": ""})
		m = e.account(http.MethodPatch, "/api", http.StatusOK, map[string]any{"kind": domain.AccountKindAgyACP, "base_url": ""})
		if m.Keeper != "" {
			t.Errorf("kind change filled in a keeper: %q", m.Keeper)
		}
	})
}

func TestSignInStart_CredentialNames(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		ctx := context.Background()
		for _, kind := range startKinds {
			// An existing account with a login folder in the inventory gets a keeper.
			name := "old-" + kind
			e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": name, "kind": kind, "credential_ref": "folder-" + name})
			if _, err := store.ReplaceCredentialInventory(ctx, domain.CredentialSourceAuthShare, []string{"folder-" + name, "taken"}, *e.now); err != nil {
				t.Fatal(err)
			}
			if kind == domain.AccountKindGitHubCopilot {
				// Without a keeper its credential_ref names a secret file: full check.
				e.expect(http.StatusConflict, http.MethodPatch, "/v1/catalog/accounts/"+name, "root-tok", map[string]any{"keeper": "keeper-a"})
				continue
			}
			a := e.account(http.MethodPatch, "/"+name, http.StatusOK, map[string]any{"keeper": "keeper-a"})
			if a.CredentialRef != "folder-"+name || a.Keeper != "keeper-a" {
				t.Fatalf("%s: %+v", kind, a)
			}
			// Another account using the same name is 409.
			other := "dup-" + kind
			e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": other, "kind": kind, "credential_ref": "folder-" + name})
			e.expect(http.StatusConflict, http.MethodPatch, "/v1/catalog/accounts/"+other, "root-tok", map[string]any{"keeper": "keeper-a"})
			// A new name that is in the inventory is 409; a creation too.
			e.expect(http.StatusConflict, http.MethodPatch, "/v1/catalog/accounts/"+other, "root-tok", map[string]any{"keeper": "keeper-a", "credential_ref": "taken"})
			e.expect(http.StatusConflict, http.MethodPost, "/v1/catalog/accounts", "root-tok",
				map[string]any{"name": "new-" + kind, "kind": kind, "credential_ref": "taken", "keeper": "keeper-a"})
			// An empty credential_ref becomes the account name.
			n := e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "named-" + kind, "kind": kind, "keeper": "keeper-a"})
			if n.CredentialRef != "named-"+kind {
				t.Errorf("%s: credential_ref = %q", kind, n.CredentialRef)
			}
		}
	})
}

func TestSignInStart_KeeperChangeDeletesStart(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.startAccount("c", domain.AccountKindClaudeACP, nil)
		e.start("c", http.StatusOK)
		e.account(http.MethodPatch, "/c", http.StatusOK, map[string]any{"keeper": "keeper-b"})
		if st := e.state("c"); st.StartRequestedAt != nil {
			t.Errorf("start survived a keeper change: %+v", st)
		}
		e.start("c", http.StatusOK)
		e.account(http.MethodPatch, "/c", http.StatusOK, map[string]any{"kind": domain.AccountKindAgyACP})
		if _, err := store.GetAccountSignIn(context.Background(), "c"); err == nil {
			t.Error("sign-in survived a kind change")
		}
	})
}

func TestSignInStart_Settings(t *testing.T) {
	e := newSignInEnv(t)
	var got struct {
		DefaultKeeper      string `json:"default_keeper"`
		DefaultLoginKeeper string `json:"default_login_keeper"`
	}
	read := func() {
		got = decodeJSON[struct {
			DefaultKeeper      string `json:"default_keeper"`
			DefaultLoginKeeper string `json:"default_login_keeper"`
		}](t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-in-settings", "root-tok", nil))
	}
	if read(); got.DefaultLoginKeeper != "" {
		t.Errorf("settings = %+v", got)
	}
	e.expect(http.StatusOK, http.MethodPut, keeperSettingsPath, "root-tok", map[string]string{"default_keeper": "k1", "default_login_keeper": "k2"})
	if read(); got.DefaultKeeper != "k1" || got.DefaultLoginKeeper != "k2" {
		t.Errorf("settings = %+v", got)
	}
	// Never applied to an account.
	a := e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "nk", "kind": "claude-acp", "credential_ref": "nk"})
	if a.Keeper != "" {
		t.Errorf("login keeper applied: %q", a.Keeper)
	}
}

func TestSignInStart_NoLinkInLog(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Default().GetLevel()
	log.SetOutput(&buf)
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() { log.SetOutput(nil); log.SetLevel(prev) })
	e := newSignInEnv(t)
	e.startAccount("c", domain.AccountKindClaudeACP, nil)
	e.start("c", http.StatusOK)
	sid := e.pendingStart("c")
	base := "/v1/catalog/accounts/c/sign-in"
	e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.startRequest("r1", "c", sid, nil))
	e.expect(http.StatusUnprocessableEntity, http.MethodPut, base+"/request", "keeper-a-tok",
		e.startRequest("r2", "c", sid, map[string]any{"url": "http://login.example.test/secret-link-part"}))
	e.state("c")
	for _, s := range []string{"secret-link-part", startCode, "login.example"} {
		if strings.Contains(buf.String(), s) {
			t.Errorf("log contains %q", s)
		}
	}
}
