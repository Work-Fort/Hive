// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
)

func TestFleetPauseClient(t *testing.T) {
	var got []string
	var posted []byte
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.String())
		if r.Method == http.MethodPost {
			posted, _ = io.ReadAll(r.Body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if r.URL.Path == "/v1/agents/me/pause/watch" {
			_, _ = io.WriteString(w, `{"revision":"18446744073709551615","last_stop_revision":"9007199254740993"}`)
			return
		}
		_, _ = io.WriteString(w, `{"revision":"42","fort":{"paused":true,"mode":"AGENT_PAUSE_MODE_IMMEDIATE","revision":"42"},"agents":[{"target_id":"a1","state":{"paused":true}}]}`)
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()
	check := func(s *hivev1.FleetPauseSnapshot, err error) {
		t.Helper()
		if err != nil || s.GetRevision() != 42 || !s.GetFort().GetPaused() || s.GetAgents()[0].GetTargetId() != "a1" {
			t.Errorf("snapshot = %v, %v", s, err)
		}
	}
	check(c.GetFleetPause(ctx))
	check(c.WatchFleetPause(ctx, 41))
	zero := uint64(0)
	check(c.PauseFleet(ctx, &hivev1.PauseAgentsRequest{Mode: hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE, ExpectedRevision: &zero, All: true}))
	in := &hivev1.PauseAgentsRequest{}
	if err := wire.Unmarshal(posted, in); err != nil || in.ExpectedRevision == nil || !in.GetAll() || in.GetMode() != hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE {
		t.Errorf("posted %s, %v", posted, err)
	}
	check(c.ResumeFleet(ctx, &hivev1.ResumeAgentsRequest{TeamIds: []string{"t1"}}))
	if s, err := c.WatchMyPause(ctx, 7); err != nil || s.GetRevision() != 1<<64-1 || s.GetLastStopRevision() != 1<<53+1 {
		t.Errorf("mine = %v, %v", s, err)
	}
	if want := []string{
		"GET /v1/fleet/pause", "GET /v1/fleet/pause/watch?after_revision=41", "POST /v1/fleet/pause", "POST /v1/fleet/resume",
		"GET /v1/agents/me/pause/watch?after_revision=7",
	}; !slices.Equal(got, want) {
		t.Errorf("requests = %q", got)
	}
	status = http.StatusConflict
	var ae *APIError
	if s, err := c.ResumeFleet(ctx, &hivev1.ResumeAgentsRequest{All: true}); s != nil || !errors.As(err, &ae) || ae.StatusCode != http.StatusConflict {
		t.Errorf("stale = %v, %v", s, err)
	}
}
