// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
)

const (
	acpImage    = "localhost/adjutant-acp:v1"
	openaiImage = "localhost/adjutant-openai:v1"

	acpAllotImage    = "localhost/adjutant-acp-allot:v1"
	openaiAllotImage = "localhost/adjutant-openai-allot:v1"

	oldSecret = "old-secret-value"
	newSecret = "new-secret-value"
)

// fakeVMs behaves like Nexus with one VM that runs Adjutant.
// imageCall is one SetImage call of a fakeVMs.
type imageCall struct {
	image string
	opts  domain.SetImageOptions
}

type fakeVMs struct {
	mu        sync.Mutex
	imageOpts []imageCall
	vm        domain.VM
	gone      bool
	container bool // PUT /image deletes it before creating the new one
	drain     string
	ready     bool
	rev       int64
	bootError string
	// unhealthy is the unhealthy_reason Adjutant reports ("": healthy).
	unhealthy string
	old       bool // an Adjutant without ready and profile_revision
	// authRefs and secretRefs are the mounted credentials; nil: not reported.
	authRefs, secretRefs []string
	images               []string
	// needRef is the login folder without which the agent cannot start.
	needRef  string
	oldNexus bool     // without PATCH /v1/vms/{id}/shares
	patches  []string // accepted share changes
	// ignoreRemove accepts share changes without detaching anything.
	ignoreRemove bool

	polls      int   // status polls until a drain completes; <0 = never
	stopPolls  int   // VM reads that still show an accepted stop as draining
	stopLeft   int   // what is left of them
	keepsUp    bool  // accepts a stop but keeps running
	bootRev    int64 // revision reported after a start
	brokenBoot map[string]bool
	calls      []string
	graces     []int            // of the accepted stops
	fail       map[string]error // by operation
	failTimes  map[string]int   // 0 = always
	hook       func(op string)
}

func (f *fakeVMs) call(op, id string) (func(), error) {
	f.mu.Lock()
	hook := f.hook
	f.mu.Unlock()
	if hook != nil {
		hook(op)
	}
	f.mu.Lock()
	if op != "get" && op != "status" && op != "probe" {
		f.calls = append(f.calls, op)
	}
	if id != f.vm.ID || f.gone {
		return f.mu.Unlock, domain.ErrVMNotFound
	}
	if err := f.fail[op]; err != nil {
		if n, limited := f.failTimes[op]; limited {
			if n--; n == 0 {
				delete(f.fail, op)
			}
			f.failTimes[op] = n
		}
		return f.mu.Unlock, err
	}
	return f.mu.Unlock, nil
}

var errState = &nexus.APIError{Op: "op", Status: 409, Detail: "invalid state transition"}

func (f *fakeVMs) GetVM(_ context.Context, id string) (*domain.VM, error) {
	done, err := f.call("get", id)
	defer done()
	if err != nil {
		return nil, err
	}
	if f.vm.Draining {
		if f.stopLeft--; f.stopLeft < 0 {
			f.vm.State, f.vm.Draining, f.vm.ExitReason = "stopped", false, "stopped"
		}
	}
	vm := f.vm
	vm.Env, vm.Shares = maps.Clone(f.vm.Env), slices.Clone(f.vm.Shares)
	return &vm, nil
}

func (f *fakeVMs) exec(op, id string) (func(), error) {
	done, err := f.call(op, id)
	if err == nil && f.vm.State != "running" {
		err = errState
	}
	return done, err
}

func (f *fakeVMs) Drain(_ context.Context, id string) error {
	done, err := f.exec("drain", id)
	defer done()
	if err == nil && f.drain == "running" {
		f.drain = "draining"
	}
	return err
}

func (f *fakeVMs) CancelDrain(_ context.Context, id string) error {
	done, err := f.exec("cancel", id)
	defer done()
	if err == nil {
		f.drain = "running"
	}
	return err
}

func (f *fakeVMs) DrainStatus(_ context.Context, id string) (*domain.DrainStatus, error) {
	done, err := f.exec("status", id)
	defer done()
	if err != nil {
		return nil, err
	}
	if f.drain == "draining" && f.polls >= 0 {
		if f.polls--; f.polls < 0 {
			f.drain, f.polls = "drained", 0
		}
	}
	st := &domain.DrainStatus{State: f.drain, Error: f.bootError, AuthRefs: f.authRefs, SecretRefs: f.secretRefs, UnhealthyReason: f.unhealthy}
	if f.unhealthy != "" {
		healthy := false
		st.Healthy = &healthy
	}
	if !f.old {
		ready, rev := f.ready, uint32(f.rev)
		st.Ready, st.ProfileRevision = &ready, &rev
	}
	return st, nil
}

func (f *fakeVMs) Stop(_ context.Context, id string, graceSec int) error {
	done, err := f.call("stop", id)
	defer done()
	if err == nil {
		f.graces = append(f.graces, graceSec)
		if f.vm.Draining && graceSec == 1 {
			f.stopLeft = 0
		}
		if f.vm.State != "running" {
			f.vm.ExitReason = "stopped"
		}
	}
	if err == nil && f.vm.State == "running" && !f.vm.Draining && !f.keepsUp {
		f.vm.Draining, f.stopLeft = true, f.stopPolls
	}
	return err
}

func (f *fakeVMs) Start(_ context.Context, id string) error {
	done, err := f.call("start", id)
	defer done()
	if err != nil {
		return err
	}
	if f.vm.State == "running" || !f.container {
		return errState
	}
	f.vm.State, f.vm.ExitReason, f.drain = "running", "", "running"
	f.ready, f.rev, f.bootError, f.unhealthy = true, f.bootRev, "", ""
	if f.authRefs != nil && f.vm.Shares != nil {
		f.authRefs = []string{}
		for _, share := range f.vm.Shares {
			f.authRefs = append(f.authRefs, path.Base(share))
		}
	}
	if f.brokenBoot[f.vm.Image] || (f.needRef != "" && !slices.Contains(f.authRefs, f.needRef)) {
		f.ready, f.rev, f.bootError, f.unhealthy = false, 0, "credential folder is not mounted", ReasonStartFailed
	}
	return nil
}

func (f *fakeVMs) SetImage(_ context.Context, id, image string, opts domain.SetImageOptions) error {
	f.mu.Lock()
	f.imageOpts = append(f.imageOpts, imageCall{image, opts})
	if f.vm.State == "running" {
		f.calls = append(f.calls, "image while running")
		f.mu.Unlock()
		return errState
	}
	f.container = false
	f.mu.Unlock()
	done, err := f.call("image "+image, id)
	defer done()
	if err == nil {
		f.vm.Image, f.container = image, true
	}
	return err
}

func (f *fakeVMs) PatchEnv(_ context.Context, id string, set map[string]string, unset []string) error {
	done, err := f.call("env", id)
	defer done()
	if err == nil && f.vm.State == "running" {
		return errState
	}
	if err == nil {
		maps.Copy(f.vm.Env, set)
		for _, k := range unset {
			delete(f.vm.Env, k)
		}
	}
	return err
}

func (f *fakeVMs) ResizeVM(_ context.Context, id string, cores, memoryGiB int) error {
	done, err := f.call(fmt.Sprintf("resize %d %d", cores, memoryGiB), id)
	defer done()
	if err == nil && f.vm.State == "running" {
		return errState
	}
	if err == nil {
		f.vm.Cores, f.vm.MemoryGiB, f.vm.MemoryMiB = cores, memoryGiB, memoryGiB*1024
	}
	return err
}

func (f *fakeVMs) PatchShares(_ context.Context, id string, add, remove []string) error {
	done, err := f.call("shares", id)
	defer done()
	switch {
	case err != nil:
		return err
	case f.oldNexus:
		return domain.ErrSharesUnsupported
	case f.vm.State == "running":
		return errState
	}
	for _, share := range remove {
		i := slices.Index(f.vm.Shares, share)
		if i < 0 { // Nexus would ignore it, but Hive must never ask for it here.
			return &nexus.APIError{Op: "patch shares", Status: 422, Detail: "not attached"}
		}
		if !f.ignoreRemove {
			f.vm.Shares = slices.Delete(f.vm.Shares, i, i+1)
		}
	}
	f.vm.Shares = append(f.vm.Shares, add...)
	f.patches = append(f.patches, fmt.Sprintf("+%v -%v", add, remove))
	return nil
}

func (f *fakeVMs) CheckPatchShares(_ context.Context, id, _ string) error {
	done, err := f.call("probe", id)
	defer done()
	if err == nil && f.oldNexus {
		err = domain.ErrSharesUnsupported
	}
	return err
}

func (f *fakeVMs) HasImage(_ context.Context, nodeID, ref string) (bool, error) {
	if nodeID != "node-1" {
		return false, errors.New("wrong node")
	}
	return slices.Contains(f.images, ref), nil
}

func (f *fakeVMs) state() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.vm.State
}

type env struct {
	t     *testing.T
	store domain.Store
	vms   *fakeVMs
	prof  *domain.ResolvedProfile
	svc   *Service
	agent *domain.Agent
	logs  *bytes.Buffer
}

// newEnv must run in a synctest bubble: its fake clock only moves while all
// goroutines wait, so the tests use the production timing and do not depend on
// the machine's speed. It has an agent on the ACP image whose profile now wants the OpenAI one.
// The VM's name differs from the agent's, which must not matter.
func newEnv(t *testing.T) *env {
	t.Helper()
	store, err := sqlite.Open(sqlitetest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx := context.Background()
	if err := store.CreateTeam(ctx, &domain.Team{ID: "tm", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, store: store, logs: &bytes.Buffer{}}
	e.agent = &domain.Agent{ID: "dev", Name: "Dev Agent", TeamID: "tm", NexusVMID: "vm1"}
	if err := store.CreateAgent(ctx, e.agent); err != nil {
		t.Fatal(err)
	}
	e.prof = &domain.ResolvedProfile{Runtime: "adjutant-openai", ProfileRevision: 5}
	e.vms = &fakeVMs{
		vm: domain.VM{ID: "vm1", NodeID: "node-1", Name: "allot", State: "running", Image: acpImage,
			Env: map[string]string{AgentNameEnv: "dev", FlowHoldTargetEnv: "agent:dev", "TOKEN": oldSecret, "KEEP": "unrelated-secret"}},
		container: true, drain: "running", ready: true, rev: 4, bootRev: 5, polls: 2, stopPolls: 2,
		images: []string{acpImage, openaiImage, openaiAllotImage}, fail: map[string]error{}, failTimes: map[string]int{}, brokenBoot: map[string]bool{},
	}
	images, err := NewImages(map[string]map[string]string{
		"adjutant-acp":    {"base": acpImage, "allot": acpAllotImage, "media": "localhost/adjutant-acp-media:v1"},
		"adjutant-openai": {"base": openaiImage, "allot": openaiAllotImage},
	})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	e.svc = New(Config{
		Store: store, VMs: e.vms,
		Resolve: func(context.Context, *domain.Agent) (*domain.ResolvedProfile, error) { return e.prof, nil },
		Images:  images,
		Env:     map[string]map[string]string{"adjutant-openai": {"TOKEN": newSecret, "ADDED": "added-value"}},
		NewID:   func() string { n++; return fmt.Sprintf("rp_%d", n) },
		Timing:  DefaultTiming(),
		Logger:  log.NewWithOptions(e.logs, log.Options{Level: log.DebugLevel}),
	})
	return e
}

func (e *env) request(source string) *domain.AgentReplacement {
	e.t.Helper()
	r, err := e.svc.Request(context.Background(), e.agent, "kim", source)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) latest() *domain.AgentReplacement {
	e.t.Helper()
	list, err := e.store.ListAgentReplacements(context.Background(), "dev", 1)
	if err != nil || len(list) != 1 {
		e.t.Fatalf("replacements = %v, %v", list, err)
	}
	return list[0]
}

// finished runs the worker once and checks the outcome and what must always
// hold: the secrets are gone, the lock is free and the agent runs.
func (e *env) finished(want domain.ReplacementState, errPart string) *domain.AgentReplacement {
	e.t.Helper()
	e.svc.RunPending(context.Background())
	r := e.latest()
	if r.State != want || !strings.Contains(r.Error, errPart) || (errPart == "") != (r.Error == "") {
		e.t.Fatalf("state %s error %q, want %s %q\ncalls %v", r.State, r.Error, want, errPart, e.vms.calls)
	}
	if r.PrevEnv != nil {
		e.t.Error("prev_env kept after the end")
	}
	if _, err := e.store.GetReplacementLock(context.Background(), "dev"); !errors.Is(err, domain.ErrNotFound) {
		e.t.Errorf("lock not released: %v", err)
	}
	for _, secret := range []string{oldSecret, newSecret, "unrelated-secret", "added-value"} {
		if strings.Contains(e.logs.String(), secret) || strings.Contains(r.Error, secret) {
			e.t.Errorf("%q leaked into the log or error", secret)
		}
	}
	if !e.vms.gone && e.vms.state() != "running" {
		e.t.Errorf("the agent was left %s", e.vms.state())
	}
	return r
}

func (e *env) calls(want ...string) {
	e.t.Helper()
	if !slices.Equal(e.vms.calls, want) {
		e.t.Errorf("calls = %v\nwant    %v", e.vms.calls, want)
	}
}

func (e *env) config(image, token string, added bool) {
	e.t.Helper()
	_, has := e.vms.vm.Env["ADDED"]
	if e.vms.vm.Image != image || e.vms.vm.Env["TOKEN"] != token || has != added || e.vms.vm.Env["KEEP"] != "unrelated-secret" {
		e.t.Errorf("VM config = %s %v", e.vms.vm.Image, e.vms.vm.Env)
	}
}

func TestReplace_ImageAndEnv(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.request(domain.ReplacementSourceProfile)
		var prevEnv map[string]*string
		e.vms.hook = func(op string) {
			if strings.HasPrefix(op, "image") {
				prevEnv = e.latest().PrevEnv
			}
		}
		r := e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "image "+openaiImage, "env", "start")
		e.config(openaiImage, newSecret, true)
		if r.PrevImage != acpImage || r.TargetImage != openaiImage || r.TargetRevision != 5 || r.DrainStartedAt.IsZero() || r.DrainedAt.IsZero() {
			t.Errorf("replacement = %+v", r)
		}
		// Only the changed keys are ever stored.
		if len(prevEnv) != 2 || *prevEnv["TOKEN"] != oldSecret || prevEnv["ADDED"] != nil {
			t.Errorf("prev_env had %d keys", len(prevEnv))
		}
		for _, want := range []string{"action=agent.replacement.request", "action=agent.replacement.applied", "actor=kim", "nexus_vm_id=vm1"} {
			if !strings.Contains(e.logs.String(), want) {
				t.Errorf("audit log lacks %s", want)
			}
		}
	})
}

func TestReplace_ProfileOnly(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.prof.Runtime = "adjutant-acp"
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "start")

		// The agent has this revision now: a queued profile change has nothing to
		// do, an explicit request still restarts.
		e.vms.calls = nil
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementApplied, "")
		e.calls()
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "start")
	})
}

// Without a profile the runtime reports revision 0, whatever Hive's counter is.
func TestReplace_ProfileRemoved(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.prof, e.vms.bootRev = nil, 0
		e.request(domain.ReplacementSourceProfile)
		if r := e.finished(domain.ReplacementApplied, ""); r.TargetRevision != 0 {
			t.Errorf("target revision = %d", r.TargetRevision)
		}
		e.calls("drain", "stop", "start")
	})
}

func TestReplace_PreflightLeavesAgentAlone(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(e *env)
		want  string
	}{
		"gone": {func(e *env) { e.vms.gone = true }, "must update the agent's nexus_vm_id"},
		"other agent": {func(e *env) {
			e.vms.vm.Name = "dev"
			e.vms.vm.Env[AgentNameEnv] = "other"
		}, "belongs to another agent"},
		"display name":  {func(e *env) { e.vms.vm.Env[AgentNameEnv] = e.agent.Name }, "belongs to another agent"},
		"other case":    {func(e *env) { e.vms.vm.Env[AgentNameEnv] = "Dev" }, "belongs to another agent"},
		"no agent name": {func(e *env) { delete(e.vms.vm.Env, AgentNameEnv) }, "missing or not readable"},
		"empty name":    {func(e *env) { e.vms.vm.Env[AgentNameEnv] = "" }, "missing or not readable"},
		"env omitted":   {func(e *env) { e.vms.vm.Env = nil }, "missing or not readable"},
		"vm draining":   {func(e *env) { e.vms.vm.Draining, e.vms.stopLeft = true, 10 }, "stopped or stopping"},
		"agent drained": {func(e *env) { e.vms.drain = "drained" }, "already drained"},
		"old adjutant":  {func(e *env) { e.vms.old = true }, "older Adjutant"},
		"exec fails":    {func(e *env) { e.vms.fail["status"] = errors.New("exited with code 1") }, "exited with code 1"},
		"no image":      {func(e *env) { e.vms.images = []string{acpImage} }, "is not on node"},
		"unmapped":      {func(e *env) { e.prof.Runtime = "custom" }, `no image is configured for variant "base" of runtime "custom"`},
		"no variant":    {func(e *env) { e.vms.vm.Image = "localhost/adjutant-acp-media:v2" }, `variant "media" of runtime "adjutant-openai"`},
		"unknown image": {func(e *env) { e.vms.vm.Image = "localhost/adjutant-acp-scope:v1" }, "localhost/adjutant-acp-scope:v1 is not listed in the runtime images"},
		"unregistered": {func(e *env) {
			a := *e.agent
			a.NexusVMID = ""
			if err := e.store.UpdateAgent(context.Background(), &a); err != nil {
				t.Fatal(err)
			}
		}, "no nexus_vm_id"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.request(domain.ReplacementSourceManual)
				tc.setup(e)
				e.finished(domain.ReplacementFailed, tc.want)
				e.calls()
			})
		})
	}
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.agent.NexusVMID = ""
		if _, err := e.svc.Request(context.Background(), e.agent, "kim", ""); !errors.Is(err, ErrNoVM) {
			t.Errorf("request without a VM err = %v", err)
		}
		if _, err := (*Service)(nil).Request(context.Background(), e.agent, "kim", ""); !errors.Is(err, ErrDisabled) {
			t.Errorf("disabled err = %v", err)
		}
	})
}

func TestReplace_DrainTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.polls = -1
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "did not become idle")
		e.calls("drain", "cancel")
		if e.vms.drain != "running" {
			t.Errorf("agent is %s", e.vms.drain)
		}

		e.vms.calls = nil
		e.vms.fail["cancel"] = errors.New("exited with code 1")
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "Cancelling the drain failed too")
		e.calls("drain", "cancel", "cancel", "cancel") // never a stop
		if !strings.Contains(e.logs.String(), "ALERT") {
			t.Error("no alert logged")
		}
	})
}

func TestReplace_DrainCancelledOutside(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.polls = -1
		e.request(domain.ReplacementSourceManual)
		n := 0
		e.vms.hook = func(op string) {
			if op == "status" {
				if n++; n == 4 {
					e.vms.mu.Lock()
					e.vms.drain = "running"
					e.vms.mu.Unlock()
				}
			}
		}
		e.finished(domain.ReplacementFailed, "cancelled from outside")
		e.calls("drain")
	})
}

// A drained agent resumes work after 15 minutes; it must not be stopped then.
func TestReplace_ResumedBeforeStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		r := e.request(domain.ReplacementSourceManual)
		r.State, r.DrainedAt = domain.ReplacementStopping, time.Now().Add(-time.Hour)
		if err := e.store.UpdateAgentReplacement(context.Background(), r); err != nil {
			t.Fatal(err)
		}
		e.finished(domain.ReplacementFailed, "went back to work")
		e.calls("cancel")
	})
}

func TestReplace_StopFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.fail["stop"] = errState
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "could not be stopped")
		e.calls("drain", "stop", "stop", "stop", "cancel")
	})
}

// Nexus accepts a stop at once, and the VM keeps running until it has exited.
// Hive, even a restarted one, asks once and touches nothing before that.
func TestReplace_WaitsForAsyncStop(t *testing.T) {
	t.Parallel()
	const polls = 4
	forward := []string{"drain", "stop", "image " + openaiImage, "env", "start"}
	back := []string{"stop", "image " + acpImage, "env", "start"}
	for name, tc := range map[string]struct {
		rollBack bool
		restart  bool
	}{
		"replace":                  {},
		"roll back":                {rollBack: true},
		"replace, Hive restarts":   {restart: true},
		"roll back, Hive restarts": {rollBack: true, restart: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.vms.stopPolls = polls
				e.vms.brokenBoot[openaiImage] = tc.rollBack
				e.request(domain.ReplacementSourceManual)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				wantStops := 1
				if tc.rollBack {
					wantStops = 2
				}
				var stops, reads int
				var stoppedAt time.Time
				e.vms.hook = func(op string) {
					switch {
					case op == "stop":
						stops, reads, stoppedAt = stops+1, 0, time.Now()
					case op == "get":
						if reads++; tc.restart && stops == wantStops && reads == 2 {
							cancel()
						}
					case strings.HasPrefix(op, "image"):
						if !tc.restart && (reads != polls+1 || time.Since(stoppedAt) != (polls+1)*e.svc.Timing.Retry) {
							t.Errorf("%s after %d reads in %s", op, reads, time.Since(stoppedAt))
						}
					}
				}
				e.svc.RunPending(ctx)
				if tc.restart {
					if e.latest().State.Terminal() || !e.vms.vm.Draining {
						t.Fatalf("not interrupted while draining: %s", e.latest().State)
					}
				}
				if tc.rollBack {
					e.finished(domain.ReplacementFailed, "credential folder")
					e.calls(slices.Concat(forward, back)...)
					e.config(acpImage, oldSecret, false)
				} else {
					e.finished(domain.ReplacementApplied, "")
					e.calls(forward...)
					e.config(openaiImage, newSecret, true)
				}
			})
		})
	}
}

// Nexus may be about to restart a VM that went down by itself, so it is told to
// keep the VM stopped before anything is changed.
func TestReplace_HoldsCrashedVM(t *testing.T) {
	t.Parallel()
	forward := []string{"drain", "stop", "image " + openaiImage, "env", "start"}
	for state, want := range map[domain.ReplacementState][]string{
		domain.ReplacementStopping:    forward,
		domain.ReplacementRollingBack: slices.Concat(forward, []string{"stop", "image " + acpImage, "env", "start"}),
	} {
		t.Run(string(state), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				rollBack := state == domain.ReplacementRollingBack
				e.vms.brokenBoot[openaiImage] = rollBack
				e.request(domain.ReplacementSourceManual)
				crashed := false
				e.vms.hook = func(op string) {
					if op == "get" && !crashed && e.latest().State == state {
						crashed = true
						e.vms.mu.Lock()
						e.vms.vm.State, e.vms.vm.ExitReason = "stopped", "crashed"
						e.vms.mu.Unlock()
					}
				}
				if rollBack {
					e.finished(domain.ReplacementFailed, "previous configuration")
				} else {
					e.finished(domain.ReplacementApplied, "")
				}
				e.calls(want...)
			})
		})
	}
}

// Nexus reports a failed stop only by the VM running on.
func TestReplace_AcceptedStopFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.keepsUp = true
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "kept running")
		e.calls("drain", "stop", "stop", "stop", "cancel")

		e = newEnv(t)
		e.vms.brokenBoot[openaiImage] = true
		e.vms.hook = func(op string) {
			if op == "start" {
				e.vms.mu.Lock()
				e.vms.keepsUp = true
				e.vms.mu.Unlock()
			}
		}
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "does not stop")
	})
}

func TestReplace_TransientErrorsAreRetried(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		for _, op := range []string{"drain", "stop", "image " + openaiImage, "env", "start"} {
			e.vms.fail[op], e.vms.failTimes[op] = errors.New("connection refused"), 1
		}
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.config(openaiImage, newSecret, true)
	})
}

func TestReplace_RollsBack(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(e *env)
		want  string
	}{
		"image": {func(e *env) { e.vms.fail["image "+openaiImage] = errState }, "could not be updated"},
		"env": {func(e *env) {
			e.vms.fail["env"], e.vms.failTimes["env"] = fmt.Errorf("rejected %s and %s", oldSecret, newSecret), 3
		}, "could not be updated"},
		"start":  {func(e *env) { e.vms.fail["start"], e.vms.failTimes["start"] = errState, 3 }, "could not be started"},
		"verify": {func(e *env) { e.vms.brokenBoot[openaiImage] = true }, "credential folder is not mounted"},
		"stale revision": {func(e *env) {
			e.vms.bootRev = 4
		}, "profile revision 4 of 5"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				tc.setup(e)
				// The hook runs before the VM is restored and started.
				hooked := 0
				e.svc.OnRollBack(func(_ context.Context, r *domain.AgentReplacement) {
					if r.State != domain.ReplacementRollingBack || slices.Contains(e.vms.calls, "image "+acpImage) {
						t.Errorf("hook ran in state %s after %v", r.State, e.vms.calls)
					}
					hooked++
				})
				e.request(domain.ReplacementSourceManual)
				e.finished(domain.ReplacementFailed, tc.want)
				if hooked != 1 {
					t.Errorf("rollback hook ran %d times", hooked)
				}
				e.config(acpImage, oldSecret, false)
				// The old container may be gone even if the image never changed.
				if !slices.Contains(e.vms.calls, "image "+acpImage) {
					t.Errorf("previous image was not set again: %v", e.vms.calls)
				}
			})
		})
	}
}

// A broken profile on an unchanged VM has nothing to restore, so the agent is
// not stopped again: its runtime recovers once the profile is corrected.
func TestReplace_BrokenProfileWithoutVMChange(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.prof.Runtime = "adjutant-acp"
		e.vms.brokenBoot[acpImage] = true
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "credential folder")
		e.calls("drain", "stop", "start")
	})
}

func TestReplace_RollbackFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.fail["image "+openaiImage] = errState
		e.vms.fail["image "+acpImage] = errState
		e.request(domain.ReplacementSourceManual)
		e.svc.RunPending(context.Background())
		r := e.latest()
		if r.State != domain.ReplacementFailed || !strings.Contains(r.Error, "Rollback failed") || !strings.Contains(r.Error, "[ADDED TOKEN]") || r.PrevEnv != nil {
			t.Fatalf("replacement = %+v", r)
		}
		if last := e.vms.calls[len(e.vms.calls)-1]; last != "start" {
			t.Errorf("last call = %s, want a final start", last)
		}

		// While Nexus cannot be reached, the rollback keeps waiting instead.
		e = newEnv(t)
		e.vms.fail["image "+openaiImage] = errState
		e.vms.fail["image "+acpImage], e.vms.failTimes["image "+acpImage] = errors.New("connection refused"), 50
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "previous configuration")
		e.config(acpImage, oldSecret, false)
	})
}

// Hive is stopped at every single Nexus call, before and after it took effect.
// A new process must finish the job without leaving the agent down.
func TestReplace_ResumesAfterCrash(t *testing.T) {
	t.Parallel()
	ops := []string{"drain", "status", "get", "stop", "image " + openaiImage, "env", "start"}
	for _, op := range ops {
		for nth := 1; nth <= 4; nth++ {
			for _, broken := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/broken=%t", strings.Fields(op)[0], nth, broken), func(t *testing.T) {
					t.Parallel()
					synctest.Test(t, func(t *testing.T) {
						e := newEnv(t)
						e.vms.brokenBoot[openaiImage] = broken
						e.request(domain.ReplacementSourceManual)
						ctx, cancel := context.WithCancel(context.Background())
						defer cancel()
						seen := 0
						e.vms.hook = func(got string) {
							if got == op {
								if seen++; seen == nth {
									cancel()
								}
							}
						}
						e.svc.RunPending(ctx)
						e.vms.hook = nil
						if broken {
							e.finished(domain.ReplacementFailed, "credential folder")
							e.config(acpImage, oldSecret, false)
						} else {
							e.finished(domain.ReplacementApplied, "")
							e.config(openaiImage, newSecret, true)
						}
					})
				})
			}
		}
	}
}

// A rollback that Hive resumes after a restart runs the hook again before it
// restores the VM.
func TestReplace_RollBackHookAfterRestart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.fail["image "+openaiImage] = errState
		e.request(domain.ReplacementSourceManual)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		hooked := 0
		e.svc.OnRollBack(func(_ context.Context, r *domain.AgentReplacement) {
			if r.State != domain.ReplacementRollingBack || slices.Contains(e.vms.calls, "image "+acpImage) {
				t.Errorf("hook ran in state %s after %v", r.State, e.vms.calls)
			}
			if hooked++; hooked == 1 {
				cancel() // Hive stops right after the rollback began.
			}
		})
		e.svc.RunPending(ctx)
		if r := e.latest(); r.State != domain.ReplacementRollingBack {
			t.Fatalf("state %s after the stop, want rolling_back", r.State)
		}
		e.finished(domain.ReplacementFailed, "could not be updated")
		if hooked != 2 {
			t.Errorf("rollback hook ran %d times, want once per run", hooked)
		}
		e.config(acpImage, oldSecret, false)
	})
}

func TestReplace_Lock(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		steal := func(e *env, holder string) {
			if err := e.store.ReleaseReplacementLock(ctx, "dev", "", true); err != nil {
				t.Error(err)
			}
			if _, err := e.store.AcquireReplacementLock(ctx, "dev", holder, "", time.Hour); err != nil {
				t.Error(err)
			}
		}

		// Held by a rollout: wait, then proceed.
		e := newEnv(t)
		steal(e, "rollout")
		e.request(domain.ReplacementSourceManual)
		e.svc.RunPending(ctx)
		if r := e.latest(); r.State != domain.ReplacementPending || len(e.vms.calls) != 0 {
			t.Fatalf("state %s, calls %v", r.State, e.vms.calls)
		}
		if err := e.store.ReleaseReplacementLock(ctx, "dev", "rollout", false); err != nil {
			t.Fatal(err)
		}
		e.finished(domain.ReplacementApplied, "")

		// Lost before the stop: leave the agent, and the drain, to the new holder.
		e = newEnv(t)
		e.vms.polls = -1
		e.request(domain.ReplacementSourceManual)
		e.vms.hook = func(op string) {
			if op == "drain" {
				steal(e, "rollout")
			}
		}
		e.svc.RunPending(ctx)
		if r := e.latest(); r.State != domain.ReplacementFailed || !strings.Contains(r.Error, "lock was lost") {
			t.Fatalf("replacement = %+v", r)
		}
		e.calls("drain")

		// Lost after the stop: wait for the lock, never leave the agent down.
		e = newEnv(t)
		e.request(domain.ReplacementSourceManual)
		e.vms.hook = func(op string) {
			if op == "stop" {
				steal(e, "rollout")
				time.AfterFunc(time.Minute, func() { _ = e.store.ReleaseReplacementLock(ctx, "dev", "rollout", false) })
			}
		}
		e.finished(domain.ReplacementApplied, "")
	})
}

func TestReplace_WorkerRunsQueue(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); e.svc.Run(ctx) }()
		e.request(domain.ReplacementSourceManual)
		for end := time.Now().Add(time.Hour); !e.latest().State.Terminal() && time.Now().Before(end); {
			time.Sleep(time.Second)
		}
		cancel()
		<-done
		if r := e.latest(); r.State != domain.ReplacementApplied {
			t.Errorf("state = %s (%s)", r.State, r.Error)
		}
	})
}

// A change that does not switch the runtime keeps a customised image, whatever
// its tag; a switch moves the agent to the same variant.
func TestReplace_Variants(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ runtime, want string }{
		{"adjutant-acp", "localhost/adjutant-acp-allot:v7"},
		{"adjutant-openai", openaiAllotImage},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.vms.vm.Image = "localhost/adjutant-acp-allot:v7"
				e.prof.Runtime = tc.runtime
				e.request(domain.ReplacementSourceProfile)
				e.finished(domain.ReplacementApplied, "")
				if e.vms.vm.Image != tc.want {
					t.Errorf("image = %s, want %s", e.vms.vm.Image, tc.want)
				}
				if tc.runtime == "adjutant-acp" {
					e.calls("drain", "stop", "start") // no PUT /image
				}
			})
		})
	}
}

// One failed status read must not cut off a turn, but an agent that never
// answers must still be rolled back.
func TestReplace_RollbackStatusErrors(t *testing.T) {
	t.Parallel()
	steps := []string{"drain", "stop", "image " + openaiImage, "env", "start"}
	back := []string{"stop", "image " + acpImage, "env", "start"}
	for name, tc := range map[string]struct {
		failures int // 0 = always
		outage   int // failed VM reads after the first failed status read
		old      bool
		want     []string
	}{
		"one error":           {failures: 1, want: slices.Concat(steps, []string{"drain"}, back)},
		"last attempt":        {failures: maxStatusErrors - 1, want: slices.Concat(steps, []string{"drain"}, back)},
		"nexus outage":        {failures: 1, outage: 100, want: slices.Concat(steps, []string{"drain"}, back)},
		"never answers":       {want: slices.Concat(steps, back)},
		"cannot report ready": {failures: 1, old: true, want: slices.Concat(steps, []string{"drain"}, back)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.vms.bootRev = 4 // starts and works, but never reaches revision 5
				e.request(domain.ReplacementSourceManual)
				armed := false
				e.vms.hook = func(op string) {
					e.vms.mu.Lock()
					defer e.vms.mu.Unlock()
					if op == "start" {
						e.vms.old, e.vms.polls = tc.old, 2
					}
					if op != "status" || armed || e.latest().State != domain.ReplacementRollingBack {
						return
					}
					armed = true
					e.vms.fail["status"] = errors.New("connection refused")
					if tc.failures > 0 {
						e.vms.failTimes["status"] = tc.failures
					}
					if tc.outage > 0 {
						e.vms.fail["get"], e.vms.failTimes["get"] = errors.New("connection refused"), tc.outage
					}
				}
				e.finished(domain.ReplacementFailed, "previous configuration")
				e.calls(tc.want...)
				e.config(acpImage, oldSecret, false)
			})
		})
	}
}

// fakeProfiles stands in for daemon.ProfileService: the agent's own profile
// and a revision that moves when the restored profile differs.
type fakeProfiles struct {
	e        *env
	own      *domain.ProfileSpec
	restores int // that changed the profile
	calls    int
}

func (p *fakeProfiles) restore(_ context.Context, _ *domain.Agent, spec *domain.ProfileSpec) error {
	p.calls++
	p.e.vms.mu.Lock()
	p.e.vms.calls = append(p.e.vms.calls, "profile")
	p.e.vms.mu.Unlock()
	spec = domain.RestoredOwnProfile(p.own, spec)
	if (spec == nil) == (p.own == nil) && (spec == nil || spec.Account == p.own.Account) {
		return nil
	}
	p.own = spec
	p.restores++
	p.e.prof.ProfileRevision++
	return nil
}

// withProfiles makes e's profile change one of the agent's own profile, from
// prev (nil: none) to the profile in e.prof.
func (e *env) withProfiles(prev *domain.ProfileSpec) *fakeProfiles {
	p := &fakeProfiles{e: e, own: &domain.ProfileSpec{Account: "agy-gemini"}}
	e.svc.RestoreProfile = p.restore
	if _, err := e.svc.RequestWithPrevProfile(context.Background(), e.agent, "kim", domain.ReplacementSourceProfile, prev); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func TestReplace_RollsBackProfile(t *testing.T) {
	t.Parallel()
	steps := []string{"drain", "stop", "image " + openaiImage, "env", "start"}
	for name, prev := range map[string]*domain.ProfileSpec{
		"own profile":    {Account: "openai", Model: "m1"},
		"no own profile": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.vms.brokenBoot[openaiImage] = true
				p := e.withProfiles(prev)
				if r := e.latest(); !r.PrevProfileSaved || (r.PrevProfile == nil) != (prev == nil) {
					t.Fatalf("stored previous profile = %v saved=%t", r.PrevProfile, r.PrevProfileSaved)
				}
				e.finished(domain.ReplacementFailed, "credential folder")
				// The profile is back before the VM starts again.
				e.calls(slices.Concat(steps, []string{"stop", "profile", "image " + acpImage, "env", "start"})...)
				e.config(acpImage, oldSecret, false)
				if p.restores != 1 || p.e.prof.ProfileRevision != 6 || (p.own == nil) != (prev == nil) {
					t.Errorf("restores %d, revision %d, own %v", p.restores, e.prof.ProfileRevision, p.own)
				}
				if !strings.Contains(e.logs.String(), "action=agent.replacement.profile_restored") {
					t.Error("no audit of the restored profile")
				}
			})
		})
	}
}

// A replacement without a recorded profile only restores the VM.
func TestReplace_RollbackWithoutPrevProfile(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.brokenBoot[openaiImage] = true
		p := &fakeProfiles{e: e}
		e.svc.RestoreProfile = p.restore
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementFailed, "credential folder")
		if p.calls != 0 {
			t.Errorf("profile restored %d times", p.calls)
		}
	})
}

// On the branch where the VM already runs its previous image and environment,
// the profile is restored too.
func TestReplace_RollsBackProfileWithoutVMChange(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.prof.Runtime = "adjutant-acp"
		e.vms.brokenBoot[acpImage] = true
		p := e.withProfiles(&domain.ProfileSpec{Account: "openai"})
		e.finished(domain.ReplacementFailed, "previous image and environment")
		e.calls("drain", "stop", "start", "profile")
		if p.restores != 1 {
			t.Errorf("restores = %d", p.restores)
		}
	})
}

// Hive stops at each step of the rollback, also right after the profile was
// restored. The resumed rollback does not restore it again.
func TestReplace_ProfileRestoredOnceAfterRestart(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"stop", "profile", "image " + acpImage, "env", "start"} {
		t.Run(strings.Fields(op)[0], func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.vms.brokenBoot[openaiImage] = true
				p := e.withProfiles(&domain.ProfileSpec{Account: "openai"})
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				e.vms.hook = func(got string) {
					if got == op && e.latest().State == domain.ReplacementRollingBack {
						cancel()
					}
				}
				restore := e.svc.RestoreProfile
				e.svc.RestoreProfile = func(ctx context.Context, a *domain.Agent, spec *domain.ProfileSpec) error {
					err := restore(ctx, a, spec)
					if op == "profile" {
						cancel() // after it took effect
					}
					return err
				}
				e.svc.RunPending(ctx)
				e.vms.hook = nil
				if r := e.latest(); r.State != domain.ReplacementRollingBack {
					t.Fatalf("state %s after the stop, want rolling_back", r.State)
				}
				e.finished(domain.ReplacementFailed, "credential folder")
				e.config(acpImage, oldSecret, false)
				if p.restores != 1 || e.prof.ProfileRevision != 6 {
					t.Errorf("restores %d, revision %d", p.restores, e.prof.ProfileRevision)
				}
			})
		})
	}
}

// An agent that stays at work keeps the new image, environment and profile.
func TestReplace_BusyAgentKeepsNewProfile(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.bootRev = 4 // works, but never reports revision 5
		p := e.withProfiles(&domain.ProfileSpec{Account: "openai"})
		e.vms.hook = func(op string) {
			if op == "start" {
				e.vms.mu.Lock()
				e.vms.polls = -1 // never finishes its turn
				e.vms.mu.Unlock()
			}
		}
		e.finished(domain.ReplacementFailed, "left on the new image")
		e.config(openaiImage, newSecret, true)
		if p.calls != 0 || p.own.Account != "agy-gemini" {
			t.Errorf("profile restored: calls %d, own %v", p.calls, p.own)
		}
	})
}

// An account rollout's hook restores the same profile first; the replacement
// then leaves it alone, so the revision moves once. A profile saved again
// meanwhile is not undone either.
func TestReplace_ProfileRestoreCooperates(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.brokenBoot[openaiImage] = true
		prev := &domain.ProfileSpec{Account: "openai"}
		p := e.withProfiles(prev)
		e.svc.OnRollBack(func(ctx context.Context, _ *domain.AgentReplacement) {
			if err := p.restore(ctx, e.agent, prev); err != nil {
				t.Error(err)
			}
		})
		e.finished(domain.ReplacementFailed, "credential folder")
		if p.calls != 1 || p.restores != 1 || e.prof.ProfileRevision != 6 {
			t.Errorf("calls %d, restores %d, revision %d", p.calls, p.restores, e.prof.ProfileRevision)
		}

		e = newEnv(t)
		e.vms.brokenBoot[openaiImage] = true
		p = e.withProfiles(prev)
		e.vms.hook = func(op string) {
			if op == "start" && e.prof.ProfileRevision == 5 {
				e.prof.ProfileRevision = 7 // saved again by someone
			}
		}
		e.finished(domain.ReplacementFailed, "credential folder")
		if p.calls != 0 || p.own.Account != "agy-gemini" {
			t.Errorf("newer profile undone: calls %d, own %v", p.calls, p.own)
		}
	})
}

// A profile that cannot be restored must not keep the agent stopped.
func TestReplace_ProfileRestoreFails(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.vms.brokenBoot[openaiImage] = true
		e.withProfiles(&domain.ProfileSpec{Account: "openai"})
		calls := 0
		e.svc.RestoreProfile = func(context.Context, *domain.Agent, *domain.ProfileSpec) error {
			calls++
			return errors.New("database is locked")
		}
		e.finished(domain.ReplacementFailed, "previous profile could not be restored")
		e.config(acpImage, oldSecret, false)
		if calls != maxAttempts || !strings.Contains(e.logs.String(), "ALERT replacement: the previous profile") {
			t.Errorf("%d attempts, alert logged: %t", calls, strings.Contains(e.logs.String(), "ALERT"))
		}
	})
}

const nativeImage = "localhost/adjutant-native:v1"

// An adjutant-native agent gets the adjutant-openai image and environment while
// only those are configured.
func TestReplace_NativeFallsBackToOpenAI(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.prof.Runtime = "adjutant-native"
		e.request(domain.ReplacementSourceProfile)
		if r := e.finished(domain.ReplacementApplied, ""); r.TargetRuntime != "adjutant-openai" {
			t.Errorf("target runtime = %q", r.TargetRuntime)
		}
		e.calls("drain", "stop", "image "+openaiImage, "env", "start")
		e.config(openaiImage, newSecret, true)
	})
}

// Once both are configured, the exact runtime wins and the agent moves from
// the adjutant-openai image to the adjutant-native one, keeping the
// adjutant-openai environment while only that is configured.
func TestReplace_NativeExactWins(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		images, err := NewImages(map[string]map[string]string{
			"adjutant-acp":    {"base": acpImage, "allot": acpAllotImage},
			"adjutant-openai": {"base": openaiImage, "allot": openaiAllotImage},
			"adjutant-native": {"base": nativeImage},
		})
		if err != nil {
			t.Fatal(err)
		}
		e.svc.Images = images
		e.vms.images = append(e.vms.images, nativeImage)
		e.vms.vm.Image = openaiImage
		e.prof.Runtime = "adjutant-native"
		e.request(domain.ReplacementSourceProfile)
		if r := e.finished(domain.ReplacementApplied, ""); r.TargetRuntime != "adjutant-native" {
			t.Errorf("target runtime = %q", r.TargetRuntime)
		}
		e.calls("drain", "stop", "image "+nativeImage, "env", "start")
		e.config(nativeImage, newSecret, true)

		// The exact environment wins too.
		e.svc.Env = map[string]map[string]string{
			"adjutant-openai": {"TOKEN": newSecret, "ADDED": "added-value"},
			"adjutant-native": {"TOKEN": oldSecret},
		}
		e.vms.calls = nil
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "env", "start")
		e.config(nativeImage, oldSecret, true)
	})
}

func TestReplace_FlowHoldTarget(t *testing.T) {
	t.Parallel()
	t.Run("added and rolled back", func(t *testing.T) {
		t.Parallel()
		for name, wrong := range map[string]*string{"missing": nil, "wrong": new(string)} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					e := newEnv(t)
					e.prof.Runtime = "adjutant-acp" // nothing else to change
					if wrong == nil {
						delete(e.vms.vm.Env, FlowHoldTargetEnv)
					} else {
						e.vms.vm.Env[FlowHoldTargetEnv] = "agent:other"
					}
					e.request(domain.ReplacementSourceProfile)
					e.finished(domain.ReplacementApplied, "")
					e.calls("drain", "stop", "env", "start")
					if got := e.vms.vm.Env[FlowHoldTargetEnv]; got != "agent:dev" {
						t.Errorf("%s = %q", FlowHoldTargetEnv, got)
					}

					// A failed replacement restores the previous value.
					e2 := newEnv(t)
					if wrong == nil {
						delete(e2.vms.vm.Env, FlowHoldTargetEnv)
					} else {
						e2.vms.vm.Env[FlowHoldTargetEnv] = "agent:other"
					}
					e2.vms.brokenBoot[openaiImage] = true
					e2.request(domain.ReplacementSourceManual)
					e2.finished(domain.ReplacementFailed, "credential folder is not mounted")
					got, ok := e2.vms.vm.Env[FlowHoldTargetEnv]
					if wrong == nil && ok {
						t.Errorf("rollback kept %s = %q", FlowHoldTargetEnv, got)
					}
					if wrong != nil && got != "agent:other" {
						t.Errorf("rollback set %s = %q", FlowHoldTargetEnv, got)
					}
				})
			})
		}
	})
	t.Run("already right", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t)
			e.prof.Runtime = "adjutant-acp"
			e.request(domain.ReplacementSourceProfile)
			e.finished(domain.ReplacementApplied, "")
			// No env patch: the value was already right.
			e.calls("drain", "stop", "start")
		})
	})
}

// putAllowRootSpec gives agent dev a wake spec that allows a root image.
func putAllowRootSpec(t *testing.T, store Store) {
	t.Helper()
	w := &domain.AgentWakeSpec{AgentID: "dev", Tags: []string{"agent"}, AllowRoot: true, AllowRootReason: "adjutant starts as root"}
	if err := store.PutAgentWakeSpec(context.Background(), w); err != nil {
		t.Fatal(err)
	}
}

var allowRootOpts = domain.SetImageOptions{AllowRoot: true, AllowRootReason: "adjutant starts as root"}

// A replacement sends the wake spec's allow_root with the target image, and
// nothing with the previous image on a rollback, so Nexus keeps the VM's
// setting.
func TestReplace_SendsAllowRootWithTargetImageOnly(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		spec   bool
		broken bool
		want   []imageCall
	}{
		"applied":            {spec: true, want: []imageCall{{openaiImage, allowRootOpts}}},
		"rolled back":        {spec: true, broken: true, want: []imageCall{{openaiImage, allowRootOpts}, {acpImage, domain.SetImageOptions{}}}},
		"without allow_root": {want: []imageCall{{openaiImage, domain.SetImageOptions{}}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				if tc.spec {
					putAllowRootSpec(t, e.store)
				}
				e.vms.brokenBoot[openaiImage] = tc.broken
				e.request(domain.ReplacementSourceManual)
				if tc.broken {
					e.finished(domain.ReplacementFailed, "credential folder is not mounted")
				} else {
					e.finished(domain.ReplacementApplied, "")
				}
				if !slices.Equal(e.vms.imageOpts, tc.want) {
					t.Errorf("image calls = %+v, want %+v", e.vms.imageOpts, tc.want)
				}
			})
		})
	}
}
