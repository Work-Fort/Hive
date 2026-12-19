// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/viper"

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

	viper.Reset()
	if got, err := newWake(nil, nexusSvc, false); err != nil || got != nexusSvc {
		t.Errorf("nexus backend = %p, %v; want the replacement service", got, err)
	}
	if got, err := newWake(nil, nil, false); err != nil || got != nil {
		t.Errorf("nexus backend without --nexus-url = %v, %v; want nil", got, err)
	}

	// --wake-backend flow needs Flow's URL.
	viper.Reset()
	viper.Set("wake-backend", "flow")
	if _, err := newWake(nil, nil, false); err == nil || !strings.Contains(err.Error(), "flow-runtime-url") {
		t.Errorf("explicit flow backend without URL: %v", err)
	}
	// Local mode alone still starts, and every wake is runtime_unavailable.
	viper.Reset()
	got, err := newWake(nil, nil, true)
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
	if _, err := newWake(nil, nil, true); err == nil {
		t.Error("flow backend with a bad URL: no error")
	}
	viper.Set("flow-runtime-url", "https://flow.example:17200")
	viper.Set("flow-runtime-client-cert", "/only/the/cert.pem")
	if _, err := newWake(nil, nil, true); err == nil {
		t.Error("flow backend with a certificate but no key: no error")
	}
	viper.Set("flow-runtime-client-cert", "")
	got, err = newWake(nil, nexusSvc, true)
	if err != nil || got == nil || got == nexusSvc {
		t.Fatalf("flow backend = %v, %v; want its own service", got, err)
	}
	if _, ok := got.Runtime.(replace.FlowRuntime); !ok {
		t.Errorf("flow backend runtime = %T", got.Runtime)
	}
}
