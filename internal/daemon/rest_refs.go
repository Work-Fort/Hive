// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"cmp"
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// docRefIDPattern matches the document ids POST /v1/refs looks up; others are
// ignored.
var docRefIDPattern = regexp.MustCompile(`^doc_[0-9a-f]{16}$`)

type RefsInput struct {
	Body struct {
		IDs []string `json:"ids" maxItems:"100" doc:"Entity IDs to resolve; unknown, malformed or unauthorized IDs are omitted"`
	}
}

// EntityRef is the display metadata of one entity, for entity pills. It is
// exported because Huma omits embedded unexported structs from the schema.
type EntityRef struct {
	ID       string `json:"id"`
	Kind     string `json:"kind" doc:"memory_doc or role_doc"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Status   string `json:"status" doc:"org, team, project, agent or role"`
	Tone     string `json:"tone"`
	URL      string `json:"url" doc:"Service-rooted deep link"`
}

type RefsOutput struct {
	Body struct {
		Refs map[string]EntityRef `json:"refs"`
	}
}

func registerRefRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	registerDocumentSearchRoute(api, store, authz)
	huma.Register(api, huma.Operation{
		OperationID: "resolve-refs",
		Method:      http.MethodPost,
		Path:        "/v1/refs",
		Summary:     "Resolve entity IDs to display metadata",
		Description: "Resolves up to 100 document IDs to titles and deep links. " +
			"Unknown, malformed and unauthorized IDs are silently omitted.",
		Tags: []string{"Refs"},
	}, func(ctx context.Context, input *RefsInput) (*RefsOutput, error) {
		out := &RefsOutput{}
		out.Body.Refs = map[string]EntityRef{}

		seen := make(map[string]bool, len(input.Body.IDs))
		var ids []string
		for _, id := range input.Body.IDs {
			if seen[id] || !docRefIDPattern.MatchString(id) {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			return out, nil
		}

		docs, err := store.GetDocumentsMetaByIDs(ctx, ids)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		names := ownerNames{store: store, cache: map[string]string{}}
		for _, doc := range docs {
			if authorizeDocument(ctx, store, authz, doc, false) != nil {
				continue
			}
			ref, ok := docRef(ctx, &names, doc)
			if ok {
				out.Body.Refs[doc.ID] = ref
			}
		}
		return out, nil
	})
}

type ListDocumentsInput struct {
	Q     string `query:"q" doc:"Case-insensitive search: exact id, id prefix, then title substring"`
	Kind  string `query:"kind" doc:"Only documents of this kind (default: all)" enum:"org_memory,team_memory,project_memory,memory,role"`
	Limit int    `query:"limit" default:"15" minimum:"1" maximum:"50" doc:"Maximum number of results"`
}

// documentItem is a document search result: its entity ref and update time.
type documentItem struct {
	EntityRef
	UpdatedAt time.Time `json:"updated_at"`
}

type ListDocumentsOutput struct {
	Body struct {
		Items []documentItem `json:"items"`
	}
}

func registerDocumentSearchRoute(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "search-documents",
		Method:      http.MethodGet,
		Path:        "/v1/documents",
		Summary:     "Search documents readable by the caller",
		Description: "Lists the memory and role documents the caller may read across all scopes. " +
			"Without q, the most recently updated first; with q, exact id matches first, then id " +
			"prefix matches, then title substring matches, each most recently updated first. " +
			"Unreadable documents are silently omitted.",
		Tags: []string{"Documents"},
	}, func(ctx context.Context, input *ListDocumentsInput) (*ListDocumentsOutput, error) {
		docs, err := store.ListDocumentsMeta(ctx, domain.DocumentKind(input.Kind))
		if err != nil {
			return nil, mapDomainErr(err)
		}
		q := strings.ToLower(strings.TrimSpace(input.Q))
		type ranked struct {
			doc  *domain.Document
			rank int
		}
		var matches []ranked
		for _, doc := range docs {
			rank, ok := documentSearchRank(doc, q)
			if !ok {
				continue
			}
			if authorizeDocument(ctx, store, authz, doc, false) != nil {
				continue
			}
			matches = append(matches, ranked{doc, rank})
		}
		slices.SortStableFunc(matches, func(a, b ranked) int {
			return cmp.Or(cmp.Compare(a.rank, b.rank), b.doc.UpdatedAt.Compare(a.doc.UpdatedAt), cmp.Compare(a.doc.ID, b.doc.ID))
		})

		out := &ListDocumentsOutput{}
		out.Body.Items = []documentItem{}
		names := ownerNames{store: store, cache: map[string]string{}}
		for _, m := range matches {
			if len(out.Body.Items) >= input.Limit {
				break
			}
			if ref, ok := docRef(ctx, &names, m.doc); ok {
				out.Body.Items = append(out.Body.Items, documentItem{EntityRef: ref, UpdatedAt: m.doc.UpdatedAt.UTC()})
			}
		}
		return out, nil
	})
}

// documentSearchRank ranks doc against the lowercased query q: 0 for an exact
// id match, 1 for an id prefix, 2 for a title substring; false when it does
// not match. An empty q matches every document with rank 0.
func documentSearchRank(doc *domain.Document, q string) (int, bool) {
	id := strings.ToLower(doc.ID)
	switch {
	case q == "" || id == q:
		return 0, true
	case strings.HasPrefix(id, q):
		return 1, true
	case strings.Contains(strings.ToLower(doc.Title), q):
		return 2, true
	}
	return 0, false
}

// docRef maps a document to its entity ref; false for unknown kinds.
func docRef(ctx context.Context, names *ownerNames, doc *domain.Document) (EntityRef, bool) {
	ref := EntityRef{ID: doc.ID, Kind: "memory_doc", Title: doc.Title, Tone: "neutral", URL: "/hive/documents/" + doc.ID}
	switch doc.Kind {
	case domain.DocumentKindOrgMemory:
		ref.Status, ref.Subtitle = "org", "Organization memory"
	case domain.DocumentKindTeamMemory:
		ref.Status, ref.Subtitle = "team", "Team: "+names.get(ctx, "team", doc.TeamID)
	case domain.DocumentKindProjectMemory:
		ref.Status, ref.Subtitle = "project", "Project: "+names.get(ctx, "project", doc.ProjectID)
	case domain.DocumentKindMemory:
		ref.Status, ref.Subtitle = "agent", "Agent: "+names.get(ctx, "agent", doc.AgentID)
	case domain.DocumentKindRole:
		ref.Kind, ref.Status, ref.Subtitle = "role_doc", "role", "Role: "+names.get(ctx, "role", doc.RoleID)
	default:
		return EntityRef{}, false
	}
	return ref, true
}

// ownerNames looks up document owner names once per request, falling back to
// the owner's ID when it cannot be read.
type ownerNames struct {
	store domain.Store
	cache map[string]string
}

func (n *ownerNames) get(ctx context.Context, kind, id string) string {
	key := kind + "/" + id
	if name, ok := n.cache[key]; ok {
		return name
	}
	name := id
	switch kind {
	case "team":
		if t, err := n.store.GetTeam(ctx, id); err == nil && t.Name != "" {
			name = t.Name
		}
	case "project":
		if p, err := n.store.GetProject(ctx, id); err == nil && p.Name != "" {
			name = p.Name
		}
	case "agent":
		if a, err := n.store.GetAgent(ctx, id); err == nil && a.Name != "" {
			name = a.Name
		}
	case "role":
		if r, err := n.store.GetRole(ctx, id); err == nil && r.Name != "" {
			name = r.Name
		}
	}
	n.cache[key] = name
	return name
}
