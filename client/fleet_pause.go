// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
)

// AgentPause is the agent's resolved pause in ProvisioningResponse: that of the Fort, its
// team and itself together. See agent_pause.proto of workfort.hive.v1.
type AgentPause struct {
	Paused bool `json:"paused,omitempty"`
	// Mode is AGENT_PAUSE_MODE_AFTER_TURN or AGENT_PAUSE_MODE_IMMEDIATE while
	// Paused, and empty otherwise.
	Mode string `json:"mode,omitempty"`
	// Revision is where to go on with WatchMyPause.
	Revision uint64 `json:"revision,omitempty,string"`
	// LastStopRevision is the revision of the last emergency stop. When it went
	// up, cancel the turns started before, even if Paused is false again.
	LastStopRevision uint64     `json:"last_stop_revision,omitempty,string"`
	Reason           string     `json:"reason,omitempty"`
	PausedAt         *time.Time `json:"paused_at,omitempty"`
	UpdatedBy        string     `json:"updated_by,omitempty"`
}

const fleetPausePath = "/v1/fleet/pause"

func pauseWatchQuery(afterRevision uint64) string {
	return "?" + url.Values{"after_revision": {strconv.FormatUint(afterRevision, 10)}}.Encode()
}

func (c *Client) fleetPause(ctx context.Context, method, path string, body any) (*hivev1.FleetPauseSnapshot, error) {
	out := &hivev1.FleetPauseSnapshot{}
	if err := c.doProto(ctx, method, path, body, out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetFleetPause returns the pause of the Fort and the active pauses of the teams
// and agents that the caller may see.
func (c *Client) GetFleetPause(ctx context.Context) (*hivev1.FleetPauseSnapshot, error) {
	return c.fleetPause(ctx, http.MethodGet, fleetPausePath, nil)
}

// WatchFleetPause is GetFleetPause that waits until the revision is higher than
// afterRevision. Hive answers with the current pauses after about 20 seconds
// without a change, so check the revision and call again. The timeout of the
// client's http.Client (30 seconds by default) must be longer than that.
func (c *Client) WatchFleetPause(ctx context.Context, afterRevision uint64) (*hivev1.FleetPauseSnapshot, error) {
	return c.fleetPause(ctx, http.MethodGet, fleetPausePath+"/watch"+pauseWatchQuery(afterRevision), nil)
}

// WatchMyPause waits like WatchFleetPause and returns what holds for the calling
// agent. Only agents may call it.
func (c *Client) WatchMyPause(ctx context.Context, afterRevision uint64) (*hivev1.AgentPauseState, error) {
	out := &hivev1.AgentPauseState{}
	if err := c.doProto(ctx, http.MethodGet, "/v1/agents/me/pause/watch"+pauseWatchQuery(afterRevision), nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

// PauseFleet pauses the whole Fort (All) or the teams and agents that req names,
// all of them or, on an error, none. With ExpectedRevision set, a stale one is
// refused with a 409.
func (c *Client) PauseFleet(ctx context.Context, req *hivev1.PauseAgentsRequest) (*hivev1.FleetPauseSnapshot, error) {
	return c.fleetPause(ctx, http.MethodPost, fleetPausePath, req)
}

// ResumeFleet clears the pauses of the scopes that req names and no others: an
// agent stays paused while its team or the Fort is.
func (c *Client) ResumeFleet(ctx context.Context, req *hivev1.ResumeAgentsRequest) (*hivev1.FleetPauseSnapshot, error) {
	return c.fleetPause(ctx, http.MethodPost, "/v1/fleet/resume", req)
}
