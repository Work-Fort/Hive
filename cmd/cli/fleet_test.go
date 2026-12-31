// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"google.golang.org/protobuf/proto"
)

func TestFleetPauseCLI(t *testing.T) {
	var path string
	var body []byte
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.Method + " " + r.URL.Path
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		if status != http.StatusOK {
			_, _ = io.WriteString(w, `{"status":409,"detail":"the pause revision is 45, not 41"}`)
			return
		}
		_, _ = io.WriteString(w, `{"revision":"45","fort":{"revision":"45","last_stop_revision":"42"},`+
			`"teams":[{"target_id":"tm_1","state":{"paused":true,"mode":"AGENT_PAUSE_MODE_AFTER_TURN","revision":"43","reason":"Maintenance","paused_at":"2026-12-31T05:03:00Z","updated_by":"kim"}}],`+
			`"agents":[{"target_id":"dev","state":{"paused":true,"mode":"AGENT_PAUSE_MODE_IMMEDIATE","revision":"44"}}]}`)
	}))
	defer srv.Close()
	run := func(args ...string) (string, error) {
		path, body = "", nil
		var out bytes.Buffer
		cmd := newFleetCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append(args, "--url", srv.URL))
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		return out.String(), err
	}

	out, err := run("pause-status")
	want := "revision\t45\nfort\trunning\n" +
		"team tm_1\tpaused\tmode=after-turn\tsince=2026-12-31T05:03:00Z\tby=kim\treason=\"Maintenance\"\n" +
		"agent dev\tpaused\tmode=immediate\n"
	if err != nil || path != "GET /v1/fleet/pause" || out != want {
		t.Errorf("pause-status = %q, %v (%s)", out, err, path)
	}
	out, err = run("pause-status", "--json")
	var js struct {
		Revision string
		Teams    []struct {
			TargetID string `json:"target_id"`
		}
	}
	if err != nil || json.Unmarshal([]byte(out), &js) != nil || js.Revision != "45" || len(js.Teams) != 1 || js.Teams[0].TargetID != "tm_1" {
		t.Errorf("json = %q, %v", out, err)
	}

	zero, rev := uint64(0), uint64(41)
	for _, c := range []struct {
		args []string
		path string
		got  proto.Message
		want proto.Message
	}{
		{
			[]string{"pause", "--all", "--mode", "immediate", "--reason", "Emergency stop", "--expected-revision", "0"}, "POST /v1/fleet/pause",
			&hivev1.PauseAgentsRequest{},
			&hivev1.PauseAgentsRequest{Mode: hivev1.AgentPauseMode_AGENT_PAUSE_MODE_IMMEDIATE, Reason: "Emergency stop", All: true, ExpectedRevision: &zero},
		},
		{
			[]string{"pause", "--team", "tm_1", "--team", "tm_2", "--agent", "dev", "--mode", "after-turn", "--json"}, "POST /v1/fleet/pause",
			&hivev1.PauseAgentsRequest{},
			&hivev1.PauseAgentsRequest{Mode: hivev1.AgentPauseMode_AGENT_PAUSE_MODE_AFTER_TURN, TeamIds: []string{"tm_1", "tm_2"}, AgentIds: []string{"dev"}},
		},
		{
			[]string{"resume", "--all", "--expected-revision", "41", "--reason", "Fixed"}, "POST /v1/fleet/resume",
			&hivev1.ResumeAgentsRequest{}, &hivev1.ResumeAgentsRequest{All: true, ExpectedRevision: &rev, Reason: "Fixed"},
		},
		{
			[]string{"resume", "--agent", "dev", "--agent", "ops"}, "POST /v1/fleet/resume",
			&hivev1.ResumeAgentsRequest{}, &hivev1.ResumeAgentsRequest{AgentIds: []string{"dev", "ops"}},
		},
	} {
		if _, err := run(c.args...); err != nil || path != c.path {
			t.Errorf("%v: %s, %v", c.args, path, err)
		}
		if err := wire.Unmarshal(body, c.got); err != nil || !proto.Equal(c.got, c.want) {
			t.Errorf("%v sent %s, %v", c.args, body, err)
		}
	}

	// Refused before anything is sent.
	for _, args := range [][]string{
		{"pause", "--mode", "immediate"},
		{"pause", "--all"},
		{"pause", "--all", "--mode", "now"},
		{"pause", "--all", "--team", "tm_1", "--mode", "immediate"},
		{"resume"},
		{"resume", "--all", "--agent", "dev"},
	} {
		if _, err := run(args...); err == nil || path != "" {
			t.Errorf("%v = %v, sent %q", args, err, path)
		}
	}

	status = http.StatusConflict
	if _, err := run("resume", "--all", "--expected-revision", "41"); err == nil || !strings.Contains(err.Error(), "45") {
		t.Errorf("stale = %v", err)
	}
}
