// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const usageSnapshotPath = "/v1/usage/snapshot"

// Only a global usage:read (or "*", or a bootstrap admin) reads the snapshot,
// and usage:read reads nothing else.
func TestREST_UsageSnapshotAuthorization(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	for _, name := range []string{"pylon", "agent-reader", "team-reader", "team-usage", "self-usage", "star"} {
		e.tokens[name+"-tok"] = hiveauth.Identity{Subject: name, Username: name, AuthMethod: "mtls"}
	}
	e.tokens["scoped-tok"] = hiveauth.Identity{Subject: "pylon", Username: "pylon", AuthMethod: "api_key", Scopes: []string{"agent:read"}}
	e.tokens["usage-key-tok"] = hiveauth.Identity{Subject: "pylon", Username: "pylon", AuthMethod: "api_key", Scopes: []string{"usage:read"}}

	e.expect(http.StatusForbidden, http.MethodGet, usageSnapshotPath, "pylon-tok", nil)

	e.grant("pylon", "*", "usage:read")
	e.grant("star", "*", "*")
	e.grant("agent-reader", "*", "agent:read")
	e.grant("team-reader", "*", "team:read")
	e.grant("team-usage", e.teamA.Name, "usage:read")
	e.grant("self-usage", "self", "usage:read")
	// An agent of the team that its grant names.
	e.grant(e.agentA.ID, e.teamA.Name, "usage:read")

	e.expect(http.StatusUnauthorized, http.MethodGet, usageSnapshotPath, "", nil)
	e.expect(http.StatusUnauthorized, http.MethodGet, usageSnapshotPath, "unknown-tok", nil)
	for _, tok := range []string{"reader-tok", "agent-reader-tok", "team-reader-tok", "team-usage-tok", "self-usage-tok", "agent-tok", "scoped-tok"} {
		if out := e.expect(http.StatusForbidden, http.MethodGet, usageSnapshotPath, tok, nil); strings.Contains(string(out), "SMALL_COUNT") {
			t.Errorf("%s: refusal carries a range: %s", tok, out)
		}
	}
	for _, tok := range []string{"root-tok", "star-tok", "pylon-tok", "usage-key-tok"} {
		e.expect(http.StatusOK, http.MethodGet, usageSnapshotPath, tok, nil)
	}

	for _, path := range []string{"/v1/agents", "/v1/agents/" + e.agentA.ID, "/v1/teams", "/v1/directory/teams"} {
		e.expect(http.StatusForbidden, http.MethodGet, path, "pylon-tok", nil)
	}
}

// The body is exactly one range, over every agent whatever its state.
func TestREST_UsageSnapshotBuckets(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	check := func(n int, bucket string) {
		t.Helper()
		if got, err := e.store.CountAgents(ctx); err != nil || got != n {
			t.Fatalf("CountAgents = %d, %v, want %d", got, err, n)
		}
		out := e.expect(http.StatusOK, http.MethodGet, usageSnapshotPath, "root-tok", nil)
		// The whole body, so no ID, name or count can be in it. ProtoJSON
		// spacing is not stable, so compare the decoded object.
		var got map[string]any
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%d agents: %s: %v", n, out, err)
		}
		if want := map[string]any{"configured_agents": bucket}; !maps.Equal(got, want) {
			t.Errorf("%d agents: body = %s, want %v", n, out, want)
		}
	}

	agents, err := e.store.ListAgents(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if err := e.store.DeleteAgent(ctx, a.ID, domain.ActorNamed("test")); err != nil {
			t.Fatal(err)
		}
	}
	check(0, "SMALL_COUNT_BUCKET_ZERO")

	// The schema wants a team for every agent; a row with an empty ID allows
	// agents whose TeamID is empty, which is how Hive reads "no team".
	if err := e.store.CreateTeam(ctx, &domain.Team{Name: "no-team"}); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 22; n++ {
		a := &domain.Agent{ID: fmt.Sprintf("secret-agent-%d", n), Name: fmt.Sprintf("secret-name-%d", n)}
		if n%2 == 0 {
			a.TeamID = e.teamA.ID
		}
		if err := e.store.CreateAgent(ctx, a); err != nil {
			t.Fatal(err)
		}
		// Half of the agents have no team and a third are disabled, so leaving
		// either out of the count changes the range.
		if n%3 == 0 {
			sw := a.Switch
			sw.Enabled = false
			if err := e.store.UpdateAgentSwitch(ctx, a.ID, &sw); err != nil {
				t.Fatal(err)
			}
		}
		switch n {
		case 1, 5:
			check(n, "SMALL_COUNT_BUCKET_ONE_TO_FIVE")
		case 6, 20:
			check(n, "SMALL_COUNT_BUCKET_SIX_TO_TWENTY")
		case 21, 22:
			check(n, "SMALL_COUNT_BUCKET_TWENTY_ONE_PLUS")
		}
	}
}

type failingUsageStore struct{ domain.Store }

func (failingUsageStore) CountAgents(context.Context) (int, error) {
	return 0, errors.New("database is gone")
}

// A failed count is an error, never the range of zero.
func TestREST_UsageSnapshotStoreError(t *testing.T) {
	store, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	e := newDBPolicyEnvOn(t, failingUsageStore{store}, []string{"root-admin"})
	if out := e.expect(http.StatusInternalServerError, http.MethodGet, usageSnapshotPath, "root-tok", nil); strings.Contains(string(out), "SMALL_COUNT") {
		t.Errorf("error carries a range: %s", out)
	}
}
