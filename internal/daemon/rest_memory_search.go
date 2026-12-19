// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// memoryLevelKinds maps the memory levels of search and the memory tools to
// document kinds.
var memoryLevelKinds = map[string]domain.DocumentKind{
	memoryLevelOrg:     domain.DocumentKindOrgMemory,
	memoryLevelTeam:    domain.DocumentKindTeamMemory,
	memoryLevelProject: domain.DocumentKindProjectMemory,
	memoryLevelAgent:   domain.DocumentKindMemory,
}

// memoryKindLevel is the memory level of a document kind.
func memoryKindLevel(kind domain.DocumentKind) string {
	for level, k := range memoryLevelKinds {
		if k == kind {
			return level
		}
	}
	return ""
}

// memoryOwnerID is the team, project or agent that owns a memory document; ""
// for organization memory.
func memoryOwnerID(d *domain.Document) string {
	switch d.Kind {
	case domain.DocumentKindTeamMemory:
		return d.TeamID
	case domain.DocumentKindProjectMemory:
		return d.ProjectID
	case domain.DocumentKindMemory:
		return d.AgentID
	}
	return ""
}

// memorySearchCandidates is how many store hits a search checks for each
// result it may return: hits the caller may not read are dropped afterwards.
const memorySearchCandidates = 10

type SearchMemoryInput struct {
	Q     string `query:"q" required:"true" minLength:"1" doc:"Free-text query: documents must contain every word (or a word starting with it) in their title or content"`
	Level string `query:"level" enum:"org,team,project,agent," doc:"Only memory of this level (default: every level)"`
	Owner string `query:"owner" doc:"Only memory of this team, project or agent (ID or name); not with level org"`
	Limit int    `query:"limit" default:"20" minimum:"1" maximum:"100" doc:"Maximum number of results"`
}

type memorySearchResult struct {
	ID        string    `json:"id" doc:"Document ID"`
	Title     string    `json:"title" doc:"Document title"`
	Level     string    `json:"level" doc:"Memory level: org, team, project or agent" enum:"org,team,project,agent"`
	OwnerID   string    `json:"owner_id" doc:"Owning team, project or agent ID; empty for organization memory"`
	Load      string    `json:"load" doc:"always or reference" enum:"always,reference"`
	Snippet   string    `json:"snippet" doc:"Excerpt of the content around the matches, matched words in **bold**"`
	UpdatedAt time.Time `json:"updated_at" doc:"Last update timestamp"`
}

type SearchMemoryOutput struct {
	Body []memorySearchResult
}

// searchMemory runs q and keeps the hits that readable accepts, up to limit.
func searchMemory(ctx context.Context, store domain.Store, q domain.MemorySearch, limit int,
	readable func(*domain.Document) (bool, error)) ([]memorySearchResult, error) {
	q.Limit = min(limit*memorySearchCandidates, 1000)
	hits, err := store.SearchMemory(ctx, q)
	if err != nil {
		return nil, err
	}
	out := []memorySearchResult{}
	for i := range hits {
		if len(out) >= limit {
			break
		}
		d := &hits[i].Document
		ok, err := readable(d)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		out = append(out, memorySearchResult{
			ID: d.ID, Title: d.Title, Level: memoryKindLevel(d.Kind), OwnerID: memoryOwnerID(d),
			Load: string(documentLoad(d)), Snippet: hits[i].Snippet, UpdatedAt: d.UpdatedAt.UTC(),
		})
	}
	return out, nil
}

// resolveMemoryOwner turns an owner reference (ID or name) of a memory level
// (every level when empty) into its ID; false when no such owner exists.
func resolveMemoryOwner(ctx context.Context, store domain.Store, level, ref string) (string, bool, error) {
	type lookup func() (string, error)
	var tries []lookup
	if level == "" || level == memoryLevelTeam {
		tries = append(tries, func() (string, error) {
			t, err := store.GetTeam(ctx, ref)
			if errors.Is(err, domain.ErrNotFound) {
				t, err = store.LookupTeamByName(ctx, ref)
			}
			if err != nil {
				return "", err
			}
			return t.ID, nil
		})
	}
	if level == "" || level == memoryLevelProject {
		tries = append(tries, func() (string, error) {
			p, err := lookupProject(ctx, store, ref)
			if err != nil {
				return "", err
			}
			return p.ID, nil
		})
	}
	if level == "" || level == memoryLevelAgent {
		tries = append(tries, func() (string, error) {
			a, err := store.GetAgent(ctx, ref)
			if errors.Is(err, domain.ErrNotFound) {
				a, err = store.LookupAgentByName(ctx, ref)
			}
			if err != nil {
				return "", err
			}
			return a.ID, nil
		})
	}
	for _, try := range tries {
		id, err := try()
		if err == nil {
			return id, true, nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return "", false, err
		}
	}
	return "", false, nil
}

// memorySearchQuery builds the store query for a level and owner reference;
// false when the owner does not exist, so nothing can match.
func memorySearchQuery(ctx context.Context, store domain.Store, text, level, owner string) (domain.MemorySearch, bool, error) {
	q := domain.MemorySearch{Query: text}
	if level != "" {
		q.Kinds = []domain.DocumentKind{memoryLevelKinds[level]}
	}
	if owner != "" {
		if level == memoryLevelOrg {
			return q, false, errors.New("owner cannot be combined with level org")
		}
		id, ok, err := resolveMemoryOwner(ctx, store, level, owner)
		if err != nil || !ok {
			return q, false, err
		}
		q.OwnerID = id
	}
	return q, true, nil
}

func registerMemorySearchRoute(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "search-memory",
		Method:      http.MethodGet,
		Path:        "/v1/memory/search",
		Summary:     "Full-text search memory documents",
		Description: "Searches the title and content of the organization, team, project and agent memory documents " +
			"the caller may read (the read rules of each level), with load always or reference, best match first " +
			"(title matches rank above content matches). Agents use it to find reference documents, which " +
			"provisioning leaves out. Fetch a whole document with GET /v1/memory/{id}.",
		Tags: []string{"Documents"},
	}, func(ctx context.Context, input *SearchMemoryInput) (*SearchMemoryOutput, error) {
		if input.Owner != "" && input.Level == memoryLevelOrg {
			return nil, huma.Error422UnprocessableEntity("owner cannot be combined with level org")
		}
		q, ok, err := memorySearchQuery(ctx, store, input.Q, input.Level, input.Owner)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !ok {
			return &SearchMemoryOutput{Body: []memorySearchResult{}}, nil
		}
		results, err := searchMemory(ctx, store, q, input.Limit, func(d *domain.Document) (bool, error) {
			err := authorizeDocument(ctx, store, authz, d, false)
			if errors.Is(err, domain.ErrPermissionDenied) || errors.Is(err, domain.ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &SearchMemoryOutput{Body: results}, nil
	})
}
