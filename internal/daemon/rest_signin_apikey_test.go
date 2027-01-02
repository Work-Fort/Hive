// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

var apiKeyKinds = []struct{ kind, baseURL string }{
	{domain.AccountKindAnthropicAPI, ""},
	{domain.AccountKindGoogleAPI, ""},
	{domain.AccountKindXAIAPI, ""},
	{domain.AccountKindOpenAICompatible, "https://llm.example.test/v1"},
}

func apiKeyAccount(name, kind, baseURL string, extra map[string]any) map[string]any {
	m := map[string]any{"name": name, "kind": kind}
	if baseURL != "" {
		m["base_url"] = baseURL
	}
	if kind != domain.AccountKindOpenAICompatible {
		m["credential_ref"] = name + "-key"
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func TestSignIn_APIKeyKindsWithoutKeeperUnchanged(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		e.setDefaultKeeper("keeper-a")
		for _, k := range apiKeyKinds {
			name := "plain-" + k.kind
			a := e.account(http.MethodPost, "", http.StatusCreated, apiKeyAccount(name, k.kind, k.baseURL, nil))
			if a.Keeper != "" {
				t.Errorf("%s: default keeper filled in: %q", k.kind, a.Keeper)
			}
			acct, err := store.GetProviderAccount(context.Background(), name)
			if err != nil {
				t.Fatal(err)
			}
			if got := acct.CredentialSource(); got != domain.CredentialSourceSecret {
				t.Errorf("%s: source = %q, want secret", k.kind, got)
			}
			e.expect(http.StatusUnprocessableEntity, http.MethodGet, "/v1/catalog/accounts/"+name+"/sign-in", "root-tok", nil)
			e.expect(http.StatusForbidden, http.MethodGet, "/v1/catalog/accounts/"+name+"/sign-in/sealed", "keeper-a-tok", nil)
		}
		// A kind change does not fill in the default keeper either.
		e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "mover", "kind": "agy-acp"})
		a := e.account(http.MethodPatch, "/mover", http.StatusOK, map[string]any{"kind": "anthropic-api", "credential_ref": "mover"})
		if a.Keeper != "" {
			t.Errorf("kind change filled in keeper %q", a.Keeper)
		}
	})
}

func TestSignIn_APIKeyKindsRoundTrip(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := seedSignInEnv(t, newDBPolicyEnvOn(t, store, []string{"root-admin"}))
		for _, k := range apiKeyKinds {
			name := "key-" + k.kind
			base := "/v1/catalog/accounts/" + name + "/sign-in"
			a := e.account(http.MethodPost, "", http.StatusCreated, apiKeyAccount(name, k.kind, k.baseURL, map[string]any{"keeper": "keeper-a"}))
			if a.Keeper != "keeper-a" {
				t.Fatalf("%s: keeper = %q", k.kind, a.Keeper)
			}
			acct, _ := store.GetProviderAccount(context.Background(), name)
			if got := acct.CredentialSource(); got != domain.CredentialSourceAuthShare {
				t.Errorf("%s: source = %q, want auth_share", k.kind, got)
			}

			e.expect(http.StatusOK, http.MethodPut, base+"/request", "keeper-a-tok", e.request("r-"+k.kind, map[string]any{"account_id": name}))
			if st := e.state(name); st.Request == nil || st.State != "sign_in_required" {
				t.Errorf("%s: state = %+v", k.kind, st)
			}
			e.expect(http.StatusAccepted, http.MethodPost, base+"/sealed", "root-tok", map[string]any{"request_id": "r-" + k.kind, "sealed": sealedA})
			// Another principal, an admin included, gets nothing.
			e.expect(http.StatusForbidden, http.MethodGet, base+"/sealed", "keeper-b-tok", nil)
			e.expect(http.StatusForbidden, http.MethodGet, base+"/sealed", "root-tok", nil)
			e.expect(http.StatusForbidden, http.MethodPut, base+"/request", "keeper-b-tok", e.request("x", map[string]any{"account_id": name}))
			if raw := string(e.expect(http.StatusOK, http.MethodGet, base, "root-tok", nil)); strings.Contains(raw, sealedA) {
				t.Errorf("%s: app view leaks the encrypted data: %s", k.kind, raw)
			}
			got := decodeJSON[signInSealedBody](t, e.expect(http.StatusOK, http.MethodGet, base+"/sealed", "keeper-a-tok", nil))
			if got.Sealed != sealedA {
				t.Errorf("%s: keeper sealed = %+v", k.kind, got)
			}
			e.expect(http.StatusOK, http.MethodPut, base+"/state", "keeper-a-tok",
				map[string]any{"state": "connected", "connected": true, "request_id": "r-" + k.kind})
			if st := e.state(name); !st.Connected || st.State != "connected" {
				t.Errorf("%s: after report = %+v", k.kind, st)
			}

			// The keeper reports and reads the models.
			murl := "/v1/catalog/accounts/" + name + "/models"
			e.expect(http.StatusOK, http.MethodPut, murl, "keeper-a-tok", map[string]any{"models": []map[string]any{{"id": "m1"}}})
			e.expect(http.StatusOK, http.MethodGet, murl, "keeper-a-tok", nil)
			e.expect(http.StatusForbidden, http.MethodGet, murl, "keeper-b-tok", nil)

			// Changing the keeper deletes the sign-in.
			e.account(http.MethodPatch, "/"+name, http.StatusOK, map[string]any{"keeper": "keeper-b"})
			if st := e.state(name); st.Connected || st.Request != nil {
				t.Errorf("%s: sign-in survived a keeper change: %+v", k.kind, st)
			}
			e.expect(http.StatusForbidden, http.MethodGet, base+"/sealed", "keeper-a-tok", nil)
			e.expect(http.StatusNoContent, http.MethodGet, base+"/sealed", "keeper-b-tok", nil)
		}
	})
}

func TestSignIn_APIKeyListAndBaseURL(t *testing.T) {
	e := newSignInEnv(t)
	e.account(http.MethodPost, "", http.StatusCreated, apiKeyAccount("compat", domain.AccountKindOpenAICompatible, "https://llm.example.test/v1", map[string]any{"keeper": "keeper-a"}))
	e.account(http.MethodPost, "", http.StatusCreated, apiKeyAccount("anth", domain.AccountKindAnthropicAPI, "", map[string]any{"keeper": "keeper-a"}))
	e.account(http.MethodPost, "", http.StatusCreated, apiKeyAccount("nokeeper", domain.AccountKindAnthropicAPI, "", nil))
	got := decodeJSON[[]keptSignIn](t, e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-ins", "keeper-a-tok", nil))
	by := map[string]keptSignIn{}
	for _, k := range got {
		by[k.Account] = k
	}
	if len(by) != 3 || by["nokeeper"].Account != "" {
		t.Fatalf("list = %+v", got)
	}
	if by["compat"].BaseURL != "https://llm.example.test/v1" || by["compat"].CredentialRef != "compat" {
		t.Errorf("compat = %+v", by["compat"])
	}
	if by["anth"].BaseURL != "" || by["anth"].CredentialRef != "anth-key" {
		t.Errorf("anth = %+v", by["anth"])
	}
	raw := string(e.expect(http.StatusOK, http.MethodGet, "/v1/catalog/sign-ins", "keeper-a-tok", nil))
	if strings.Count(raw, `"base_url"`) != 1 {
		t.Errorf("base_url must be omitted when empty: %s", raw)
	}
}

func TestSignIn_APIKeyCredentialCollisions(t *testing.T) {
	e := newSignInEnv(t)
	if _, err := e.store.ReplaceCredentialInventory(context.Background(), domain.CredentialSourceAuthShare, []string{"shared-login"}, *e.now); err != nil {
		t.Fatal(err)
	}
	// An account without a keeper may share names freely, as today.
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "plain", "kind": "anthropic-api", "credential_ref": "gpt-a"})
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "plain2", "kind": "anthropic-api", "credential_ref": "shared-login"})

	create := func(want int, name, ref string) {
		t.Helper()
		e.account(http.MethodPost, "", want, map[string]any{"name": name, "kind": "google-api", "credential_ref": ref, "keeper": "keeper-a"})
	}
	create(http.StatusConflict, "k1", "gpt-a")        // another account's name
	create(http.StatusConflict, "k2", "shared-login") // a listed login
	create(http.StatusConflict, "gpt-b", "")          // empty ref becomes the name; taken by a ChatGPT account's name? (account exists)
	a := e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "k3", "kind": "google-api", "keeper": "keeper-a", "credential_ref": ""})
	if a.CredentialRef != "k3" {
		t.Errorf("empty ref became %q", a.CredentialRef)
	}

	// Setting a keeper on an existing account checks its credential_ref then.
	e.account(http.MethodPatch, "/plain", http.StatusConflict, map[string]any{"keeper": "keeper-a"})
	e.account(http.MethodPatch, "/plain2", http.StatusConflict, map[string]any{"keeper": "keeper-a"})
	e.account(http.MethodPatch, "/plain", http.StatusOK, map[string]any{"keeper": "keeper-a", "credential_ref": "plain-folder"})
	// An empty ref on an account that gets a keeper becomes its name.
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "late", "kind": "openai-compatible", "base_url": "https://x.example.test/v1"})
	if a := e.account(http.MethodPatch, "/late", http.StatusOK, map[string]any{"keeper": "keeper-a"}); a.CredentialRef != "late" {
		t.Errorf("late ref = %q", a.CredentialRef)
	}
	// Clearing the keeper deletes the sign-in and the account falls back to secrets.
	e.account(http.MethodPatch, "/late", http.StatusOK, map[string]any{"keeper": ""})
	acct, _ := e.store.GetProviderAccount(context.Background(), "late")
	if acct.CredentialSource() != domain.CredentialSourceSecret {
		t.Errorf("source after clearing = %q", acct.CredentialSource())
	}
}

func TestSignIn_APIKeyClearedCredentialRef(t *testing.T) {
	e := newSignInEnv(t)
	const baseURL = "https://x.example.test/v1"
	// With a keeper, a cleared credential_ref becomes the account name.
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "kept", "kind": "openai-compatible", "base_url": baseURL, "keeper": "keeper-a", "credential_ref": "kept-folder"})
	if a := e.account(http.MethodPatch, "/kept", http.StatusOK, map[string]any{"credential_ref": ""}); a.CredentialRef != "kept" {
		t.Errorf("cleared ref = %q, want kept", a.CredentialRef)
	}
	// The resulting name is still checked: 409 when another account uses it.
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "taken", "kind": "openai-compatible", "base_url": baseURL, "keeper": "keeper-a", "credential_ref": "taken-folder"})
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "plain", "kind": "anthropic-api", "credential_ref": "taken"})
	e.account(http.MethodPatch, "/taken", http.StatusConflict, map[string]any{"credential_ref": ""})
	if acct, _ := e.store.GetProviderAccount(context.Background(), "taken"); acct.CredentialRef != "taken-folder" {
		t.Errorf("refused change saved ref %q", acct.CredentialRef)
	}
	// Without a keeper, credential_ref may stay empty.
	e.account(http.MethodPost, "", http.StatusCreated, map[string]any{"name": "loose", "kind": "openai-compatible", "base_url": baseURL, "credential_ref": "loose-key"})
	if a := e.account(http.MethodPatch, "/loose", http.StatusOK, map[string]any{"credential_ref": ""}); a.CredentialRef != "" {
		t.Errorf("keeperless cleared ref = %q, want empty", a.CredentialRef)
	}
}
