// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func validWakeSpec() *AgentWakeSpec {
	return &AgentWakeSpec{AgentID: "dev", NodeURL: "https://node-1:8377/", Cores: 2, MemoryGiB: 4, Tags: []string{"agent", " agent", ""},
		Env: map[string]string{"LOG_LEVEL": "secret-ish-value"}}
}

func TestAgentWakeSpecNormalize(t *testing.T) {
	s := validWakeSpec()
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if s.NodeURL != "https://node-1:8377" || s.StoppedTTLSec != DefaultWakeStoppedTTLSec || !slices.Equal(s.Tags, []string{"agent"}) {
		t.Errorf("spec = %+v", s)
	}
	if s.Name("dev") != "dev" {
		t.Errorf("name = %q", s.Name("dev"))
	}

	// node_url is optional: only the Nexus backend needs it.
	local := validWakeSpec()
	local.NodeURL = "  "
	if err := local.Normalize(); err != nil || local.NodeURL != "" {
		t.Errorf("spec without node_url: %v, %q", err, local.NodeURL)
	}

	for name, change := range map[string]func(*AgentWakeSpec){
		"bad scheme":     func(s *AgentWakeSpec) { s.NodeURL = "ftp://node" },
		"credentials":    func(s *AgentWakeSpec) { s.NodeURL = "https://u:p@node" },
		"no cores":       func(s *AgentWakeSpec) { s.Cores = 0 },
		"no memory":      func(s *AgentWakeSpec) { s.MemoryGiB = -1 },
		"no agent tag":   func(s *AgentWakeSpec) { s.Tags = []string{"dev"} },
		"do-not-reap":    func(s *AgentWakeSpec) { s.Tags = []string{"agent", "do-not-reap"} },
		"bad env key":    func(s *AgentWakeSpec) { s.Env = map[string]string{"A=B": "secret-ish-value"} },
		"reserved env":   func(s *AgentWakeSpec) { s.Env = map[string]string{"adjutant_agent_name": "secret-ish-value"} },
		"bad restart":    func(s *AgentWakeSpec) { s.RestartPolicy = "sometimes" },
		"negative ttl":   func(s *AgentWakeSpec) { s.StoppedTTLSec = -1 },
		"same drives":    func(s *AgentWakeSpec) { s.StateDrive, s.SecretsDrive = "d", "d" },
		"bad drive":      func(s *AgentWakeSpec) { s.StateDrive = "../x" },
		"bad root size":  func(s *AgentWakeSpec) { s.RootSize = "big" },
		"bad share":      func(s *AgentWakeSpec) { s.Shares = []string{"a b"} },
		"share parent":   func(s *AgentWakeSpec) { s.Shares = []string{"/work"} },
		"share no name":  func(s *AgentWakeSpec) { s.Shares = []string{"auth/"} },
		"share dots":     func(s *AgentWakeSpec) { s.Shares = []string{"auth/.."} },
		"share traverse": func(s *AgentWakeSpec) { s.Shares = []string{"auth/a..b"} },
		"share two deep": func(s *AgentWakeSpec) { s.Shares = []string{"auth/a/b"} },
		"share case":     func(s *AgentWakeSpec) { s.Shares = []string{"auth/Work"} },
		"share long":     func(s *AgentWakeSpec) { s.Shares = []string{"auth/" + strings.Repeat("a", 129)} },
		"tag with slash": func(s *AgentWakeSpec) { s.Tags = []string{"agent", "a/b"} },
		"negative idle":  func(s *AgentWakeSpec) { s.MaxIdleMinutes = -5 },
		"drive twice":    func(s *AgentWakeSpec) { s.Drives = []WakeDrive{{ID: "ws"}, {ID: " ws", ReadOnly: true}} },
		"drive is state": func(s *AgentWakeSpec) { s.StateDrive, s.Drives = "st", []WakeDrive{{ID: "st"}} },
		"drive secrets":  func(s *AgentWakeSpec) { s.SecretsDrive, s.Drives = "sec", []WakeDrive{{ID: "sec"}} },
		"bad drive ref":  func(s *AgentWakeSpec) { s.Drives = []WakeDrive{{ID: "a/b"}} },
		"empty drive":    func(s *AgentWakeSpec) { s.Drives = []WakeDrive{{ID: " "}} },
		"too many drives": func(s *AgentWakeSpec) {
			for i := range MaxWakeDrives + 1 {
				s.Drives = append(s.Drives, WakeDrive{ID: "d" + strings.Repeat("x", i)})
			}
		},
	} {
		s := validWakeSpec()
		change(s)
		err := s.Normalize()
		if !errors.Is(err, ErrInvalidWakeSpec) {
			t.Errorf("%s: err = %v", name, err)
		} else if strings.Contains(err.Error(), "secret-ish-value") {
			t.Errorf("%s: error echoes an env value: %v", name, err)
		}
	}
}

func TestWakeSpecShareFolders(t *testing.T) {
	s := validWakeSpec()
	long := "auth/" + strings.Repeat("a", 128)
	s.Shares = []string{"models", " workfort-auth/claude-work ", "workfort-auth/claude-work", long}
	if err := s.Normalize(); err != nil || !slices.Equal(s.Shares, []string{"models", "workfort-auth/claude-work", long}) {
		t.Errorf("shares = %v, %v", s.Shares, err)
	}
}

func TestWakeSpecDrives(t *testing.T) {
	s := validWakeSpec()
	s.StateDrive, s.SecretsDrive = "dev-state", "dev-secrets"
	for i := range MaxWakeDrives {
		s.Drives = append(s.Drives, WakeDrive{ID: " d" + strings.Repeat("x", i) + " ", ReadOnly: i%2 == 1})
	}
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if len(s.Drives) != MaxWakeDrives || s.Drives[0] != (WakeDrive{ID: "d"}) || s.Drives[1] != (WakeDrive{ID: "dx", ReadOnly: true}) {
		t.Errorf("drives = %+v", s.Drives)
	}
}

func TestLoginShares(t *testing.T) {
	other := []string{"models", "auth-work", "auth2/work", "work/auth", "", "Auth/x"}
	got, err := LoginShares("auth", append([]string{"auth/work", "auth/B_1.x", "auth", "auth/work"}, other...))
	if want := []string{"auth", "auth/B_1.x", "auth/work"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("shares = %v, %v, want %v", got, err, want)
	}
	for _, shares := range [][]string{nil, other} {
		if got, err := LoginShares("auth", shares); err != nil || got == nil || len(got) != 0 {
			t.Errorf("%v: shares = %#v, %v", shares, got, err)
		}
	}
	if got, err := LoginShares("", []string{"/work", ""}); err != nil || got == nil || len(got) != 0 {
		t.Errorf("without a parent: %#v, %v", got, err)
	}
	for _, share := range []string{
		"auth/", "auth/a/b", "auth/a/", "auth//a", "auth/.", "auth/..", "auth/../models", "auth/a..b", "auth/.hidden",
		"auth/a b", "auth/a:ro", `auth\a`, `auth/a\b`, "/auth", "/auth/a", "./auth/a", "x/../auth/a", " auth", "auth/a ", "auth\n",
	} {
		got, err := LoginShares("auth", []string{"auth/ok", share})
		if !errors.Is(err, ErrAmbiguousShare) || !slices.Equal(got, []string{"auth/ok"}) {
			t.Errorf("%q: shares = %v, err = %v", share, got, err)
		}
	}
}

func TestAccountShare(t *testing.T) {
	if got, ok := AccountShare("auth", "work"); !ok || got != "auth/work" {
		t.Errorf("share = %q, %t", got, ok)
	}
	// Never the bare parent, and nothing without one.
	for _, c := range [][2]string{{"", "work"}, {"auth", ""}, {"auth", ".."}, {"auth", "a..b"}, {"auth", "a/b"}, {"auth", "."}} {
		if got, ok := AccountShare(c[0], c[1]); ok || got != "" {
			t.Errorf("%v: share = %q", c, got)
		}
	}
	for v, ok := range map[string]bool{"": true, "workfort-auth": true, "a/b": false, "a b": false, "..": false} {
		if (ValidateAuthShare(v) == nil) != ok {
			t.Errorf("auth share %q: want ok=%t", v, ok)
		}
	}
}

func TestWakeSpecAllowRoot(t *testing.T) {
	s := validWakeSpec()
	s.AllowRoot, s.AllowRootReason = true, "  adjutant starts as root, drops to the agent user  "
	if err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	if s.AllowRootReason != "adjutant starts as root, drops to the agent user" {
		t.Errorf("reason = %q", s.AllowRootReason)
	}
	for name, change := range map[string]func(*AgentWakeSpec){
		"allow_root without reason": func(s *AgentWakeSpec) { s.AllowRoot, s.AllowRootReason = true, "   " },
		"reason without allow_root": func(s *AgentWakeSpec) { s.AllowRootReason = "why" },
		"reason too long": func(s *AgentWakeSpec) {
			s.AllowRoot, s.AllowRootReason = true, strings.Repeat("x", MaxAllowRootReason+1)
		},
		"reason with newline":      func(s *AgentWakeSpec) { s.AllowRoot, s.AllowRootReason = true, "one\ntwo" },
		"reason with control char": func(s *AgentWakeSpec) { s.AllowRoot, s.AllowRootReason = true, "bell\a" },
		"reason with invalid utf8": func(s *AgentWakeSpec) { s.AllowRoot, s.AllowRootReason = true, "bad\xff" },
	} {
		s := validWakeSpec()
		change(s)
		if err := s.Normalize(); !errors.Is(err, ErrInvalidWakeSpec) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	ok := validWakeSpec()
	ok.AllowRoot, ok.AllowRootReason = true, strings.Repeat("x", MaxAllowRootReason)
	if err := ok.Normalize(); err != nil {
		t.Errorf("reason of max length: %v", err)
	}
}
