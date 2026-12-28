package nexus

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	adjutantv1 "github.com/Work-Fort/Proto/gen/go/workfort/adjutant/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
)

// drainStatus runs DrainStatus against a VM whose Adjutant prints stdout.
func drainStatus(t *testing.T, stdout string) *domain.DrainStatus {
	t.Helper()
	body, err := json.Marshal(map[string]any{"exit_code": 0, "stdout": stdout + "\n"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := serve(t, map[string]reply{"POST /v1/vms/vm1/exec": {200, string(body)}})
	st, err := c.DrainStatus(context.Background(), "vm1")
	if err != nil {
		t.Fatalf("DrainStatus(%s): %v", stdout, err)
	}
	return st
}

// Today's Adjutant writes its own struct: every key, empty lists as [],
// times with an offset and keys Hive does not read.
func TestDrainStatusContractTodaysAdjutant(t *testing.T) {
	const out = `{"state":"draining","since":"2026-12-23T13:14:15.123456789-06:00",` +
		`"profile_revision":7,"ready":true,"error":"","healthy":false,"unhealthy_reason":"sign_in",` +
		`"unhealthy_since":"2026-12-23T19:00:00Z","unhealthy_detail":"token\nexpired",` +
		`"auth_refs":["work"],"secret_refs":[],"background_tasks":[{"type":"bash","name":"go test"}],` +
		`"background_task_count":1,"future_field":{"x":1}}`
	st := drainStatus(t, out)
	if st.State != "draining" {
		t.Errorf("state = %q", st.State)
	}
	if st.ProfileRevision == nil || *st.ProfileRevision != 7 || st.Ready == nil || !*st.Ready || st.Error != "" {
		t.Errorf("boot = %v %v %q", st.ProfileRevision, st.Ready, st.Error)
	}
	if st.Healthy == nil || *st.Healthy || st.UnhealthyReason != "sign_in" || st.UnhealthyDetail != "token expired" {
		t.Errorf("health = %v %q %q", st.Healthy, st.UnhealthyReason, st.UnhealthyDetail)
	}
	if len(st.AuthRefs) != 1 || st.AuthRefs[0] != "work" || len(st.SecretRefs) != 0 {
		t.Errorf("refs = %q %q", st.AuthRefs, st.SecretRefs)
	}
	// Hive does not use these, but they must not break the decoding.
	var pb adjutantv1.DrainStatus
	if err := wire.Unmarshal([]byte(out), &pb); err != nil {
		t.Fatal(err)
	}
	if pb.GetSince().AsTime().Unix() != 1798053255 {
		t.Errorf("since = %v", pb.GetSince().AsTime())
	}
	if pb.BackgroundTaskCount == nil || *pb.BackgroundTaskCount != 1 || len(pb.BackgroundTasks) != 1 {
		t.Errorf("tasks = %v %v", pb.BackgroundTaskCount, pb.BackgroundTasks)
	}

	// Releases from before ready, profile_revision and healthy leave them
	// unset rather than false or 0.
	old := drainStatus(t, `{"state":"running","error":"","auth_refs":[],"secret_refs":[]}`)
	if old.Ready != nil || old.ProfileRevision != nil || old.Healthy != nil {
		t.Errorf("old = %v %v %v, want all unset", old.Ready, old.ProfileRevision, old.Healthy)
	}
}

// The generated writer leaves out empty lists, strings and unset times but
// always writes the optional fields, also when 0 or false. Missing ref lists
// mean that nothing is mounted.
func TestDrainStatusContractGeneratedWriter(t *testing.T) {
	ready, rev, healthy := false, uint32(0), true
	raw, err := wire.Marshal(&adjutantv1.DrainStatus{State: "running", Ready: &ready, ProfileRevision: &rev, Healthy: &healthy,
		AuthRefs: []string{}, SecretRefs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"state":"running","profile_revision":0,"ready":false,"healthy":true}`
	if string(raw) != want {
		t.Fatalf("generated writer = %s, want %s", raw, want)
	}
	st := drainStatus(t, string(raw))
	if st.Ready == nil || *st.Ready || st.ProfileRevision == nil || *st.ProfileRevision != 0 || st.Healthy == nil || !*st.Healthy {
		t.Errorf("optional = %v %v %v, want set to false, 0, true", st.Ready, st.ProfileRevision, st.Healthy)
	}
	if st.AuthRefs != nil || st.SecretRefs != nil {
		t.Errorf("lists = %q %q, want none mounted", st.AuthRefs, st.SecretRefs)
	}
}

// Omitted and empty lists both mean that nothing is mounted.
func TestDrainStatusRefs(t *testing.T) {
	for _, out := range []string{`{"state":"running"}`, `{"state":"running","auth_refs":[],"secret_refs":[]}`} {
		if st := drainStatus(t, out); len(st.AuthRefs)+len(st.SecretRefs) != 0 {
			t.Errorf("%s: refs = %#v %#v, want none", out, st.AuthRefs, st.SecretRefs)
		}
	}
	st := drainStatus(t, `{"state":"running","auth_refs":["claude-work"],"secret_refs":["copilot-token"]}`)
	if !slices.Equal(st.AuthRefs, []string{"claude-work"}) || !slices.Equal(st.SecretRefs, []string{"copilot-token"}) {
		t.Errorf("refs = %q %q", st.AuthRefs, st.SecretRefs)
	}
}
