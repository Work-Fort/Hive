// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Model issue reasons.
const (
	ModelIssueUnavailable = "unavailable"
	ModelIssueHidden      = "hidden"
)

type modelIssueTeam struct {
	ID               string `json:"id" doc:"Team ID"`
	Name             string `json:"name" doc:"Team name"`
	InheritingAgents int    `json:"inheriting_agents" doc:"Agents of the team that use the team's default model"`
}

type modelIssueAgent struct {
	ID     string `json:"id" doc:"Agent ID"`
	Name   string `json:"name" doc:"Agent name"`
	TeamID string `json:"team_id" doc:"Team of the agent"`
}

type modelIssue struct {
	ID          string            `json:"id" doc:"Stable while the model is not offered, whoever is affected; new when the model came back and is dropped again"`
	Account     string            `json:"account" doc:"Provider account"`
	Model       string            `json:"model" doc:"Model ID"`
	DisplayName string            `json:"display_name,omitempty" doc:"Display name reported by the account"`
	Reason      string            `json:"reason" enum:"unavailable,hidden" doc:"unavailable: gone from the provider's list; hidden: hidden by an admin. unavailable when both apply"`
	Since       time.Time         `json:"since" doc:"When the model stopped being offered (the earlier time when both reasons apply)"`
	URL         string            `json:"url,omitempty" doc:"The filtered list in Hive's web pages, opened on this issue (only with --public-url)"`
	Teams       []modelIssueTeam  `json:"teams" doc:"Teams whose default profile uses the model"`
	Agents      []modelIssueAgent `json:"agents" doc:"Agents whose own profile selects the model"`
}

// ModelIssuesOutput is the model-issues list.
type ModelIssuesOutput struct {
	Body struct {
		Issues []modelIssue `json:"issues" doc:"One entry per account and model that is no longer offered and that someone uses"`
	}
}

// ModelIssueID derives the ID of an issue from account, model and since: it
// stays the same while the model is not offered, and changes when the model
// came back and was dropped again.
func ModelIssueID(account, model string, since time.Time) string {
	sum := sha256.Sum256([]byte(account + "\x00" + model + "\x00" + since.UTC().Format(time.RFC3339Nano)))
	return "mi_" + hex.EncodeToString(sum[:8])
}

// ValidatePublicURL checks --public-url: absolute https (http for single-host
// mode), no query or fragment. It returns the URL without a trailing slash.
func ValidatePublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return "", &publicURLError{raw: raw}
	}
	return strings.TrimRight(raw, "/"), nil
}

type publicURLError struct{ raw string }

func (e *publicURLError) Error() string {
	return "--public-url must be an absolute https:// (or http://) address without query or fragment"
}

// modelStatus is whether and since when an account's model is not offered.
func modelStatus(models []*domain.DiscoveredModel, presets []*domain.ModelPreset, provider, model string) (reason string, since time.Time, display string, ok bool) {
	var unavailable, hidden *time.Time
	for _, m := range models {
		if m.ModelID == model {
			display = m.DisplayName
			unavailable = m.UnavailableSince
		}
	}
	for _, p := range presets {
		if p == nil || !p.Hidden || !p.Matches(provider, model) {
			continue
		}
		t := p.UpdatedAt
		if p.HiddenSince != nil {
			t = *p.HiddenSince
		}
		if hidden == nil || t.Before(*hidden) {
			t := t
			hidden = &t
		}
	}
	switch {
	case unavailable != nil && hidden != nil:
		since = *unavailable
		if hidden.Before(since) {
			since = *hidden
		}
		return ModelIssueUnavailable, since, display, true
	case unavailable != nil:
		return ModelIssueUnavailable, *unavailable, display, true
	case hidden != nil:
		return ModelIssueHidden, *hidden, display, true
	}
	return "", time.Time{}, display, false
}

// ModelIssues lists the models no longer offered that agents or teams use,
// limited to the teams canRead accepts. Any failure is an error.
func ModelIssues(ctx context.Context, store domain.Store, canRead func(teamID string) bool, publicURL string) ([]modelIssue, error) {
	teams, err := store.ListTeams(ctx)
	if err != nil {
		return nil, err
	}
	presets, err := store.ListModelPresets(ctx)
	if err != nil {
		return nil, err
	}
	teamName := map[string]string{}
	teamProfile := map[string]*domain.ProfileSpec{}
	for _, t := range teams {
		teamName[t.ID] = t.Name
		tp, err := store.GetTeamProfile(ctx, t.ID)
		if err == nil {
			teamProfile[t.ID] = &tp.ProfileSpec
		} else if !isNotFound(err) {
			return nil, err
		}
	}
	agents, err := store.ListAgents(ctx, "")
	if err != nil {
		return nil, err
	}

	type accountInfo struct {
		provider string
		models   []*domain.DiscoveredModel
	}
	accounts := map[string]*accountInfo{}
	account := func(name string) (*accountInfo, error) {
		if a, ok := accounts[name]; ok {
			return a, nil
		}
		info := &accountInfo{}
		acct, err := store.GetProviderAccount(ctx, name)
		switch {
		case err == nil:
			_, _, info.provider = acct.Effective()
			if info.models, err = store.ListDiscoveredModels(ctx, name); err != nil {
				return nil, err
			}
		case !isNotFound(err):
			return nil, err
		}
		accounts[name] = info
		return info, nil
	}

	type key struct{ account, model string }
	issues := map[key]*modelIssue{}
	get := func(acc, model string) (*modelIssue, error) {
		k := key{acc, model}
		if is, ok := issues[k]; ok {
			return is, nil
		}
		info, err := account(acc)
		if err != nil {
			return nil, err
		}
		reason, since, display, bad := modelStatus(info.models, presets, info.provider, model)
		if !bad {
			issues[k] = nil
			return nil, nil
		}
		is := &modelIssue{
			ID: ModelIssueID(acc, model, since), Account: acc, Model: model, DisplayName: display,
			Reason: reason, Since: since.UTC(), Teams: []modelIssueTeam{}, Agents: []modelIssueAgent{},
		}
		if publicURL != "" {
			is.URL = publicURL + "/model-issues/" + url.PathEscape(is.ID)
		}
		issues[k] = is
		return is, nil
	}

	for _, t := range teams {
		tp := teamProfile[t.ID]
		if tp == nil || tp.Account == "" || tp.Model == "" || !canRead(t.ID) {
			continue
		}
		is, err := get(tp.Account, tp.Model)
		if err != nil {
			return nil, err
		}
		if is == nil {
			continue
		}
		is.Teams = append(is.Teams, modelIssueTeam{ID: t.ID, Name: t.Name})
	}
	findTeam := func(is *modelIssue, id string) *modelIssueTeam {
		for i := range is.Teams {
			if is.Teams[i].ID == id {
				return &is.Teams[i]
			}
		}
		return nil
	}

	for _, a := range agents {
		if !canRead(a.TeamID) {
			continue
		}
		ap, err := store.GetAgentProfile(ctx, a.ID)
		var own *domain.ProfileSpec
		if err == nil {
			own = &ap.ProfileSpec
		} else if !isNotFound(err) {
			return nil, err
		}
		acc, model, _ := domain.MergedSelection(own, teamProfile[a.TeamID])
		if acc == "" || model == "" {
			continue
		}
		is, err := get(acc, model)
		if err != nil {
			return nil, err
		}
		if is == nil {
			continue
		}
		if own != nil && (own.Account != "" || own.Model != "") {
			is.Agents = append(is.Agents, modelIssueAgent{ID: a.ID, Name: a.Name, TeamID: a.TeamID})
		} else if t := findTeam(is, a.TeamID); t != nil {
			t.InheritingAgents++
		}
	}

	out := []modelIssue{}
	for _, is := range issues {
		if is != nil && (len(is.Teams) > 0 || len(is.Agents) > 0) {
			sort.Slice(is.Teams, func(i, j int) bool { return is.Teams[i].Name < is.Teams[j].Name })
			sort.Slice(is.Agents, func(i, j int) bool { return is.Agents[i].Name < is.Agents[j].Name })
			out = append(out, *is)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.Since.Equal(b.Since) {
			return a.Since.Before(b.Since)
		}
		if a.Account != b.Account {
			return a.Account < b.Account
		}
		return a.Model < b.Model
	})
	return out, nil
}

// modelIssueReader decides which teams' model issues the caller may read:
// agent:manage, agent:configure or agent:read on the team, or a global
// profile:resolve for all. readableAny is false when the caller may read none.
func modelIssueReader(ctx context.Context, store domain.Store, authz *AuthzService) (canRead func(teamID string) bool, readableAny bool, err error) {
	caps := []string{"agent:manage", "agent:configure", "agent:read"}
	all := authz.AuthorizeRESTAny(ctx, "", "profile:resolve") == nil
	teams, err := store.ListTeams(ctx)
	if err != nil {
		return nil, false, err
	}
	readable := map[string]bool{}
	canRead = func(teamID string) bool {
		if all {
			return true
		}
		ok, seen := readable[teamID]
		if !seen {
			ok = authz.AuthorizeRESTAny(ctx, teamID, caps...) == nil
			readable[teamID] = ok
		}
		return ok
	}
	readableAny = all || authorizeAnyTeam(ctx, store, authz, caps...) == nil
	for _, t := range teams {
		if readableAny {
			break
		}
		readableAny = canRead(t.ID)
	}
	return canRead, readableAny, nil
}

func registerModelIssueRoutes(api huma.API, store domain.Store, authz *AuthzService, publicURL string) {
	huma.Register(api, huma.Operation{
		OperationID: "list-model-issues",
		Method:      http.MethodGet,
		Path:        "/v1/model-issues",
		Summary:     "Models in use that are no longer offered",
		Description: "One entry per account and model that is no longer offered (gone from the provider's list, or hidden by an admin) and that an agent's own profile or a team's default profile uses. " +
			"Agents that inherit the model are counted on their team. Always 200 with an empty list when there is no issue; a failure is an error, never a shorter list. " +
			"agent:manage, agent:configure or agent:read on a team shows that team's part; a global profile:resolve shows all teams. Entries hold no base_url or credential_ref.",
		Tags: []string{"Profiles"},
	}, func(ctx context.Context, _ *struct{}) (*ModelIssuesOutput, error) {
		canRead, readableAny, err := modelIssueReader(ctx, store, authz)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if !readableAny {
			return nil, huma.Error403Forbidden("cannot read any team's agents")
		}
		issues, err := ModelIssues(ctx, store, canRead, publicURL)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &ModelIssuesOutput{}
		out.Body.Issues = issues
		return out, nil
	})
}

func isNotFound(err error) bool { return errors.Is(err, domain.ErrNotFound) }
