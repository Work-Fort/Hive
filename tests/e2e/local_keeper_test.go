// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
)

// TestLocalMode_AuthKeeper uses the seeded key of the ChatGPT keeper: it
// reaches the sign-ins of its own accounts and nothing else.
func TestLocalMode_AuthKeeper(t *testing.T) {
	stub, stop, sign := startOIDCStubFor(localIssuer, "workfort-local")
	defer stop()
	key := "hvk_" + strings.Repeat("5a6b7c8d", 8)
	seed := writeLocalSeedWithPeers(t, stub+"/jwks", map[string]any{}, map[string]any{
		"username": "auth-keeper", "type": "service", "role": "auth-keeper", "keys": []string{key},
	})
	d := startLocalDaemonIn(t, t.TempDir(), freshDB(t), "--local-mode", "--seed-file", seed, "--default-keeper", "auth-keeper")
	d.waitHealthy()
	defer d.stop()

	human := client.New(d.url, sign(localSub, "localuser", "", nil))
	for _, a := range []client.CreateProviderAccountRequest{
		{Name: "chatgpt", Kind: "openai-chatgpt"}, {Name: "other", Kind: "openai-chatgpt", Keeper: "someone-else"},
	} {
		if _, err := human.CreateProviderAccount(ctx(), a); err != nil {
			t.Fatal(err)
		}
	}

	keeper := client.New(d.url, key)
	if kept, err := keeper.ListSignIns(ctx()); err != nil || len(kept) != 1 || kept[0].Account != "chatgpt" {
		t.Fatalf("sign-ins = %+v, %v, want chatgpt only", kept, err)
	}
	request := func(account string) client.SignInRequest {
		return client.SignInRequest{
			Version: 1, RequestID: "r1", AccountID: account, HostID: "host-1",
			PublicKey: "age1" + strings.Repeat("q", 58), ExpiresAt: time.Now().Add(time.Hour),
		}
	}
	if _, err := keeper.PutAccountSignInRequest(ctx(), "chatgpt", request("chatgpt")); err != nil {
		t.Errorf("open a request: %v", err)
	}
	if si, err := human.GetAccountSignIn(ctx(), "chatgpt"); err != nil || si.Request == nil {
		t.Errorf("sign-in = %+v, %v, want an open request", si, err)
	}
	if _, err := keeper.PutAccountSignInRequest(ctx(), "other", request("other")); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("request for another keeper's account: %v, want 403", err)
	}

	for _, path := range []string{"/v1/api-keys", "/v1/catalog/accounts", "/v1/policy/rules", "/v1/teams/" + workerTeam(t, human) + "/memory"} {
		req, err := http.NewRequest(http.MethodGet, d.url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close() //nolint:errcheck
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", path, resp.StatusCode)
		}
	}
}

func workerTeam(t *testing.T, human *client.Client) string {
	t.Helper()
	s, err := human.ListTeams(ctx())
	if err != nil || len(s) == 0 {
		t.Fatalf("teams = %v, %v", s, err)
	}
	return s[0].ID
}
