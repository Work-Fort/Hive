// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
)

// With --json, following a rollout writes JSON Lines only: one object per
// change, the hints go to stderr.
func TestRolloutFollowJSONLines(t *testing.T) {
	states := []string{
		`{"id":"ro_1","state":"running","account":"agy","switched":0,"total":2,"agents":[{"agent_id":"a1","agent_name":"a1","status":"draining"},{"agent_id":"a2","agent_name":"a2","status":"waiting"}]}`,
		`{"id":"ro_1","state":"running","account":"agy","switched":0,"total":2,"agents":[{"agent_id":"a1","agent_name":"a1","status":"draining"},{"agent_id":"a2","agent_name":"a2","status":"waiting"}]}`,
		`{"id":"ro_1","state":"paused","account":"agy","switched":0,"total":2,"message":"Paused.","agents":[{"agent_id":"a1","agent_name":"a1","status":"failed","reason":"no"},{"agent_id":"a2","agent_name":"a2","status":"waiting"}]}`,
	}
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, states[min(n, len(states)-1)])
		n++
	}))
	defer srv.Close()
	defer func(p time.Duration) { rolloutPoll = p }(rolloutPoll)
	rolloutPoll = time.Millisecond

	var out, errOut bytes.Buffer
	cmd := newRolloutCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true // as the root command does
	cmd.SetArgs([]string{"status", "ro_1", "--follow", "--json", "--url", srv.URL})
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Errorf("err = %v, want paused", err)
	}
	var got []string
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		var r client.AccountRollout
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("line %q is not JSON: %v", sc.Text(), err)
		}
		got = append(got, r.State)
	}
	if strings.Join(got, " ") != "running paused" {
		t.Errorf("lines = %v", got)
	}
	if !strings.Contains(errOut.String(), "hive rollout resume ro_1") {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestRolloutStatusShowsCancelReason(t *testing.T) {
	got := rolloutStatus(client.RolloutAgent{Status: "cancelled", Reason: "The rollout was cancelled."})
	if !strings.Contains(got, "The rollout was cancelled.") {
		t.Errorf("status = %q", got)
	}
}
