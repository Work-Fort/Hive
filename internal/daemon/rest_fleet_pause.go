// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// defaultPauseWait is how long a watch of the pauses waits for a change. It
// stays below the servers' WriteTimeout and the client's default timeout.
const defaultPauseWait = 20 * time.Second

type (
	pauseAgentsBody struct {
		protoBody[hivev1.PauseAgentsRequest, *hivev1.PauseAgentsRequest]
	}
	resumeAgentsBody struct {
		protoBody[hivev1.ResumeAgentsRequest, *hivev1.ResumeAgentsRequest]
	}
	// PauseAgentsInput reads a workfort.hive.v1 PauseAgentsRequest.
	PauseAgentsInput struct{ Body pauseAgentsBody }
	// ResumeAgentsInput reads a workfort.hive.v1 ResumeAgentsRequest.
	ResumeAgentsInput struct{ Body resumeAgentsBody }
	// PauseWatchInput is the query of both watches.
	PauseWatchInput struct {
		AfterRevision uint64 `query:"after_revision" doc:"The revision that the caller read last (default 0)"`
	}

	fleetPauseOutput struct {
		CacheControl string `header:"Cache-Control"`
		Body         protoReply[hivev1.FleetPauseSnapshot, *hivev1.FleetPauseSnapshot]
	}
	agentPauseOutput struct {
		CacheControl string `header:"Cache-Control"`
		Body         protoReply[hivev1.AgentPauseState, *hivev1.AgentPauseState]
	}
)

func (pauseAgentsBody) Schema(huma.Registry) *huma.Schema {
	return maxLengths(protoSchema(&hivev1.PauseAgentsRequest{}), map[string]int{"reason": 512})
}

func (resumeAgentsBody) Schema(huma.Registry) *huma.Schema {
	return maxLengths(protoSchema(&hivev1.ResumeAgentsRequest{}), map[string]int{"reason": 512})
}

var pauseModeProto = map[domain.AgentPauseMode]hivev1.AgentPauseMode{
	domain.PauseAfterTurn: hivev1.AgentPauseMode_AGENT_PAUSE_MODE_AFTER_TURN,
	domain.PauseImmediate: hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE,
}

func agentPauseProto(p domain.AgentPause) *hivev1.AgentPauseState {
	out := &hivev1.AgentPauseState{
		Paused: p.Paused, Mode: pauseModeProto[p.Mode], Revision: p.Revision, LastStopRevision: p.LastStopRevision,
		Reason: p.Reason, UpdatedBy: p.UpdatedBy,
	}
	if !p.PausedAt.IsZero() {
		out.PausedAt = timestamppb.New(p.PausedAt)
	}
	return out
}

// provisioningPause is agentPauseProto for the provisioning answer, which is
// not written from its Proto type yet.
func provisioningPause(p domain.AgentPause) *domain.ProvisioningAgentPause {
	revision := func(n uint64) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatUint(n, 10)
	}
	out := &domain.ProvisioningAgentPause{
		Paused: p.Paused, Revision: revision(p.Revision), LastStopRevision: revision(p.LastStopRevision),
		Reason: p.Reason, UpdatedBy: p.UpdatedBy,
	}
	if m, ok := pauseModeProto[p.Mode]; ok {
		out.Mode = m.String()
	}
	if !p.PausedAt.IsZero() {
		out.PausedAt = &p.PausedAt
	}
	return out
}

// fleetPauseRoutes serves the pauses of agents (workfort.hive.v1
// agent_pause.proto).
type fleetPauseRoutes struct {
	store domain.Store
	authz *AuthzService
	wait  time.Duration
	end   <-chan struct{}
}

func registerFleetPauseRoutes(api huma.API, store domain.Store, authz *AuthzService, wait time.Duration, end <-chan struct{}) {
	h := &fleetPauseRoutes{store: store, authz: authz, wait: wait, end: end}
	tags := []string{"Fleet pause"}

	huma.Register(api, huma.Operation{
		OperationID: "watch-my-pause",
		Method:      http.MethodGet,
		Path:        "/v1/agents/me/pause/watch",
		Summary:     "Wait for a change of the caller's pause",
		Description: "What holds for the calling agent: the pauses of the Fort, its team and itself, resolved. Answers at once when the revision is " +
			"higher than after_revision, else when it gets higher, or with the current state after about 20 seconds. Only for agents; needs no capability.",
		Tags: tags,
	}, h.watchMine)

	huma.Register(api, huma.Operation{
		OperationID: "get-fleet-pause",
		Method:      http.MethodGet,
		Path:        "/v1/fleet/pause",
		Summary:     "Get the active pauses",
		Description: "The pause of the Fort, and those of the teams, and of the agents of teams, whose agents the caller may read (agent:read or agent:manage).",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*fleetPauseOutput, error) {
		return h.snapshot(ctx)
	})

	huma.Register(api, huma.Operation{
		OperationID: "watch-fleet-pause",
		Method:      http.MethodGet,
		Path:        "/v1/fleet/pause/watch",
		Summary:     "Wait for a change of the pauses",
		Description: "GET /v1/fleet/pause that answers at once when the revision is higher than after_revision, else when it gets higher, " +
			"or with the current pauses after about 20 seconds.",
		Tags: tags,
	}, func(ctx context.Context, input *PauseWatchInput) (*fleetPauseOutput, error) {
		if err := h.await(ctx, input.AfterRevision, func() (uint64, error) {
			p, err := h.store.GetFleetPause(ctx)
			if err != nil {
				return 0, err
			}
			return p.Revision, nil
		}); err != nil {
			return nil, err
		}
		return h.snapshot(ctx)
	})

	huma.Register(api, huma.Operation{
		OperationID: "pause-fleet",
		Method:      http.MethodPost,
		Path:        "/v1/fleet/pause",
		Summary:     "Pause the Fort, teams or agents",
		Description: "Takes either all, or team_ids and agent_ids. Mode AGENT_PAUSE_MODE_AFTER_TURN lets running turns finish; AGENT_PAUSE_MODE_IMMEDIATE is an " +
			"emergency stop. all needs a global agent:manage, policy:manage or policy:admin and is never allowed for agents; targets need agent:manage on every one of them. " +
			"A refusal changes nothing: 400 for a bad scope or mode, 403, 404 for an unknown target, 409 when expected_revision is stale.",
		Tags: tags,
	}, func(ctx context.Context, input *PauseAgentsInput) (*fleetPauseOutput, error) {
		b := input.Body.Message()
		c := domain.FleetPauseChange{
			Reason: b.GetReason(), ExpectedRevision: b.ExpectedRevision, All: b.GetAll(), TeamIDs: b.GetTeamIds(), AgentIDs: b.GetAgentIds(),
		}
		for mode, p := range pauseModeProto {
			if p == b.GetMode() {
				c.Mode = mode
			}
		}
		if c.Mode == "" {
			return nil, huma.Error400BadRequest("mode must be AGENT_PAUSE_MODE_AFTER_TURN or AGENT_PAUSE_MODE_IMMEDIATE")
		}
		return h.change(ctx, c)
	})

	huma.Register(api, huma.Operation{
		OperationID: "resume-fleet",
		Method:      http.MethodPost,
		Path:        "/v1/fleet/resume",
		Summary:     "Resume the Fort, teams or agents",
		Description: "Clears only the pauses of the scopes it names: agents stay paused while their team or the Fort is, and all leaves the pauses of teams and agents. " +
			"The body, capabilities and refusals are those of POST /v1/fleet/pause, without a mode.",
		Tags: tags,
	}, func(ctx context.Context, input *ResumeAgentsInput) (*fleetPauseOutput, error) {
		b := input.Body.Message()
		return h.change(ctx, domain.FleetPauseChange{
			Resume: true,
			Reason: b.GetReason(), ExpectedRevision: b.ExpectedRevision, All: b.GetAll(), TeamIDs: b.GetTeamIds(), AgentIDs: b.GetAgentIds(),
		})
	})
}

// watchMine needs no capability: a policy must not keep a stop from an agent.
func (h *fleetPauseRoutes) watchMine(ctx context.Context, input *PauseWatchInput) (*agentPauseOutput, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || id.CanonicalName() == "" {
		return nil, huma.Error401Unauthorized("no authenticated identity")
	}
	if id.AgentID() == "" {
		return nil, huma.Error404NotFound("the caller is a person, not an agent")
	}
	var pause domain.AgentPause
	if err := h.await(ctx, input.AfterRevision, func() (_ uint64, err error) {
		pause, err = h.store.GetAgentPause(ctx, id.AgentID())
		return pause.Revision, err
	}); err != nil {
		return nil, err
	}
	out := &agentPauseOutput{CacheControl: "no-store"}
	out.Body.Msg = agentPauseProto(pause)
	return out, nil
}

// await calls read until it returns a revision above after, the wait is over or
// the server shuts down. A caller that had to wait must still be allowed to use
// Hive.
func (h *fleetPauseRoutes) await(ctx context.Context, after uint64, read func() (uint64, error)) error {
	// Watch before the first read, so that no change in between is missed.
	wake, cancel := h.store.WatchFleetPause()
	defer cancel()
	timeout := time.NewTimer(h.wait)
	defer timeout.Stop()
	for waited, over := false, false; ; waited = true {
		revision, err := read()
		if err != nil {
			return mapDomainErr(err)
		}
		if revision > after || over {
			if waited {
				if err := hiveauth.Reauthenticate(ctx); err != nil {
					return huma.Error401Unauthorized("the caller may no longer use Hive")
				}
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.end:
			over = true
		case <-timeout.C:
			over = true
		case <-wake:
		}
	}
}

func (h *fleetPauseRoutes) snapshot(ctx context.Context) (*fleetPauseOutput, error) {
	p, err := h.store.GetFleetPause(ctx)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	return h.visible(ctx, p)
}

// visible leaves out the teams and agents that GET /v1/agents would not list
// for the caller (see readableAgents).
func (h *fleetPauseRoutes) visible(ctx context.Context, p *domain.FleetPause) (*fleetPauseOutput, error) {
	msg := &hivev1.FleetPauseSnapshot{Revision: p.Revision, Fort: agentPauseProto(p.Fort)}
	teamOf := map[string]string{}
	if slices.ContainsFunc(p.Scopes, func(s domain.PauseScope) bool { return s.Kind == domain.PauseScopeAgent }) {
		agents, err := h.store.ListAgents(ctx, "")
		if err != nil {
			return nil, mapDomainErr(err)
		}
		for _, a := range agents {
			teamOf[a.ID] = a.TeamID
		}
	}
	readable := map[string]bool{}
	canRead := func(teamID string) bool {
		ok, seen := readable[teamID]
		if !seen {
			ok = h.authz.authorizeRESTAny(ctx, teamID, "agent:read", "agent:manage") == nil
			readable[teamID] = ok
		}
		return ok
	}
	for _, s := range p.Scopes {
		scoped := &hivev1.ScopedAgentPause{TargetId: s.ID, State: agentPauseProto(s.AgentPause)}
		switch s.Kind {
		case domain.PauseScopeTeam:
			if canRead(s.ID) {
				msg.Teams = append(msg.Teams, scoped)
			}
		case domain.PauseScopeAgent:
			if team, ok := teamOf[s.ID]; ok && canRead(team) {
				msg.Agents = append(msg.Agents, scoped)
			}
		}
	}
	out := &fleetPauseOutput{CacheControl: "no-store"}
	out.Body.Msg = msg
	return out, nil
}

// change checks and makes c in one transaction, for all targets or none.
func (h *fleetPauseRoutes) change(ctx context.Context, c domain.FleetPauseChange) (*fleetPauseOutput, error) {
	targets := len(c.TeamIDs) + len(c.AgentIDs)
	switch {
	case c.All && targets > 0:
		return nil, huma.Error400BadRequest("give either all, or team_ids and agent_ids")
	case !c.All && targets == 0:
		return nil, huma.Error400BadRequest("nothing to change: give all, team_ids or agent_ids")
	case slices.Contains(c.TeamIDs, "") || slices.Contains(c.AgentIDs, ""):
		return nil, huma.Error400BadRequest("team_ids and agent_ids must not have empty IDs")
	}
	for _, ids := range []*[]string{&c.TeamIDs, &c.AgentIDs} {
		*ids = slices.Compact(slices.Sorted(slices.Values(*ids)))
	}
	c.Actor = callerName(ctx)

	var after *domain.FleetPause
	if err := h.store.GuardedWrite(ctx, func(tx domain.GuardedTx) error {
		now, err := h.authz.within(ctx, tx)
		if err != nil {
			return err
		}
		if err := authorizePauseChange(ctx, now, tx, c); err != nil {
			return err
		}
		after, err = tx.ChangeFleetPause(ctx, c)
		return err
	}); err != nil {
		return nil, mapDomainErr(err)
	}

	action := "fleet.pause"
	if c.Resume {
		action = "fleet.resume"
	}
	log.Info("audit", "actor", c.Actor, "action", action, "all", c.All, "team_ids", c.TeamIDs, "agent_ids", c.AgentIDs,
		"mode", string(c.Mode), "reason", c.Reason, "revision", after.Revision, "timestamp", time.Now().UTC().Format(time.RFC3339Nano))
	return h.visible(ctx, after)
}

// authorizePauseChange refuses c unless the caller may change every scope of it.
// authz reads from tx.
func authorizePauseChange(ctx context.Context, authz *AuthzService, tx domain.GuardedTx, c domain.FleetPauseChange) error {
	if c.All {
		if err := refuseAgentCaller(ctx, tx); err != nil {
			return err
		}
		return authz.AuthorizeRESTAny(ctx, "", "agent:manage", "policy:manage", "policy:admin")
	}
	for _, id := range c.TeamIDs {
		if _, err := tx.GetTeam(ctx, id); err != nil {
			return unknownPauseTarget(ctx, authz, tx, fmt.Sprintf("team %q", id), err)
		}
		if err := authz.AuthorizeREST(ctx, "agent:manage", id); err != nil {
			return err
		}
	}
	for _, id := range c.AgentIDs {
		agent, err := tx.GetAgent(ctx, id)
		if err != nil {
			return unknownPauseTarget(ctx, authz, tx, fmt.Sprintf("agent %q", id), err)
		}
		if err := authz.AuthorizeREST(ctx, "agent:manage", agent.TeamID); err != nil {
			return err
		}
	}
	return nil
}

// refuseAgentCaller refuses agents, whatever they hold.
func refuseAgentCaller(ctx context.Context, tx domain.GuardedTx) error {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || id.AgentID() == "" {
		return nil
	}
	refused := fmt.Errorf("%w: an agent can't pause or resume the whole Fort", domain.ErrPermissionDenied)
	if id.AuthMethod == hiveauth.AuthMethodOIDCAgent {
		return refused
	}
	// Services have no agent record.
	_, err := tx.GetAgent(ctx, id.AgentID())
	switch {
	case err == nil:
		return refused
	case errors.Is(err, domain.ErrNotFound):
		return nil
	}
	return err
}

// unknownPauseTarget is the answer for a target that could not be read. That it
// doesn't exist is only for callers with agent:manage on some team.
func unknownPauseTarget(ctx context.Context, authz *AuthzService, tx domain.GuardedTx, what string, err error) error {
	if !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	unknown := fmt.Errorf("%w: %s", domain.ErrNotFound, what)
	if authz.authorizeRESTAny(ctx, "", "agent:manage") == nil {
		return unknown
	}
	dir, err := tx.GetTeamDirectory(ctx)
	if err != nil {
		return err
	}
	for _, t := range dir.Teams {
		if authz.authorizeRESTAny(ctx, t.ID, "agent:manage") == nil {
			return unknown
		}
	}
	return authz.AuthorizeREST(ctx, "agent:manage", "")
}
