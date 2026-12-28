// SPDX-License-Identifier: Apache-2.0
package nexus

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

type reply struct {
	status int
	body   string
}

func serve(t *testing.T, replies map[string]reply) (*Client, *[]string) {
	t.Helper()
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(b)))
		rep, ok := replies[r.Method+" "+r.URL.Path]
		if !ok || r.Header.Get("Authorization") != "Bearer tok" {
			rep = reply{http.StatusNotFound, `{"detail":"not found"}`}
		}
		w.WriteHeader(rep.status)
		_, _ = io.WriteString(w, rep.body)
	}))
	t.Cleanup(srv.Close)
	tok := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tok, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{URL: srv.URL + "/", TokenFile: tok})
	if err != nil {
		t.Fatal(err)
	}
	return c, &got
}

func TestExecRunsOnlyFixedCommands(t *testing.T) {
	c, got := serve(t, map[string]reply{"POST /v1/vms/vm1/exec": {200, `{"exit_code":0,"stdout":"{\"state\":\"drained\",\"profile_revision\":7,\"ready\":true}\n","stderr":""}`}})
	ctx := context.Background()
	if err := c.Drain(ctx, "vm1"); err != nil {
		t.Fatal(err)
	}
	if err := c.CancelDrain(ctx, "vm1"); err != nil {
		t.Fatal(err)
	}
	st, err := c.DrainStatus(ctx, "vm1")
	if err != nil || st.State != "drained" || st.Ready == nil || !*st.Ready || st.ProfileRevision == nil || *st.ProfileRevision != 7 {
		t.Fatalf("status = %+v, %v", st, err)
	}
	want := []string{
		`POST /v1/vms/vm1/exec {"cmd":["adjutant","drain"]}`,
		`POST /v1/vms/vm1/exec {"cmd":["adjutant","drain","--cancel"]}`,
		`POST /v1/vms/vm1/exec {"cmd":["adjutant","drain","--status","--json"]}`,
	}
	if strings.Join(*got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests = %q", *got)
	}
}

// Nexus answers 200 when the command fails.
func TestExecChecksExitCode(t *testing.T) {
	for body, want := range map[string]string{
		`{"exit_code":1,"stdout":"","stderr":"runner\nunreachable"}`: "exited with code 1: runner unreachable",
		`{"stdout":"drained"}`:               "no exit code",
		`{"exit_code":0,"stdout":"drained"}`: "no valid JSON",
	} {
		c, _ := serve(t, map[string]reply{"POST /v1/vms/vm1/exec": {200, body}})
		if _, err := c.DrainStatus(context.Background(), "vm1"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", body, err, want)
		}
	}
	// Older Adjutant releases do not report ready and profile_revision.
	c, _ := serve(t, map[string]reply{"POST /v1/vms/vm1/exec": {200, `{"exit_code":0,"stdout":"{\"state\":\"running\"}"}`}})
	if st, err := c.DrainStatus(context.Background(), "vm1"); err != nil || st.Ready != nil || st.ProfileRevision != nil {
		t.Errorf("old status = %+v, %v", st, err)
	}
}

func TestGetVM(t *testing.T) {
	c, _ := serve(t, map[string]reply{
		"GET /v1/vms/vm1":  {200, `{"id":"vm1","name":"dev","state":"running","image":"i","env":{"A":"b"}}`},
		"GET /v1/vms/dev":  {200, `{"id":"vm1","name":"dev"}`}, // Nexus resolves names too
		"GET /v1/vms/down": {503, `{"detail":"unavailable"}`},
	})
	ctx := context.Background()
	if vm, err := c.GetVM(ctx, "vm1"); err != nil || vm.Name != "dev" || vm.Env["A"] != "b" {
		t.Errorf("vm = %+v, %v", vm, err)
	}
	for _, id := range []string{"missing", "dev"} {
		if _, err := c.GetVM(ctx, id); !errors.Is(err, domain.ErrVMNotFound) {
			t.Errorf("%s: err = %v", id, err)
		}
	}
	var ae *APIError
	if _, err := c.GetVM(ctx, "down"); !errors.As(err, &ae) || ae.Status != 503 || errors.Is(err, domain.ErrVMNotFound) {
		t.Errorf("down: err = %v", err)
	}
}

func TestPatchEnvHidesResponse(t *testing.T) {
	c, got := serve(t, map[string]reply{"PATCH /v1/vms/vm1/env": {422, `{"detail":"bad value hunter22"}`}})
	err := c.PatchEnv(context.Background(), "vm1", map[string]string{"K": "hunter22"}, []string{"OLD"})
	if err == nil || strings.Contains(err.Error(), "hunter22") || !strings.Contains(err.Error(), "422") {
		t.Errorf("err = %v", err)
	}
	if (*got)[0] != `PATCH /v1/vms/vm1/env {"set":{"K":"hunter22"},"unset":["OLD"]}` {
		t.Errorf("request = %s", (*got)[0])
	}
}

func TestHasImageAsksTheRightNode(t *testing.T) {
	c, got := serve(t, map[string]reply{
		"GET /v1/peers":                 {200, `{"self":"n1","peers":[]}`},
		"GET /v1/images":                {200, `{"images":[{"ref":"localhost/a:1"}]}`},
		"GET /v1/peers/n2/v1/images":    {200, `{"images":[{"ref":"localhost/b:1"}]}`},
		"GET /v1/peers/other/v1/images": {502, `{"detail":"the peer does not answer"}`},
	})
	ctx := context.Background()
	for _, tc := range []struct {
		node, ref string
		want      bool
	}{{"n1", "localhost/a:1", true}, {"n2", "localhost/a:1", false}, {"n2", "localhost/b:1", true}, {"", "localhost/a:1", true}} {
		if ok, err := c.HasImage(ctx, tc.node, tc.ref); err != nil || ok != tc.want {
			t.Errorf("HasImage(%s, %s) = %t, %v", tc.node, tc.ref, ok, err)
		}
	}
	// A node that cannot be asked is an error, not a guess.
	for _, node := range []string{"other", "unknown"} {
		if _, err := c.HasImage(ctx, node, "localhost/a:1"); err == nil {
			t.Errorf("%s: no error", node)
		}
	}
	if (*got)[1] != "GET /v1/images?node_id=n1" {
		t.Errorf("request = %s", (*got)[1])
	}
}

func TestNewValidatesConfig(t *testing.T) {
	for _, cfg := range []Config{{URL: "nexus"}, {URL: "https://u:p@nexus"}, {URL: "https://nexus", ClientCert: "x"}, {URL: "https://nexus", ClientCert: "/no", ClientKey: "/no"}} {
		if _, err := New(cfg); err == nil {
			t.Errorf("accepted %+v", cfg)
		}
	}
}

func TestStopIsAsync(t *testing.T) {
	c, got := serve(t, map[string]reply{
		"POST /v1/vms/vm1/stop":  {202, ""}, // also when the VM is stopped already
		"POST /v1/vms/down/stop": {503, `{"detail":"daemon is shutting down"}`},
	})
	if err := c.Stop(context.Background(), "vm1", 10); err != nil {
		t.Fatal(err)
	}
	if (*got)[0] != `POST /v1/vms/vm1/stop {"async":true,"grace_sec":10}` {
		t.Errorf("request = %s", (*got)[0])
	}
	if err := c.Stop(context.Background(), "down", 10); err == nil || !strings.Contains(err.Error(), "503") {
		t.Errorf("err = %v", err)
	}
}

func TestDeletedWhenStopped(t *testing.T) {
	for body, want := range map[string]bool{
		`{"id":"vm1"}`: false,
		`{"id":"vm1","stopped_ttl_sec":0,"tags":["agent"]}`:                 false,
		`{"id":"vm1","stopped_ttl_sec":600,"tags":["agent"]}`:               true,
		`{"id":"vm1","stopped_ttl_sec":600,"tags":null}`:                    true,
		`{"id":"vm1","stopped_ttl_sec":600,"tags":["agent","do-not-reap"]}`: false,
	} {
		c, _ := serve(t, map[string]reply{"GET /v1/vms/vm1": {200, body}})
		if vm, err := c.GetVM(context.Background(), "vm1"); err != nil || vm.DeletedWhenStopped() != want {
			t.Errorf("%s: %+v, %v", body, vm, err)
		}
	}
}

func TestHealthAndUnhealthyReason(t *testing.T) {
	c, _ := serve(t, map[string]reply{
		"GET /v1/vms/vm1":       {200, `{"id":"vm1","state":"running","health":{"state":"failing","restarts":5,"gave_up":true,"last_failure":"exit 1"},"restart_gave_up":true}`},
		"POST /v1/vms/vm1/exec": {200, `{"exit_code":0,"stdout":"{\"state\":\"running\",\"ready\":false,\"healthy\":false,\"unhealthy_reason\":\"start_failed\",\"unhealthy_detail\":\"harness\\nexited\"}"}`},
	})
	ctx := context.Background()
	vm, err := c.GetVM(ctx, "vm1")
	if err != nil || vm.Health == nil || !vm.Health.GaveUp || vm.Health.Restarts != 5 || vm.Health.State != "failing" || !vm.RestartGaveUp {
		t.Fatalf("vm = %+v, %v", vm, err)
	}
	st, err := c.DrainStatus(ctx, "vm1")
	if err != nil || st.Healthy == nil || *st.Healthy || st.UnhealthyReason != "start_failed" || st.UnhealthyDetail != "harness exited" {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestWakeCalls(t *testing.T) {
	c, got := serve(t, map[string]reply{
		"POST /v1/vms":                    {201, `{"id":"vm9","name":"dev","state":"created","tags":["agent"]}`},
		"POST /v1/drives/state-1/attach":  {200, `{"status":"ok"}`},
		"POST /v1/drives/secret-1/attach": {200, `{"status":"ok"}`},
		"POST /v1/drives/state-1/detach":  {200, `{"status":"ok"}`},
		"DELETE /v1/vms/vm9":              {204, ``},
	})
	ctx := context.Background()
	vm, err := c.CreateVM(ctx, domain.CreateVMRequest{Name: "dev", Tags: []string{"agent"}, Image: "img:v1", Cores: 2, MemoryGiB: 4,
		StoppedTTLSec: 600, Env: map[string]string{"ADJUTANT_AGENT_NAME": "dev"}})
	if err != nil || vm.ID != "vm9" {
		t.Fatalf("create = %+v, %v", vm, err)
	}
	if err := c.AttachDrive(ctx, "state-1", "vm9", false); err != nil {
		t.Fatal(err)
	}
	if err := c.AttachDrive(ctx, "secret-1", "vm9", true); err != nil {
		t.Fatal(err)
	}
	if err := c.DetachDrive(ctx, "state-1", "vm9"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteVM(ctx, "vm9"); err != nil {
		t.Fatal(err)
	}
	// A VM that is gone already counts as deleted.
	if err := c.DeleteVM(ctx, "gone"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`POST /v1/vms {"name":"dev","tags":["agent"],"image":"img:v1","cores":2,"memory_gib":4,"stopped_ttl_sec":600,"env":{"ADJUTANT_AGENT_NAME":"dev"}}`,
		`POST /v1/drives/state-1/attach {"vm_id":"vm9"}`,
		`POST /v1/drives/secret-1/attach {"read_only":true,"vm_id":"vm9"}`,
		`POST /v1/drives/state-1/detach?vm_id=vm9`,
		`DELETE /v1/vms/vm9`,
		`DELETE /v1/vms/gone`,
	}
	if strings.Join(*got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests =\n%s", strings.Join(*got, "\n"))
	}
	if strings.Contains(strings.Join(*got, ""), `"owner"`) {
		t.Error("owner was sent")
	}
}

func TestCreateVMErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "17")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"detail":"cpu cores quota exceeded (9 > 8); env TOKEN=hunter22 rejected"}`)
	}))
	defer srv.Close()
	c, err := New(Config{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CreateVM(context.Background(), domain.CreateVMRequest{Name: "dev", Env: map[string]string{"TOKEN": "hunter22"}})
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 403 || ae.RetryAfter != 17 || !strings.Contains(ae.Detail, "quota exceeded") {
		t.Fatalf("err = %#v", err)
	}
	if strings.Contains(err.Error(), "hunter22") {
		t.Errorf("error leaks an env value: %v", err)
	}
}

func TestForNode(t *testing.T) {
	c, err := New(Config{URL: "https://nexus.example"})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "ftp://node", "https://user:pw@node", "https://"} {
		if _, err := c.ForNode(bad); err == nil {
			t.Errorf("ForNode(%q) accepted", bad)
		}
	}
	n, err := c.ForNode("https://node-2.example:8377/")
	if err != nil || n.base != "https://node-2.example:8377" || n.http != c.http {
		t.Fatalf("node client = %+v, %v", n, err)
	}
}

func TestPatchShares(t *testing.T) {
	ctx := context.Background()
	c, got := serve(t, map[string]reply{"PATCH /v1/vms/vm1/shares": {200, `{"id":"vm1"}`}})
	if err := c.PatchShares(ctx, "vm1", []string{"auth/new"}, []string{"auth/old"}); err != nil {
		t.Fatal(err)
	}
	if (*got)[0] != `PATCH /v1/vms/vm1/shares {"add":["auth/new"],"remove":["auth/old"]}` {
		t.Errorf("request = %s", (*got)[0])
	}
	// The check only asks to detach a share that is not attached.
	if err := c.CheckPatchShares(ctx, "vm1", "auth/new"); err != nil || (*got)[1] != `PATCH /v1/vms/vm1/shares {"remove":["auth/new"]}` {
		t.Errorf("check = %v, %s", err, (*got)[1])
	}
	for status, want := range map[int]struct{ supported, unsupported bool }{
		409: {true, false}, 404: {false, true}, 405: {false, true}, 400: {}, 403: {}, 422: {}, 500: {},
	} {
		c, _ := serve(t, map[string]reply{"PATCH /v1/vms/vm1/shares": {status, `{"detail":"no"}`}})
		err := c.CheckPatchShares(ctx, "vm1", "auth/new")
		if (err == nil) != want.supported || errors.Is(err, domain.ErrSharesUnsupported) != want.unsupported {
			t.Errorf("check with HTTP %d: %v", status, err)
		}
		err = c.PatchShares(ctx, "vm1", []string{"auth/new"}, nil)
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != status || errors.Is(err, domain.ErrSharesUnsupported) != want.unsupported {
			t.Errorf("patch with HTTP %d: %v", status, err)
		}
	}
}

func TestIsHoldRefusal(t *testing.T) {
	for detail, want := range map[string]bool{
		"vm is held":                 true,
		"VM held by hld_1":           true,
		"start refused: hold active": true,
		"on hold":                    true,
		"threshold exceeded":         false,
		"placeholder image":          false,
		"holder mismatch":            false,
		"":                           false,
	} {
		if got := domain.IsHoldRefusal(&APIError{Status: http.StatusConflict, Detail: detail}); got != want {
			t.Errorf("IsHoldRefusal(409 %q) = %v, want %v", detail, got, want)
		}
	}
	for _, tc := range []struct {
		name string
		err  *APIError
		want bool
	}{
		{"409 check held", &APIError{Status: http.StatusConflict, Code: "held", Check: "held", Detail: "start refused"}, true},
		{"409 no check, not held", &APIError{Status: http.StatusConflict, Detail: "vm is already running"}, false},
		{"409 no check, old held text", &APIError{Status: http.StatusConflict, Detail: "vm X is held; release the hold first"}, true},
		{"409 other check", &APIError{Status: http.StatusConflict, Check: "running", Detail: "vm is held"}, false},
		{"400 other check", &APIError{Status: http.StatusBadRequest, Check: "quota", Detail: "on hold"}, false},
		{"500 check held", &APIError{Status: http.StatusInternalServerError, Check: "held"}, false},
	} {
		if got := domain.IsHoldRefusal(tc.err); got != tc.want {
			t.Errorf("%s: IsHoldRefusal = %v, want %v", tc.name, got, tc.want)
		}
	}
	if domain.IsHoldRefusal(&APIError{Status: http.StatusInternalServerError, Detail: "vm is held"}) {
		t.Error("a 500 is not a hold refusal")
	}
	if domain.IsHoldRefusal(errors.New("vm is held")) {
		t.Error("a non-API error is not a hold refusal")
	}
}

func TestStartHeldRefusalDecodesCheck(t *testing.T) {
	ctx := context.Background()
	for body, want := range map[string]bool{
		`{"detail":"start refused","code":"held","check":"held"}`: true,
		`{"detail":"vm is already running","code":"conflict"}`:    false,
		`{"detail":"vm vm1 is held; release the hold first"}`:     true,
	} {
		c, _ := serve(t, map[string]reply{"POST /v1/vms/vm1/start": {http.StatusConflict, body}})
		err := c.Start(ctx, "vm1")
		if got := domain.IsHoldRefusal(err); got != want {
			t.Errorf("start answered %s: domain.IsHoldRefusal(%v) = %v, want %v", body, err, got, want)
		}
	}
	c, _ := serve(t, map[string]reply{"POST /v1/vms/vm1/start": {http.StatusConflict, `{"detail":"x","code":"held","check":"held"}`}})
	var ae *APIError
	if err := c.Start(ctx, "vm1"); !errors.As(err, &ae) || ae.Code != "held" || ae.Check != "held" {
		t.Errorf("start error = %#v", err)
	}
}

// Concurrent calls (the auto switch list reads many VMs at once) reuse their
// connections instead of paying a new handshake for most calls.
func TestNewKeepsIdleConnections(t *testing.T) {
	c, err := New(Config{URL: "https://nexus.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.http.Transport.(*http.Transport).MaxIdleConnsPerHost; got < 32 {
		t.Errorf("MaxIdleConnsPerHost = %d, want >= 32", got)
	}
}

func TestResizeVMSendsBothValues(t *testing.T) {
	c, got := serve(t, map[string]reply{"PUT /v1/vms/vm1/resources": {200, `{"id":"vm1","cores":2,"memory_mib":4096,"memory_gib":4}`}})
	if err := c.ResizeVM(context.Background(), "vm1", 2, 0); err != nil {
		t.Fatal(err)
	}
	if (*got)[0] != `PUT /v1/vms/vm1/resources {"cores":2,"memory_gib":0}` {
		t.Errorf("request = %s", (*got)[0])
	}
	var ae *APIError
	if err := c.ResizeVM(context.Background(), "vm2", 2, 4); !errors.As(err, &ae) || ae.Status != 404 {
		t.Errorf("err = %v", err)
	}
}

// VMs are read as workfort.nexus.v1 Vm with the wire helpers: an int32 may
// be a string and unknown fields are ignored.
func TestGetVMReadsWireVM(t *testing.T) {
	c, _ := serve(t, map[string]reply{"GET /v1/vms/vm1": {200, `{"id":"vm1","state":"stopped","cores":"2","memory_mib":2048,` +
		`"memory_gib":2,"stopped_ttl_sec":"600","tags":["agent"],"hold":{"held":true,"generation":3,"hold_id":"h1","principal":"flow"},` +
		`"health":{"state":"healthy","restarts":"1"},"field_from_a_newer_nexus":[1,2]}`}})
	vm, err := c.GetVM(context.Background(), "vm1")
	if err != nil {
		t.Fatal(err)
	}
	if vm.Cores != 2 || vm.MemoryMiB != 2048 || vm.MemoryGiB != 2 || vm.StoppedTTLSec != 600 || !vm.Held() ||
		vm.Hold.Generation != 3 || vm.Hold.HoldID != "h1" || vm.Health == nil || vm.Health.Restarts != 1 {
		t.Errorf("vm = %+v hold=%+v health=%+v", vm, vm.Hold, vm.Health)
	}
}
