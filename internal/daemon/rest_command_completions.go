// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	docCompletionsPath   = "/v1/commands/docs/completions"
	agentCompletionsPath = "/v1/commands/agents/completions"

	// completionQueryMaxBytes and completionMaxItems are the limits of
	// SlashCommand.completions_endpoint (command.proto).
	completionQueryMaxBytes = 256
	completionMaxItems      = 15
)

type CompletionsInput struct {
	Q     string `query:"q" doc:"What the user typed, at most 256 bytes of UTF-8; empty lists without a filter"`
	Limit int    `query:"limit" default:"10" doc:"Maximum number of items, 1 to 15"`
}

// query validates the input and returns the trimmed query.
func (i *CompletionsInput) query() (string, error) {
	if len(i.Q) > completionQueryMaxBytes || !utf8.ValidString(i.Q) {
		return "", huma.Error400BadRequest(fmt.Sprintf("q must be at most %d bytes of UTF-8", completionQueryMaxBytes))
	}
	if i.Limit < 1 || i.Limit > completionMaxItems {
		return "", huma.Error400BadRequest(fmt.Sprintf("limit must be from 1 to %d", completionMaxItems))
	}
	return strings.TrimSpace(i.Q), nil
}

type completionsBody struct {
	protoBody[commonv1.SlashCommandCompletionsResponse, *commonv1.SlashCommandCompletionsResponse]
}

func (b completionsBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.Message()) }

type CompletionsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         completionsBody
}

func completionsOutput(items []*commonv1.SlashCommandCompletion) *CompletionsOutput {
	// The items depend on what the caller may see.
	out := &CompletionsOutput{CacheControl: "no-store"}
	out.Body.Msg = &commonv1.SlashCommandCompletionsResponse{Items: items}
	return out
}

// completionRank ranks an entity against the query q, best first: exact ID,
// exact name, the same in another case, ID prefix, name prefix, then a
// substring of either. It is false when q doesn't match. An empty q matches
// everything equally.
func completionRank(q, id, name string) (int, bool) {
	lq, lid, lname := strings.ToLower(q), strings.ToLower(id), strings.ToLower(name)
	for rank, ok := range []bool{
		q == "" || id == q,
		name == q,
		lid == lq,
		lname == lq,
		strings.HasPrefix(lid, lq),
		strings.HasPrefix(lname, lq),
		strings.Contains(lid, lq) || strings.Contains(lname, lq),
	} {
		if ok {
			return rank, true
		}
	}
	return 0, false
}

// completionRoute is the route of one entity below prefix, relative to Hive's
// UI. It is false for an ID that can't be a single safe path segment: readers
// refuse such routes.
func completionRoute(prefix, id string) (string, bool) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) {
		return "", false
	}
	return prefix + url.PathEscape(id), true
}

// plainLine makes s a single line of text.
func plainLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func registerCompletionRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Commands"}

	huma.Register(api, huma.Operation{
		OperationID: "complete-command-docs",
		Method:      http.MethodGet,
		Path:        docCompletionsPath,
		Summary:     "Complete the /doc slash command",
		Description: "Documents the caller may read whose ID or title matches q, exact matches first, then the most recently updated. " +
			"Memory that is switched off (for its owner or for the calling agent) is left out, like documents the caller may not read. " +
			"400 when q is longer than 256 bytes or limit is outside 1 to 15.",
		Tags: tags,
	}, func(ctx context.Context, input *CompletionsInput) (*CompletionsOutput, error) {
		q, err := input.query()
		if err != nil {
			return nil, err
		}
		items, err := completeDocs(ctx, store, authz, q, input.Limit)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return completionsOutput(items), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "complete-command-agents",
		Method:      http.MethodGet,
		Path:        agentCompletionsPath,
		Summary:     "Complete the /agent slash command",
		Description: "Agents the caller may read (agent:manage, agent:configure or agent:read on their team) whose ID or name matches q, exact matches first, then by name. " +
			"Other agents are left out. 400 when q is longer than 256 bytes or limit is outside 1 to 15.",
		Tags: tags,
	}, func(ctx context.Context, input *CompletionsInput) (*CompletionsOutput, error) {
		q, err := input.query()
		if err != nil {
			return nil, err
		}
		items, err := completeAgents(ctx, store, authz, q, input.Limit)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return completionsOutput(items), nil
	})
}

// ranked is a match of a completion query.
type ranked[T any] struct {
	v    T
	rank int
}

func completeDocs(ctx context.Context, store domain.Store, authz *AuthzService, q string, limit int) ([]*commonv1.SlashCommandCompletion, error) {
	docs, err := store.ListDocumentsMeta(ctx, "")
	if err != nil {
		return nil, err
	}
	var matches []ranked[*domain.Document]
	for _, d := range docs {
		if rank, ok := completionRank(q, d.ID, d.Title); ok {
			matches = append(matches, ranked[*domain.Document]{d, rank})
		}
	}
	slices.SortFunc(matches, func(a, b ranked[*domain.Document]) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), b.v.UpdatedAt.Compare(a.v.UpdatedAt), cmp.Compare(a.v.ID, b.v.ID))
	})

	var items []*commonv1.SlashCommandCompletion
	names := ownerNames{store: store, cache: map[string]string{}}
	for _, m := range matches {
		if len(items) >= limit {
			break
		}
		visible, err := docCompletable(ctx, store, authz, m.v)
		if err != nil {
			return nil, err
		}
		if !visible {
			continue
		}
		ref, ok := docRef(ctx, &names, m.v)
		route, safe := completionRoute("/documents/", m.v.ID)
		if !ok || !safe {
			continue
		}
		items = append(items, &commonv1.SlashCommandCompletion{
			Id: ref.ID, Label: plainLine(ref.Title), Subtitle: plainLine(ref.Subtitle),
			Badge: ref.Status, Tone: ref.Tone, Route: route,
		})
	}
	return items, nil
}

// docCompletable reports whether the caller may read doc and, for memory,
// whether memory is on for both its owner and the caller.
func docCompletable(ctx context.Context, store domain.Store, authz *AuthzService, doc *domain.Document) (bool, error) {
	err := authorizeDocument(ctx, store, authz, doc, false)
	if err == nil {
		err = memorySwitchStore{Store: store}.checkSwitch(ctx, doc)
	}
	if errors.Is(err, domain.ErrPermissionDenied) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrMemoryDisabled) {
		return false, nil
	}
	return err == nil, err
}

func completeAgents(ctx context.Context, store domain.Store, authz *AuthzService, q string, limit int) ([]*commonv1.SlashCommandCompletion, error) {
	agents, err := store.ListAgents(ctx, "")
	if err != nil {
		return nil, err
	}
	canRead := agentTeamReader(ctx, authz)
	var matches []ranked[*domain.Agent]
	for _, a := range agents {
		if rank, ok := completionRank(q, a.ID, a.Name); ok && canRead(a.TeamID) {
			matches = append(matches, ranked[*domain.Agent]{a, rank})
		}
	}
	if len(matches) == 0 {
		return nil, nil
	}
	slices.SortFunc(matches, func(a, b ranked[*domain.Agent]) int {
		return cmp.Or(
			cmp.Compare(a.rank, b.rank),
			cmp.Compare(strings.ToLower(cmp.Or(a.v.Name, a.v.ID)), strings.ToLower(cmp.Or(b.v.Name, b.v.ID))),
			cmp.Compare(a.v.ID, b.v.ID),
		)
	})
	teams, err := store.ListTeams(ctx)
	if err != nil {
		return nil, err
	}
	teamByID := make(map[string]*domain.Team, len(teams))
	for _, tm := range teams {
		teamByID[tm.ID] = tm
	}

	var items []*commonv1.SlashCommandCompletion
	for _, m := range matches {
		if len(items) >= limit {
			break
		}
		a := m.v
		route, safe := completionRoute("/agents/", a.ID)
		if !safe {
			continue
		}
		badge, tone := "disabled", "neutral"
		if a.Switch.Enabled && a.Access.Allowed() {
			badge, tone = "enabled", "success"
		}
		items = append(items, &commonv1.SlashCommandCompletion{
			Id: a.ID, Label: plainLine(cmp.Or(a.Name, a.ID)), Subtitle: plainLine(teamLabel(teamByID[a.TeamID], a.TeamID)),
			Badge: badge, Tone: tone, Route: route,
		})
	}
	return items, nil
}
