// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

type principalDirectoryBody struct {
	ETag       string `json:"etag"`
	Principals []struct {
		Kind        string   `json:"kind"`
		Principal   string   `json:"principal"`
		Username    string   `json:"username"`
		DisplayName string   `json:"display_name"`
		Teams       []string `json:"teams"`
		TeamID      string   `json:"team_id"`
		IsLead      bool     `json:"is_lead"`
	} `json:"principals"`
}

func (e *dbPolicyEnv) getDirectory(path, token, ifNoneMatch string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if ifNoneMatch != "" {
		r.Header.Set("If-None-Match", ifNoneMatch)
	}
	rr := httptest.NewRecorder()
	e.srv.Handler.ServeHTTP(rr, r)
	return rr
}

func TestREST_PrincipalDirectory(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	ctx := context.Background()
	// Rebuild the server with a local-mode human.
	e.srv = NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		LocalHumanSub: "sub-local", Health: NewHealthService(), Store: e.store,
	})

	teamB := &domain.Team{ID: NewID("tm"), Name: "team-b"}
	if err := e.store.CreateTeam(ctx, teamB); err != nil {
		t.Fatal(err)
	}
	// agent-beta reports to agent-alpha-claude: alpha is a lead.
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: "agent-beta", Name: "Beta", TeamID: teamB.ID, LeadID: e.agentA.ID}); err != nil {
		t.Fatal(err)
	}
	// agent-gamma may hold team-a's handle: a lead; also member of team-b twice over.
	if err := e.store.CreateAgent(ctx, &domain.Agent{ID: "agent-gamma", Name: "Gamma", TeamID: teamB.ID}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*domain.TeamMember{
		{TeamID: e.teamA.ID, Kind: domain.MemberKindAgent, Principal: "agent-gamma", CanHoldHandle: true},
		{TeamID: teamB.ID, Kind: domain.MemberKindAgent, Principal: "agent-gamma"},
		{TeamID: e.teamA.ID, Kind: domain.MemberKindUser, Principal: "sub-dana", Username: "dana-team"},
		{TeamID: teamB.ID, Kind: domain.MemberKindUser, Principal: "sub-dana", Username: "dana-team"},
		{TeamID: teamB.ID, Kind: domain.MemberKindUser, Principal: "sub-erin", Username: "erin"},
	} {
		if err := e.store.UpsertTeamMember(ctx, m); err != nil {
			t.Fatalf("member %+v: %v", m, err)
		}
	}
	if err := e.store.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{
		Subject: "sub-dana", Username: "dana", DisplayName: "Dana Doe", Groups: []string{"secret-idp-group"},
	}); err != nil {
		t.Fatal(err)
	}

	// Unauthenticated: rejected.
	if rr := e.getDirectory("/v1/directory/principals", "", ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d", rr.Code)
	}

	// A person and an mTLS agent with directory:read see everything.
	e.grant("user:sub-rita", "*", "directory:read")
	e.grant("agent:"+e.agentA.ID, "*", "hive:directory:read")
	var etag string
	for _, tok := range []string{"reader-tok", "agent-tok"} {
		rr := e.getDirectory("/v1/directory/principals", tok, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: status = %d (%s)", tok, rr.Code, rr.Body.String())
		}
		raw := rr.Body.String()
		if strings.Contains(raw, "groups") || strings.Contains(raw, "secret-idp-group") {
			t.Fatalf("response leaks IdP groups: %s", raw)
		}
		d := decode[principalDirectoryBody](t, rr.Body.Bytes())
		if rr.Header().Get("ETag") != `"`+d.ETag+`"` || d.ETag == "" {
			t.Fatalf("ETag header %q vs body %q", rr.Header().Get("ETag"), d.ETag)
		}
		etag = d.ETag
		var got []string
		for _, p := range d.Principals {
			got = append(got, p.Kind+":"+p.Principal)
			if p.Teams == nil {
				t.Errorf("%s: teams is null", p.Principal)
			}
		}
		want := []string{
			"user:sub-dana", "user:sub-erin", "user:sub-rita", "user:sub-root", "user:sub-local",
			"agent:agent-alpha-claude", "agent:agent-beta", "agent:agent-gamma", "agent:agent-infrastructure-antigravity",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: order = %v, want %v", tok, got, want)
		}
		by := map[string]int{}
		for i, p := range d.Principals {
			by[p.Principal] = i
		}
		dana := d.Principals[by["sub-dana"]]
		if dana.Username != "dana" || dana.DisplayName != "Dana Doe" || !slices.Equal(dana.Teams, []string{"team-a", "team-b"}) ||
			dana.IsLead || dana.TeamID != "" {
			t.Errorf("dana = %+v", dana)
		}
		erin := d.Principals[by["sub-erin"]]
		if erin.Username != "erin" || erin.DisplayName != "" || !slices.Equal(erin.Teams, []string{"team-b"}) {
			t.Errorf("erin = %+v", erin)
		}
		local := d.Principals[by["sub-local"]]
		if local.Username != "" || len(local.Teams) != 0 {
			t.Errorf("local = %+v", local)
		}
		alpha := d.Principals[by["agent-alpha-claude"]]
		if alpha.Username != alpha.Principal || alpha.DisplayName != "agent-alpha" || alpha.TeamID != e.teamA.ID ||
			!slices.Equal(alpha.Teams, []string{"team-a"}) || !alpha.IsLead {
			t.Errorf("alpha = %+v", alpha)
		}
		if beta := d.Principals[by["agent-beta"]]; beta.IsLead || beta.DisplayName != "Beta" || !slices.Equal(beta.Teams, []string{"team-b"}) {
			t.Errorf("beta = %+v", beta)
		}
		if gamma := d.Principals[by["agent-gamma"]]; !gamma.IsLead || gamma.TeamID != teamB.ID || !slices.Equal(gamma.Teams, []string{"team-a", "team-b"}) {
			t.Errorf("gamma = %+v", gamma)
		}
		if ops := d.Principals[by["agent-infrastructure-antigravity"]]; ops.IsLead {
			t.Errorf("ops = %+v", ops)
		}
	}
	if raw := e.getDirectory("/v1/directory/principals", "reader-tok", "").Body.String(); !strings.Contains(raw, `"team_id":"`) ||
		strings.Count(raw, `"team_id"`) != 4 {
		t.Errorf("team_id must be present for the 4 agents only: %s", raw)
	}

	// If-None-Match: 304 with an empty body.
	rr := e.getDirectory("/v1/directory/principals", "reader-tok", `"`+etag+`"`)
	if rr.Code != http.StatusNotModified || rr.Body.Len() != 0 {
		t.Fatalf("conditional = %d %q", rr.Code, rr.Body.String())
	}

	// kind filter.
	rr = e.getDirectory("/v1/directory/principals?kind=agent", "reader-tok", "")
	agents := decode[principalDirectoryBody](t, rr.Body.Bytes())
	if rr.Code != http.StatusOK || len(agents.Principals) != 4 || agents.Principals[0].Kind != "agent" {
		t.Fatalf("kind=agent = %d %s", rr.Code, rr.Body.String())
	}
	if agents.ETag == etag {
		t.Error("kind filter reused the unfiltered ETag")
	}
	if rr := e.getDirectory("/v1/directory/principals?kind=agent", "reader-tok", `"`+etag+`"`); rr.Code != http.StatusOK {
		t.Errorf("unfiltered ETag matched the filtered list: %d", rr.Code)
	}
	rr = e.getDirectory("/v1/directory/principals?kind=user", "reader-tok", "")
	if users := decode[principalDirectoryBody](t, rr.Body.Bytes()); len(users.Principals) != 5 || users.Principals[4].Kind != "user" {
		t.Fatalf("kind=user = %s", rr.Body.String())
	}
	if rr := e.getDirectory("/v1/directory/principals?kind=robot", "reader-tok", ""); rr.Code != http.StatusUnprocessableEntity {
		t.Errorf("kind=robot = %d", rr.Code)
	}

	// q filter: case-insensitive on principal, username, display name.
	for q, want := range map[string][]string{
		"DOE":   {"sub-dana"},
		"erin":  {"sub-erin"},
		"GAMMA": {"agent-gamma"},
		"sub-l": {"sub-local"},
		"zzz":   nil,
	} {
		rr := e.getDirectory("/v1/directory/principals?q="+q, "reader-tok", "")
		d := decode[principalDirectoryBody](t, rr.Body.Bytes())
		var got []string
		for _, p := range d.Principals {
			got = append(got, p.Principal)
		}
		if !slices.Equal(got, want) {
			t.Errorf("q=%s = %v, want %v", q, got, want)
		}
		if q == "zzz" && !strings.Contains(rr.Body.String(), `"principals":[]`) {
			t.Errorf("empty list not serialized as []: %s", rr.Body.String())
		}
	}

	// A change invalidates the ETag.
	if err := e.store.UpsertOIDCPrincipal(ctx, &domain.OIDCPrincipal{Subject: "sub-dana", Username: "dana", DisplayName: "Dana Smith"}); err != nil {
		t.Fatal(err)
	}
	if rr := e.getDirectory("/v1/directory/principals", "reader-tok", `"`+etag+`"`); rr.Code != http.StatusOK {
		t.Errorf("stale ETag = %d", rr.Code)
	}
}
