// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/log"
	"github.com/spf13/viper"

	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

func TestWakeBackend(t *testing.T) {
	t.Cleanup(viper.Reset)
	for _, c := range []struct {
		set      string
		local    bool
		want     string
		explicit bool
		err      bool
	}{
		{"", true, wakeBackendFlow, false, false},
		{"", false, wakeBackendNexus, false, false},
		{"nexus", true, wakeBackendNexus, true, false},
		{"flow", false, wakeBackendFlow, true, false},
		{" Flow ", false, wakeBackendFlow, true, false},
		{"docker", true, "", false, true},
	} {
		viper.Reset()
		viper.Set("wake-backend", c.set)
		got, explicit, err := wakeBackend(c.local)
		if got != c.want || explicit != c.explicit || (err != nil) != c.err {
			t.Errorf("wakeBackend(%q, local=%t) = %q, %t, %v", c.set, c.local, got, explicit, err)
		}
	}
}

func TestWakeBackendFromEnv(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	viper.SetEnvPrefix("HIVE")
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	viper.AutomaticEnv()
	t.Setenv("HIVE_WAKE_BACKEND", "nexus")
	if got, _, err := wakeBackend(true); err != nil || got != wakeBackendNexus {
		t.Errorf("HIVE_WAKE_BACKEND=nexus: %q, %v", got, err)
	}
}

func TestNewWake(t *testing.T) {
	t.Cleanup(viper.Reset)
	nexusSvc := replace.New(replace.Config{})
	noFile := filepath.Join(t.TempDir(), "none.json")

	viper.Reset()
	if got, err := newWake(nil, nil, nexusSvc, false, noFile); err != nil || got != nexusSvc {
		t.Errorf("nexus backend = %p, %v; want the replacement service", got, err)
	}
	if got, err := newWake(nil, nil, nil, false, noFile); err != nil || got != nil {
		t.Errorf("nexus backend without --nexus-url = %v, %v; want nil", got, err)
	}

	// --wake-backend flow needs Flow's URL.
	viper.Reset()
	viper.Set("wake-backend", "flow")
	if _, err := newWake(nil, nil, nil, false, noFile); err == nil || !strings.Contains(err.Error(), "flow-runtime-url") {
		t.Errorf("explicit flow backend without URL: %v", err)
	}
	// Local mode alone still starts, and every wake is runtime_unavailable.
	viper.Reset()
	got, err := newWake(nil, nil, nil, true, noFile)
	if err != nil || got == nil {
		t.Fatalf("local mode without URL = %v, %v", got, err)
	}
	if rt, ok := got.Runtime.(replace.FlowRuntime); !ok || rt.Client != nil {
		t.Errorf("local mode without URL runtime = %#v", got.Runtime)
	}
	_, _, err = got.Runtime.Start(context.Background(), &domain.Agent{ID: "a"}, nil)
	var we *replace.WakeError
	if !errors.As(err, &we) || we.Status != replace.WakeRuntimeUnavailable {
		t.Errorf("wake without URL = %v", err)
	}
	viper.Set("flow-runtime-url", "not a url")
	if _, err := newWake(nil, nil, nil, true, noFile); err == nil {
		t.Error("flow backend with a bad URL: no error")
	}
	viper.Set("flow-runtime-url", "https://flow.example:17200")
	viper.Set("flow-runtime-client-cert", "/only/the/cert.pem")
	if _, err := newWake(nil, nil, nil, true, noFile); err == nil {
		t.Error("flow backend with a certificate but no key: no error")
	}
	viper.Set("flow-runtime-client-cert", "")
	got, err = newWake(nil, nil, nexusSvc, true, noFile)
	if err != nil || got == nil || got == nexusSvc {
		t.Fatalf("flow backend = %v, %v; want its own service", got, err)
	}
	if _, ok := got.Runtime.(replace.FlowRuntime); !ok {
		t.Errorf("flow backend runtime = %T", got.Runtime)
	}
}

// Only a configured flow backend lets Hive restart agents without a VM.
func TestNewWake_RestartRoute(t *testing.T) {
	t.Cleanup(viper.Reset)
	noFile := filepath.Join(t.TempDir(), "none.json")
	agent := &domain.Agent{ID: "a"}
	for _, c := range []struct {
		backend, url string
		want         bool
	}{{"flow", "https://flow.example:17200", true}, {"", "", false}, {"nexus", "https://flow.example:17200", false}} {
		viper.Reset()
		viper.Set("wake-backend", c.backend)
		viper.Set("flow-runtime-url", c.url)
		profiles := hiveDaemon.NewProfileService(nil)
		if _, err := newWake(nil, profiles, nil, true, noFile); err != nil {
			t.Fatal(err)
		}
		if got := profiles.HasReplacementRoute(agent); got != c.want {
			t.Errorf("backend %q, url %q: replacement route = %t, want %t", c.backend, c.url, got, c.want)
		}
	}
}

// TestNewWake_SavedPeer covers the file that the seed import saved.
func TestNewWake_SavedPeer(t *testing.T) {
	t.Cleanup(viper.Reset)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	// flow records the Authorization headers it receives.
	flow := func() (string, *[]string) {
		var got []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = append(got, r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`{"status":"started"}`))
		}))
		t.Cleanup(srv.Close)
		return srv.URL, &got
	}
	savedURL, saved := flow()
	flagURL, flagged := flow()
	key := "flk_" + strings.Repeat("0a1b2c3d", 8)
	good := `{"base_url":"` + savedURL + `","key":"` + key + `"}`
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("flag-token"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name, content string
		mode          os.FileMode
		flags         map[string]string
		cluster       bool
		saved, flag   string // Authorization received, "-" for no request
		warn          string
		startErr      bool
	}{
		{name: "saved", content: good, mode: 0o600, saved: "Bearer " + key, flag: "-"},
		{name: "explicit backend", content: good, mode: 0o600, flags: map[string]string{"wake-backend": "flow"}, saved: "Bearer " + key, flag: "-"},
		{name: "flag URL", content: good, mode: 0o600, flags: map[string]string{"flow-runtime-url": flagURL}, saved: "-", flag: ""},
		{name: "flag URL and token", content: good, mode: 0o600, flags: map[string]string{"flow-runtime-url": flagURL, "flow-runtime-token-file": tokenFile}, saved: "-", flag: "Bearer flag-token"},
		{name: "flag token", content: good, mode: 0o600, flags: map[string]string{"flow-runtime-token-file": tokenFile}, saved: "Bearer flag-token", flag: "-"},
		{name: "flag URL with a bad file", content: "garbage", mode: 0o644, flags: map[string]string{"flow-runtime-url": flagURL}, saved: "-", flag: ""},
		{name: "not JSON", content: good + key, mode: 0o600, saved: "-", flag: "-", warn: "not valid JSON"},
		{name: "bad key", content: `{"base_url":"` + savedURL + `","key":"` + key + `0"}`, mode: 0o600, saved: "-", flag: "-", warn: "not a valid flk_ key"},
		{name: "bad URL", content: `{"base_url":"flow","key":"` + key + `"}`, mode: 0o600, saved: "-", flag: "-", warn: "base_url must be"},
		{name: "group access", content: good, mode: 0o640, saved: "-", flag: "-", warn: "must have no access"},
		{name: "others' access", content: good, mode: 0o604, saved: "-", flag: "-", warn: "must have no access"},
		{name: "bad file, explicit backend", content: "x", mode: 0o600, flags: map[string]string{"wake-backend": "flow"}, saved: "-", flag: "-", warn: "not valid JSON"},
		{name: "no local mode", content: good, mode: 0o600, flags: map[string]string{"wake-backend": "flow"}, cluster: true, startErr: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			viper.Reset()
			for k, v := range c.flags {
				viper.Set(k, v)
			}
			logs.Reset()
			*saved, *flagged = nil, nil
			path := filepath.Join(t.TempDir(), "peer.json")
			if err := os.WriteFile(path, []byte(c.content), c.mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, c.mode); err != nil {
				t.Fatal(err)
			}
			svc, err := newWake(nil, nil, nil, !c.cluster, path)
			if (err != nil) != c.startErr {
				t.Fatalf("newWake: %v", err)
			}
			if c.startErr {
				return
			}
			_, _, err = svc.Runtime.Start(context.Background(), &domain.Agent{ID: "a"}, nil)
			if c.saved == "-" && c.flag == "-" {
				var we *replace.WakeError
				if !errors.As(err, &we) || we.Status != replace.WakeRuntimeUnavailable {
					t.Errorf("wake = %v, want runtime_unavailable", err)
				}
			} else if err != nil {
				t.Errorf("wake: %v", err)
			}
			for _, r := range []struct {
				name, want string
				got        []string
			}{{"saved", c.saved, *saved}, {"flag", c.flag, *flagged}} {
				if r.want == "-" && len(r.got) != 0 || r.want != "-" && (len(r.got) != 1 || r.got[0] != r.want) {
					t.Errorf("the %s URL received %d requests, Authorization not as expected", r.name, len(r.got))
				}
			}
			if !strings.Contains(logs.String(), c.warn) || (c.warn != "") != strings.Contains(logs.String(), "unusable") {
				t.Errorf("log = %q, want %q", logs.String(), c.warn)
			}
			if strings.Contains(logs.String(), key[4:]) {
				t.Error("the log contains the key")
			}
		})
	}
}
