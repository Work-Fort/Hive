// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const principalsPath = "/v1/directory/principals"

type directoryScopeEnv struct {
	*dbPolicyEnv
	teamB *domain.Team
	// all is every "kind:principal" of the directory once every token below
	// has been used.
	all []string
}

// newDirectoryScopeEnv has these principals besides the two agents whose
// primary team is team-a:
//
//	sub-ann, sub-amy   team-a
//	sub-bob            team-b
//	sub-both           team-a, team-b
//	sub-lone           no team
//	agent-both         team-b (primary), team-a
//	agent-bee          team-b (primary)
func newDirectoryScopeEnv(t *testing.T, store domain.Store) *directoryScopeEnv {
	t.Helper()
	e := &directoryScopeEnv{dbPolicyEnv: newDBPolicyEnvOn(t, store, []string{"root-admin"})}
	ctx := context.Background()
	e.teamB = &domain.Team{ID: NewID("tm"), Name: "team-b"}
	must(t, store.CreateTeam(ctx, e.teamB))
	for _, id := range []string{"agent-both", "agent-bee"} {
		must(t, store.CreateAgent(ctx, &domain.Agent{ID: id, Name: "Name of " + id, TeamID: e.teamB.ID}))
	}
	for sub, teams := range map[string][]string{
		"sub-ann": {e.teamA.ID}, "sub-amy": {e.teamA.ID}, "sub-bob": {e.teamB.ID}, "sub-both": {e.teamA.ID, e.teamB.ID}, "sub-lone": nil,
	} {
		name := strings.TrimPrefix(sub, "sub-")
		// The token claims a group named like the other team: it counts for nothing.
		id := hiveauth.Identity{Subject: sub, Username: name, Name: "Name of " + sub, Groups: []string{"team-b"}, AuthMethod: "oidc"}
		e.tokens[name] = id
		must(t, store.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: sub, Username: name, DisplayName: id.Name, Groups: id.Groups}))
		for _, team := range teams {
			must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: team, Kind: domain.MemberKindUser, Principal: sub, Username: name}))
		}
		e.all = append(e.all, "user:"+sub)
	}
	must(t, store.UpsertTeamMember(ctx, &domain.TeamMember{TeamID: e.teamA.ID, Kind: domain.MemberKindAgent, Principal: "agent-both"}))
	// Seen once root-tok is used, which grant does.
	must(t, store.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-root", Username: "root-admin"}))
	e.all = append(e.all, "user:sub-root", "agent:"+e.agentA.ID, "agent:"+e.opsName, "agent:agent-both", "agent:agent-bee")
	slices.Sort(e.all)
	return e
}

func (e *directoryScopeEnv) service(name, method string, scopes ...string) {
	e.tokens[name] = hiveauth.Identity{Subject: name, Username: name, AuthMethod: method, Scopes: scopes}
}

// read returns the directory and its sorted "kind:principal" list.
func (e *directoryScopeEnv) read(token, query string) (principalDirectoryBody, []string) {
	e.t.Helper()
	rr := e.getDirectory(principalsPath+query, token, "")
	if rr.Code != http.StatusOK || rr.Header().Get("Cache-Control") != "private, no-store" {
		e.t.Fatalf("%s: %d, Cache-Control %q: %s", token, rr.Code, rr.Header().Get("Cache-Control"), rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "null") {
		e.t.Errorf("%s: null in %s", token, rr.Body.String())
	}
	d := decode[principalDirectoryBody](e.t, rr.Body.Bytes())
	got := []string{}
	for _, p := range d.Principals {
		got = append(got, p.Kind+":"+p.Principal)
	}
	slices.Sort(got)
	return d, got
}

func (e *directoryScopeEnv) want(token string, want ...string) {
	e.t.Helper()
	slices.Sort(want)
	if _, got := e.read(token, ""); !slices.Equal(got, want) {
		e.t.Errorf("%s sees %v, want %v", token, got, want)
	}
}

func TestPrincipalDirectory_FullOnlyWithGlobalDirectoryRead(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDirectoryScopeEnv(t, store)
		for _, name := range []string{"svc-dir", "svc-star", "svc-manage", "svc-reader", "svc-team", "svc-self", "svc-none"} {
			e.service(name, "mtls")
		}
		e.service("key-dir", "api_key", "directory:read")
		e.service("key-other", "api_key", "team:read")
		e.tokens["key-dir"] = withName(e.tokens["key-dir"], "svc-dir")
		e.tokens["key-other"] = withName(e.tokens["key-other"], "svc-dir")

		e.want("svc-dir")
		e.grant("svc-dir", "*", "directory:read")
		e.grant("svc-star", "*", "*")
		e.grant("svc-reader", "*", "agent:read", "team:read", "team:manage", "agent:manage", "policy:read")
		e.grant("svc-manage", "*", "policy:manage")
		e.grant("svc-team", "team-a", "directory:read", "team:read", "agent:read")
		e.grant("svc-self", "self", "directory:read")
		// An agent and a person with rights on their own team only.
		e.grant(e.agentA.ID, "team-a", "directory:read", "agent:read", "team:read")
		e.grant(e.agentA.ID, "self", "directory:read")
		e.grant("sub-ann", "team-a", "directory:read", "team:read")
		e.grant("sub-ann", "*", "agent:read", "team:read")

		for _, tok := range []string{"root-tok", "svc-dir", "svc-star", "svc-manage", "key-dir"} {
			e.want(tok, e.all...)
			d, _ := e.read(tok, "")
			for _, p := range d.Principals {
				if p.Principal == "agent-both" && (p.TeamID != e.teamB.ID || !slices.Equal(p.Teams, []string{"team-a", "team-b"})) {
					t.Errorf("%s: agent-both = %+v", tok, p)
				}
			}
		}
		for _, tok := range []string{"svc-reader", "svc-team", "svc-self", "svc-none", "key-other"} {
			e.want(tok)
		}
		teamA := []string{"user:sub-ann", "user:sub-amy", "user:sub-both", "agent:" + e.agentA.ID, "agent:" + e.opsName, "agent:agent-both"}
		e.want("ann", teamA...)
		e.want("agent-tok", teamA...)
	})
}

func withName(id hiveauth.Identity, name string) hiveauth.Identity {
	id.Subject, id.Username = name, name
	return id
}

// Only policy:admin may grant directory:read, whatever the team.
func TestPrincipalDirectory_PolicyManageGrants(t *testing.T) {
	e := newDirectoryScopeEnv(t, mustOpenTestStore(t))
	e.service("operator", "mtls")
	e.grant("operator", "*", "policy:manage", "policy:read")
	for _, team := range []string{"*", "self", "team-a"} {
		for _, c := range []string{"directory:read", "hive:directory:read"} {
			e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "operator",
				map[string]any{"team": team, "principals": []string{"svc-x"}, "capabilities": []string{c}})
		}
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/policy/rules", "operator",
		map[string]any{"team": "*", "principals": []string{"svc-x"}, "capabilities": []string{"team:read"}})
}

func TestPrincipalDirectory_SharedTeamsOnly(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDirectoryScopeEnv(t, store)
		teamA := []string{"user:sub-ann", "user:sub-amy", "user:sub-both", "agent:" + e.agentA.ID, "agent:" + e.opsName, "agent:agent-both"}
		e.service("oidc-agent", hiveauth.AuthMethodOIDCAgent)
		e.tokens["oidc-agent"] = hiveauth.Identity{Subject: "sub-of-agent", Username: e.agentA.ID, AuthMethod: hiveauth.AuthMethodOIDCAgent}
		e.service("agent-key", "api_key")
		e.tokens["agent-key"] = withName(e.tokens["agent-key"], e.agentA.ID)

		for _, tok := range []string{"ann", "agent-tok", "oidc-agent", "agent-key"} {
			e.want(tok, teamA...)
			d, _ := e.read(tok, "")
			for _, p := range d.Principals {
				wantID := ""
				if p.Kind == "agent" && p.Principal != "agent-both" {
					wantID = e.teamA.ID
				}
				if !slices.Equal(p.Teams, []string{"team-a"}) || p.TeamID != wantID {
					t.Errorf("%s: %s has teams %v and team_id %q, want team-a and %q", tok, p.Principal, p.Teams, p.TeamID, wantID)
				}
			}
			if raw := e.getDirectory(principalsPath, tok, "").Body.String(); strings.Contains(raw, "team-b") || strings.Contains(raw, e.teamB.ID) {
				t.Errorf("%s: the directory names team-b: %s", tok, raw)
			}
		}
		// A member of both teams sees both.
		e.want("both", append(teamA, "user:sub-bob", "agent:agent-bee")...)
		// Without a team: only oneself.
		d, _ := e.read("lone", "")
		e.want("lone", "user:sub-lone")
		if len(d.Principals) != 1 || len(d.Principals[0].Teams) != 0 {
			t.Errorf("lone = %+v", d.Principals)
		}

		// The filters work on the visible part, so they reveal nobody else.
		for q, want := range map[string][]string{
			"sub-bob": {}, "Name of agent-bee": {}, "sub-lone": {}, "team-b": {}, e.teamB.ID: {},
			"SUB-AMY": {"user:sub-amy"}, "agent-both": {"agent:agent-both"},
		} {
			if _, got := e.read("ann", "?q="+url.QueryEscape(q)); !slices.Equal(got, want) {
				t.Errorf("q=%s: %v, want %v", q, got, want)
			}
		}
		if _, got := e.read("ann", "?kind=user"); !slices.Equal(got, []string{"user:sub-amy", "user:sub-ann", "user:sub-both"}) {
			t.Errorf("kind=user: %v", got)
		}
		if rr := e.getDirectory(principalsPath, "", ""); rr.Code != http.StatusUnauthorized {
			t.Errorf("unauthenticated = %d", rr.Code)
		}

		e.setAccess(http.StatusOK, "root-tok", e.agentA.ID, stateDisabled)
		for _, tok := range []string{"agent-tok", "oidc-agent", "agent-key"} {
			if rr := e.getDirectory(principalsPath, tok, ""); rr.Code != http.StatusForbidden {
				t.Errorf("%s of a disabled agent = %d", tok, rr.Code)
			}
		}
	})
}

// A person named like an agent gets nothing of the agent's, and a service
// named like a person nothing of the person's.
func TestPrincipalDirectory_SelfNeedsTheRightKind(t *testing.T) {
	e := newDirectoryScopeEnv(t, mustOpenTestStore(t))
	e.tokens["imposter"] = hiveauth.Identity{Subject: "sub-imp", Username: "imp", AuthMethod: "oidc"}
	e.service("sub-ann-service", "mtls")
	e.tokens["sub-ann-service"] = withName(e.tokens["sub-ann-service"], "sub-ann")
	e.want("imposter", "user:sub-imp")
	e.want("sub-ann-service")
}

func TestPrincipalDirectory_ETagIsPerCallerAndMembership(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDirectoryScopeEnv(t, store)
		e.service("svc-one", "mtls")
		e.service("svc-two", "mtls")
		e.service("svc-dir", "mtls")
		e.grant("svc-dir", "*", "directory:read")

		status := func(token, etag string) int {
			t.Helper()
			rr := e.getDirectory(principalsPath, token, `"`+etag+`"`)
			if cc := rr.Header().Get("Cache-Control"); cc != "private, no-store" {
				t.Errorf("%s: %d with Cache-Control %q", token, rr.Code, cc)
			}
			return rr.Code
		}
		// ann and amy get the same list, and so do the two services.
		tags := map[string]string{}
		for _, tok := range []string{"ann", "amy", "agent-tok", "svc-one", "svc-two", "svc-dir"} {
			d, _ := e.read(tok, "")
			tags[tok] = d.ETag
		}
		for owner, etag := range tags {
			for tok := range tags {
				want := http.StatusOK
				if tok == owner {
					want = http.StatusNotModified
				}
				if got := status(tok, etag); got != want {
					t.Errorf("%s with the ETag of %s = %d, want %d", tok, owner, got, want)
				}
			}
		}

		must(t, store.RemoveTeamMember(context.Background(), e.teamA.ID, domain.MemberKindUser, "sub-ann"))
		if got := status("ann", tags["ann"]); got != http.StatusOK {
			t.Errorf("after leaving team-a: %d, want 200", got)
		}
		e.want("ann", "user:sub-ann")
	})
}

func mustOpenTestStore(t *testing.T) domain.Store {
	t.Helper()
	store, err := openTestStore(t)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	return store
}
