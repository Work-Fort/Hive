// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// How much of a memory level the caller may read.
const (
	memoryAccessAll  = "all"
	memoryAccessSome = "some"
	memoryAccessNone = "none"
)

type memoryOwnerCount struct {
	ID        string `json:"id" doc:"Team, project or agent ID"`
	Always    int    `json:"always" doc:"Documents with load always"`
	Reference int    `json:"reference" doc:"Documents with load reference"`
}

type memoryLevelCount struct {
	Level     string             `json:"level" doc:"Memory level: org, team, project or agent" enum:"org,team,project,agent"`
	Access    string             `json:"access" doc:"What the caller's grants let it read: all, some (only the owners listed) or none. Unreadable owners are never mentioned." enum:"all,some,none"`
	Always    int                `json:"always" doc:"Readable documents with load always"`
	Reference int                `json:"reference" doc:"Readable documents with load reference"`
	Owners    []memoryOwnerCount `json:"owners" nullable:"false" doc:"Every owner whose memory the caller may read, also without documents; empty for organization memory"`
}

type memoryCountsResponse struct {
	Levels []memoryLevelCount `json:"levels" nullable:"false" doc:"The levels org, team, project and agent, in this order"`
}

type MemoryCountsOutput struct {
	Body memoryCountsResponse
}

// permitted turns an authorization result into whether it allows.
func permitted(err error) (bool, error) {
	if errors.Is(err, domain.ErrPermissionDenied) {
		return false, nil
	}
	return err == nil, err
}

// memoryCounts counts the memory documents the REST caller may read, applying
// the read rule of each level to every owner.
func memoryCounts(ctx context.Context, store domain.Store, authz *AuthzService) ([]memoryLevelCount, error) {
	counts, err := store.CountMemory(ctx)
	if err != nil {
		return nil, err
	}
	type key struct {
		kind  domain.DocumentKind
		owner string
	}
	byOwner := make(map[key]domain.MemoryCount, len(counts))
	for _, c := range counts {
		byOwner[key{c.Kind, c.OwnerID}] = c
	}
	// level starts a level: everyone is the result of authorizing a read of
	// every owner, which decides its access together with the owners added.
	level := func(name string, everyone error) (memoryLevelCount, error) {
		ok, err := permitted(everyone)
		l := memoryLevelCount{Level: name, Access: memoryAccessNone, Owners: []memoryOwnerCount{}}
		if ok {
			l.Access = memoryAccessAll
		}
		return l, err
	}
	add := func(l *memoryLevelCount, owner string, read error) error {
		ok, err := permitted(read)
		if err != nil || !ok {
			return err
		}
		c := byOwner[key{memoryLevelKinds[l.Level], owner}]
		l.Always += c.Always
		l.Reference += c.Reference
		l.Owners = append(l.Owners, memoryOwnerCount{ID: owner, Always: c.Always, Reference: c.Reference})
		if l.Access == memoryAccessNone {
			l.Access = memoryAccessSome
		}
		return nil
	}

	org, err := level(memoryLevelOrg, authz.AuthorizeOrgMemoryRead(ctx))
	if err != nil {
		return nil, err
	}
	if org.Access == memoryAccessAll {
		c := byOwner[key{domain.DocumentKindOrgMemory, ""}]
		org.Always, org.Reference = c.Always, c.Reference
	}

	everyTeam := authz.AuthorizeTeamMemoryRead(ctx, "")
	team, err := level(memoryLevelTeam, everyTeam)
	if err != nil {
		return nil, err
	}
	teams, err := store.ListTeams(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range teams {
		if err := add(&team, t.ID, authz.AuthorizeTeamMemoryRead(ctx, t.ID)); err != nil {
			return nil, err
		}
	}

	project, err := level(memoryLevelProject, everyTeam)
	if err != nil {
		return nil, err
	}
	projects, err := store.ListProjects(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		if err := add(&project, p.ID, authz.AuthorizeProjectMemoryRead(ctx, p)); err != nil {
			return nil, err
		}
	}

	agent, err := level(memoryLevelAgent, authz.AuthorizeREST(ctx, "memory:read", ""))
	if err != nil {
		return nil, err
	}
	agents, err := store.ListAgents(ctx, "")
	if err != nil {
		return nil, err
	}
	// Agent memory is authorized on the agent's team: once per team is enough.
	byTeam := map[string]error{}
	for _, a := range agents {
		read, seen := byTeam[a.TeamID]
		if !seen {
			read = authz.AuthorizeREST(ctx, "memory:read", a.TeamID)
			byTeam[a.TeamID] = read
		}
		if err := add(&agent, a.ID, read); err != nil {
			return nil, err
		}
	}
	return []memoryLevelCount{org, team, project, agent}, nil
}

func registerMemoryCountsRoute(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "count-memory",
		Method:      http.MethodGet,
		Path:        "/v1/memory/counts",
		Summary:     "Count memory documents per level and owner",
		Description: "How many memory documents each level, team, project and agent has, split by load, without " +
			"their titles or content. Counts only what the caller may read (the read rules of each level); " +
			"a level the caller may not read at all has access none.",
		Tags: []string{"Documents"},
	}, func(ctx context.Context, _ *struct{}) (*MemoryCountsOutput, error) {
		levels, err := memoryCounts(ctx, store, authz)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &MemoryCountsOutput{Body: memoryCountsResponse{Levels: levels}}, nil
	})
}
