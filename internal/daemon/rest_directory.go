// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// capDirectoryRead, granted on every team, gives the whole principal
// directory instead of the caller's part of it.
const capDirectoryRead = "directory:read"

type directoryPrincipal struct {
	Kind        string   `json:"kind" enum:"user,agent" doc:"Principal kind"`
	Principal   string   `json:"principal" doc:"OIDC sub for users, agent ID for agents"`
	Username    string   `json:"username" doc:"Exact Sharkfin username; the agent ID for agents ('' when unknown)"`
	DisplayName string   `json:"display_name" doc:"OIDC display name for users, agent name for agents ('' when unknown)"`
	Teams       []string `json:"teams" doc:"Sorted slugs of the live teams the principal belongs to; without directory:read only those the caller belongs to as well"`
	TeamID      string   `json:"team_id,omitempty" doc:"Primary team ID (agents only); without directory:read only when the caller belongs to that team"`
	IsLead      bool     `json:"is_lead" doc:"Whether the agent leads other agents or may hold a team's Sharkfin handle (always false for users)"`
	// AgentAccessState is part of the ETag, as everything here.
	AgentAccessState string `json:"agent_access_state,omitempty" enum:"AGENT_ACCESS_STATE_ACTIVE,AGENT_ACCESS_STATE_DISABLED" doc:"Whether the agent may act, switched on or not (agents only). Only AGENT_ACCESS_STATE_ACTIVE allows it"`
}

type principalDirectoryResponse struct {
	ETag       string               `json:"etag" doc:"Opaque version of this filtered list; compare for equality only"`
	Principals []directoryPrincipal `json:"principals" doc:"Users first, then agents, each ordered by username"`
}

type PrincipalDirectoryInput struct {
	Kind        string `query:"kind" enum:"user,agent" doc:"Only principals of this kind (both when empty)"`
	Q           string `query:"q" doc:"Case-insensitive substring filter on principal, username or display name"`
	IfNoneMatch string `header:"If-None-Match" doc:"ETag of the caller's copy"`
}

type PrincipalDirectoryOutput struct {
	Status       int
	ETag         string `header:"ETag"`
	CacheControl string `header:"Cache-Control"`
	Body         *principalDirectoryResponse
}

// buildPrincipalDirectory merges the observed OIDC principals, the user
// members of teams (dir), the local-mode human and the registered agents.
func buildPrincipalDirectory(ctx context.Context, store domain.Store, dir *domain.TeamDirectory, localHumanSub string) ([]directoryPrincipal, error) {
	users := map[string]*directoryPrincipal{}
	user := func(sub string) *directoryPrincipal {
		p, ok := users[sub]
		if !ok {
			p = &directoryPrincipal{Kind: string(domain.MemberKindUser), Principal: sub}
			users[sub] = p
		}
		return p
	}

	oidc, err := store.ListOIDCPrincipals(ctx)
	if err != nil {
		return nil, fmt.Errorf("list oidc principals: %w", err)
	}
	for _, o := range oidc {
		p := user(o.Subject)
		p.Username, p.DisplayName = o.Username, o.DisplayName
	}

	agentTeams := map[string][]string{}
	handleHolders := map[string]bool{}
	for _, t := range dir.Teams {
		for _, m := range t.Members {
			switch m.Kind {
			case domain.MemberKindUser:
				if m.Principal == "" {
					continue
				}
				p := user(m.Principal)
				if p.Username == "" {
					p.Username = m.Username
				}
				p.Teams = append(p.Teams, t.Slug)
			case domain.MemberKindAgent:
				agentTeams[m.Principal] = append(agentTeams[m.Principal], t.Slug)
				if m.CanHoldHandle {
					handleHolders[m.Principal] = true
				}
			}
		}
	}

	localSubs := []string{localHumanSub}
	lm, err := store.GetLocalMode(ctx)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, fmt.Errorf("load local mode: %w", err)
	}
	if lm != nil {
		localSubs = append(localSubs, lm.HumanSub)
	}
	for _, sub := range localSubs {
		if sub = strings.TrimSpace(sub); sub != "" {
			user(sub)
		}
	}

	agents, err := store.ListAgents(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	leads := map[string]bool{}
	for _, a := range agents {
		if a.LeadID != "" && a.LeadID != a.ID {
			leads[a.LeadID] = true
		}
	}

	out := make([]directoryPrincipal, 0, len(users)+len(agents))
	for _, p := range users {
		p.Teams = sortedUnique(p.Teams)
		out = append(out, *p)
	}
	for _, a := range agents {
		out = append(out, directoryPrincipal{
			Kind:        string(domain.MemberKindAgent),
			Principal:   a.ID,
			Username:    a.ID,
			DisplayName: a.Name,
			Teams:       sortedUnique(agentTeams[a.ID]),
			TeamID:      a.TeamID,
			IsLead:      leads[a.ID] || handleHolders[a.ID],

			AgentAccessState: accessStateName(a.Access.State),
		})
	}
	slices.SortFunc(out, comparePrincipals)
	return out, nil
}

func comparePrincipals(a, b directoryPrincipal) int {
	rank := func(p directoryPrincipal) int {
		if p.Kind == string(domain.MemberKindUser) {
			return 0
		}
		return 1
	}
	return cmp.Or(
		cmp.Compare(rank(a), rank(b)),
		cmp.Compare(strings.ToLower(cmp.Or(a.Username, a.Principal)), strings.ToLower(cmp.Or(b.Username, b.Principal))),
		cmp.Compare(a.Principal, b.Principal),
	)
}

// directoryView is the part of the principal directory that a caller may see.
type directoryView struct {
	// Scope keeps two callers' ETags apart, also when their lists are equal.
	Scope string
	// full: everything. The other fields are then unused.
	full bool
	// kind and principal are the caller's own entry ("" when it has none).
	kind, principal string
	// teamSlugs and teamIDs are the live teams the caller belongs to.
	teamSlugs, teamIDs map[string]bool
}

// callerDirectoryView works out what the REST caller may see. Its teams come
// from dir alone, never from token claims.
func callerDirectoryView(ctx context.Context, authz *AuthzService, dir *domain.TeamDirectory) (*directoryView, error) {
	full, err := authz.ReadsFullDirectory(ctx)
	if err != nil {
		return nil, err
	}
	if full {
		return &directoryView{Scope: "full", full: true}, nil
	}
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return nil, fmt.Errorf("%w: missing authenticated identity", domain.ErrPermissionDenied)
	}
	v := &directoryView{teamSlugs: map[string]bool{}, teamIDs: map[string]bool{}}
	if id.IsHuman() {
		v.kind, v.principal = string(domain.MemberKindUser), id.Subject
	} else {
		agent, err := authz.callerAgent(ctx)
		if err != nil {
			return nil, err
		}
		if agent == nil { // a service: no entry and no teams
			v.Scope = "scoped:service:" + id.CanonicalName()
			return v, nil
		}
		v.kind, v.principal = string(domain.MemberKindAgent), agent.ID
	}
	v.Scope = "scoped:" + v.kind + ":" + v.principal
	if v.principal == "" {
		return v, nil
	}
	for _, t := range dir.Teams {
		if slices.ContainsFunc(t.Members, func(m domain.TeamMember) bool {
			return string(m.Kind) == v.kind && m.Principal == v.principal
		}) {
			v.teamSlugs[t.Slug], v.teamIDs[t.ID] = true, true
		}
	}
	return v, nil
}

// apply returns the principals that the caller may see: itself and those it
// shares a team with, without any trace of the teams it isn't in.
func (v *directoryView) apply(in []directoryPrincipal) []directoryPrincipal {
	if v.full {
		return in
	}
	out := make([]directoryPrincipal, 0)
	for _, p := range in {
		shared := make([]string, 0, len(p.Teams))
		for _, slug := range p.Teams {
			if v.teamSlugs[slug] {
				shared = append(shared, slug)
			}
		}
		self := v.principal != "" && p.Kind == v.kind && p.Principal == v.principal
		if !self && len(shared) == 0 {
			continue
		}
		p.Teams = shared
		if !v.teamIDs[p.TeamID] {
			p.TeamID = ""
		}
		out = append(out, p)
	}
	return out
}

// filterPrincipals keeps the principals of kind (any when empty) that contain
// q, case-insensitively, in their principal, username or display name.
func filterPrincipals(in []directoryPrincipal, kind, q string) []directoryPrincipal {
	q = strings.ToLower(q)
	out := make([]directoryPrincipal, 0, len(in))
	for _, p := range in {
		if kind != "" && p.Kind != kind {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(p.Principal), q) &&
			!strings.Contains(strings.ToLower(p.Username), q) &&
			!strings.Contains(strings.ToLower(p.DisplayName), q) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// principalDirectoryETag hashes the caller's scope, the filter and the returned
// list, so equal lists of different callers or filters never share an ETag.
func principalDirectoryETag(scope, kind, q string, principals []directoryPrincipal) (string, error) {
	content, err := json.Marshal(struct {
		Scope      string               `json:"scope"`
		Kind       string               `json:"kind"`
		Q          string               `json:"q"`
		Principals []directoryPrincipal `json:"principals"`
	}{scope, kind, q, principals})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(content)
	return fmt.Sprintf("p-%x", sum[:16]), nil
}

func registerDirectoryRoutes(api huma.API, store domain.Store, authz *AuthzService, localHumanSub string) {
	huma.Register(api, huma.Operation{
		OperationID: "get-principal-directory",
		Method:      http.MethodGet,
		Path:        "/v1/directory/principals",
		Summary:     "Get the principal directory",
		Description: "Humans (observed OIDC principals, user team members and the local-mode user) and registered agents, with their team slugs. " +
			"A global directory:read gives all of them. Any other authenticated caller gets itself and those it currently shares a team with, " +
			"and of their teams only the shared ones; kind and q search only that part. " +
			"Send the last ETag in If-None-Match to get 304 when nothing changed.",
		Tags: []string{"Directory"},
	}, func(ctx context.Context, input *PrincipalDirectoryInput) (*PrincipalDirectoryOutput, error) {
		// One snapshot decides both the caller's teams and everyone else's.
		dir, err := store.GetTeamDirectory(ctx)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, mapDomainErr(fmt.Errorf("load team directory: %w", err))
		}
		if dir == nil {
			dir = &domain.TeamDirectory{}
		}
		view, err := callerDirectoryView(ctx, authz, dir)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		all, err := buildPrincipalDirectory(ctx, store, dir, localHumanSub)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		// Hidden principals go before the search, or q would reveal them.
		q := strings.TrimSpace(input.Q)
		principals := filterPrincipals(view.apply(all), input.Kind, q)
		etag, err := principalDirectoryETag(view.Scope, input.Kind, q, principals)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &PrincipalDirectoryOutput{
			Status: http.StatusOK,
			ETag:   `"` + etag + `"`,
			// The answer depends on the caller.
			CacheControl: "private, no-store",
			Body:         &principalDirectoryResponse{ETag: etag, Principals: principals},
		}
		if etagMatches(input.IfNoneMatch, etag) {
			out.Status, out.Body = http.StatusNotModified, nil
		}
		return out, nil
	})
}
