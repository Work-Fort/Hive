// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidWakeSpec is returned for a wake spec that cannot be used.
var ErrInvalidWakeSpec = errors.New("invalid wake spec")

// WakeSpecAgentTag is the Nexus tag every VM that Hive wakes carries. Hive's
// Nexus identity may only create and delete VMs with it.
const WakeSpecAgentTag = "agent"

// DefaultWakeStoppedTTLSec is how long Nexus keeps a woken VM after it stopped,
// unless the spec says otherwise, so that stopped VMs do not hold quota.
const DefaultWakeStoppedTTLSec = 600

// AgentWakeSpec describes how Hive recreates a persistent agent's VM after
// Nexus reaped it. It holds no image: that resolves at wake time from the
// agent's tool set, its verified state or --runtime-images. Env holds only
// non-secret values; secrets come from the drives.
type AgentWakeSpec struct {
	AgentID string
	// NodeURL is the Nexus node that has the agent's drives. Hive talks to it
	// directly, because Nexus does not forward VM changes of scoped callers.
	// Only the Nexus backend needs it; it may be empty in local mode.
	NodeURL string
	NodeID  string
	// VMName is the name of the new VM; empty: the agent's ID.
	VMName               string
	StateDrive           string
	SecretsDrive         string
	SecretsDriveReadOnly bool
	// Drives are further persistent drives (a workspace, a cache), attached
	// after the state and secrets drives in this order.
	Drives             []WakeDrive
	Shares             []string
	NetworkID          string
	Cores              int
	MemoryGiB          int
	RootSize           string
	Tags               []string
	RunsAs             string
	Env                map[string]string
	RestartPolicy      string
	MaxIdleMinutes     int
	MaxDurationMinutes int
	StoppedTTLSec      int
	// AllowRoot asks Nexus to run the VM from a root (USER 0) image; Nexus
	// refuses one without it under vm-root-check=enforce. AllowRootReason is
	// required with it and sent to Nexus.
	AllowRoot       bool
	AllowRootReason string
	UpdatedBy       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// WakeDrive is a further drive of a wake spec. ID is a Nexus drive name or
// ID; the drive is attached writable unless ReadOnly.
type WakeDrive struct {
	ID       string `json:"id"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

// MaxWakeDrives is how many further drives a wake spec may list.
const MaxWakeDrives = 8

// VMSize is a VM's CPU cores and memory; 0 is no limit.
type VMSize struct {
	Cores     int `json:"cores"`
	MemoryGiB int `json:"memory_gib"`
}

// VMResize is a resize of a stopped VM to its wake spec's size before a start.
// Failed is set, with Nexus's reason, when Nexus refused it: the VM then
// started at its old size From.
type VMResize struct {
	From   VMSize `json:"from"`
	To     VMSize `json:"to"`
	Failed string `json:"failed,omitempty"`
}

var (
	envKeyRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	nexusRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)
	rootSizeRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?[A-Za-z]*$`)
)

// reservedWakeEnv are environment variables Hive sets itself.
var reservedWakeEnv = []string{"ADJUTANT_AGENT_NAME"}

// MaxAllowRootReason is the longest allow_root_reason in bytes.
const MaxAllowRootReason = 512

const (
	maxWakeRef     = 128
	maxWakeEnv     = 128
	maxWakeListLen = 32
)

// ValidNodeURL checks the URL of a Nexus node: http(s), a host, and no
// credentials.
func ValidNodeURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: node_url must be an http(s) URL without credentials, query or fragment", ErrInvalidWakeSpec)
	}
	return nil
}

// validShareFolder reports whether v may name a folder of a share: the
// characters of a credential name, and no "..".
func validShareFolder(v string) bool {
	return len(v) <= maxWakeRef && slugRe.MatchString(v) && !strings.Contains(v, "..")
}

// checkName is checkRef for a required value.
func checkName(field, v string) error { return checkRef(field, v, true) }

// ValidateAuthShare checks the name of the share that holds the accounts'
// login folders; empty means that there is none.
func ValidateAuthShare(v string) error {
	if len(v) > maxWakeRef || (v != "" && !nexusRefRe.MatchString(v)) {
		return fmt.Errorf("must be the name of one share, at most %d letters, digits, '.', '_', ':' or '-'", maxWakeRef)
	}
	return nil
}

// AccountShare returns the Nexus share of the login folder ref below the share
// parent. ok is false when there is no parent or ref cannot name a folder, so
// the result is never the bare parent.
func AccountShare(parent, ref string) (share string, ok bool) {
	if parent == "" || !validShareFolder(ref) {
		return "", false
	}
	return parent + "/" + ref, true
}

// ErrAmbiguousShare is returned for an attached share that points at or below
// the share with the accounts' login folders, but is not written as
// <parent> or <parent>/<folder>.
var ErrAmbiguousShare = errors.New("ambiguous login share")

// loginFolderRe is one plain folder name. It allows more than a credential_ref
// does, so that a folder that no account can name is still recognized.
var loginFolderRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)

// LoginShares returns the entries of shares that mount logins: parent itself,
// which holds all of them, and <parent>/<folder>. The result is sorted, without
// duplicates and never nil. Other shares are ignored, unless they lead to
// parent in another spelling or go deeper than one folder: those are an
// ErrAmbiguousShare, next to the entries that are clear.
func LoginShares(parent string, shares []string) ([]string, error) {
	out := []string{}
	if parent == "" {
		return out, nil
	}
	var err error
	for _, share := range shares {
		folder, below := strings.CutPrefix(share, parent+"/")
		switch {
		case share == parent, below && loginFolderRe.MatchString(folder) && !strings.Contains(folder, ".."):
			out = append(out, share)
		case below || leadsTo(parent, share):
			err = errors.Join(err, fmt.Errorf("%w: %q is neither %s nor one folder of it", ErrAmbiguousShare, share, parent))
		}
	}
	slices.Sort(out)
	return slices.Compact(out), err
}

// leadsTo reports whether share, read as a path, is parent or lies below it.
func leadsTo(parent, share string) bool {
	p := path.Clean("/" + strings.ReplaceAll(strings.TrimSpace(share), `\`, "/"))
	return p == "/"+parent || strings.HasPrefix(p, "/"+parent+"/")
}

// checkShare accepts <share> and <share>/<folder>.
func checkShare(field, v string) error {
	share, folder, sub := strings.Cut(v, "/")
	if err := checkRef(field, share, true); err != nil {
		return err
	}
	if sub && !validShareFolder(folder) {
		return fmt.Errorf("%w: %s may name one folder of a share, as <share>/<folder>: at most %d lowercase letters, digits, '.', '_' or '-', without '..'", ErrInvalidWakeSpec, field, maxWakeRef)
	}
	return nil
}

func checkRef(field, v string, required bool) error {
	if v == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ErrInvalidWakeSpec, field)
		}
		return nil
	}
	if len(v) > maxWakeRef || !nexusRefRe.MatchString(v) {
		return fmt.Errorf("%w: %s must be a name or ID of at most %d letters, digits, '.', '_', ':' or '-'", ErrInvalidWakeSpec, field, maxWakeRef)
	}
	return nil
}

// Normalize validates s and fills in defaults. Errors never quote an
// environment value.
func (s *AgentWakeSpec) Normalize() error {
	s.NodeURL = strings.TrimRight(strings.TrimSpace(s.NodeURL), "/")
	// node_url is optional: only the Nexus backend needs it. Flow's local
	// runtime ignores it, and a local fort has no Nexus node.
	if s.NodeURL != "" {
		if err := ValidNodeURL(s.NodeURL); err != nil {
			return err
		}
	}
	for _, f := range []struct {
		name string
		v    *string
	}{
		{"node_id", &s.NodeID}, {"vm_name", &s.VMName}, {"state_drive", &s.StateDrive},
		{"secrets_drive", &s.SecretsDrive}, {"network_id", &s.NetworkID}, {"runs_as", &s.RunsAs},
	} {
		*f.v = strings.TrimSpace(*f.v)
		if err := checkRef(f.name, *f.v, false); err != nil {
			return err
		}
	}
	if s.StateDrive != "" && s.StateDrive == s.SecretsDrive {
		return fmt.Errorf("%w: state_drive and secrets_drive must differ", ErrInvalidWakeSpec)
	}
	if err := s.normalizeDrives(); err != nil {
		return err
	}
	if s.Cores <= 0 {
		return fmt.Errorf("%w: cores must be greater than 0", ErrInvalidWakeSpec)
	}
	if s.MemoryGiB <= 0 {
		return fmt.Errorf("%w: memory_gib must be greater than 0", ErrInvalidWakeSpec)
	}
	s.RootSize = strings.TrimSpace(s.RootSize)
	if s.RootSize != "" && (len(s.RootSize) > 32 || !rootSizeRe.MatchString(s.RootSize)) {
		return fmt.Errorf("%w: root_size must be a size such as 10G or 500M", ErrInvalidWakeSpec)
	}
	shares, err := cleanList("shares", s.Shares, checkShare)
	if err != nil {
		return err
	}
	s.Shares = shares
	tags, err := cleanList("tags", s.Tags, checkName)
	if err != nil {
		return err
	}
	if !slices.Contains(tags, WakeSpecAgentTag) {
		return fmt.Errorf("%w: tags must include %q", ErrInvalidWakeSpec, WakeSpecAgentTag)
	}
	if slices.Contains(tags, "do-not-reap") {
		return fmt.Errorf("%w: tags must not include \"do-not-reap\": a woken VM must not hold quota forever", ErrInvalidWakeSpec)
	}
	s.Tags = tags
	if len(s.Env) > maxWakeEnv {
		return fmt.Errorf("%w: env has more than %d variables", ErrInvalidWakeSpec, maxWakeEnv)
	}
	for k := range s.Env {
		if len(k) > maxWakeRef || !envKeyRe.MatchString(k) {
			return fmt.Errorf("%w: env has an invalid variable name", ErrInvalidWakeSpec)
		}
		for _, r := range reservedWakeEnv {
			if strings.EqualFold(k, r) {
				return fmt.Errorf("%w: env must not set %s: Hive sets it to the agent's ID", ErrInvalidWakeSpec, r)
			}
		}
	}
	switch s.RestartPolicy = strings.TrimSpace(s.RestartPolicy); s.RestartPolicy {
	case "", "none", "on-boot", "always":
	default:
		return fmt.Errorf("%w: restart_policy must be none, on-boot or always", ErrInvalidWakeSpec)
	}
	if s.MaxIdleMinutes < 0 || s.MaxDurationMinutes < 0 || s.StoppedTTLSec < 0 {
		return fmt.Errorf("%w: max_idle_minutes, max_duration_minutes and stopped_ttl_sec must not be negative", ErrInvalidWakeSpec)
	}
	if s.StoppedTTLSec == 0 {
		s.StoppedTTLSec = DefaultWakeStoppedTTLSec
	}
	return s.normalizeAllowRoot()
}

// normalizeAllowRoot checks that allow_root and allow_root_reason come
// together, and that the reason is one short line.
func (s *AgentWakeSpec) normalizeAllowRoot() error {
	s.AllowRootReason = strings.TrimSpace(s.AllowRootReason)
	switch {
	case s.AllowRoot && s.AllowRootReason == "":
		return fmt.Errorf("%w: allow_root needs an allow_root_reason", ErrInvalidWakeSpec)
	case !s.AllowRoot && s.AllowRootReason != "":
		return fmt.Errorf("%w: allow_root_reason is only allowed with allow_root", ErrInvalidWakeSpec)
	case len(s.AllowRootReason) > MaxAllowRootReason:
		return fmt.Errorf("%w: allow_root_reason must be at most %d bytes", ErrInvalidWakeSpec, MaxAllowRootReason)
	case !utf8.ValidString(s.AllowRootReason) || strings.ContainsFunc(s.AllowRootReason, unicode.IsControl):
		return fmt.Errorf("%w: allow_root_reason must be one line of text without control characters", ErrInvalidWakeSpec)
	}
	return nil
}

// normalizeDrives checks the further drives: valid refs, no duplicates, not
// the state or secrets drive, at most MaxWakeDrives.
func (s *AgentWakeSpec) normalizeDrives() error {
	if len(s.Drives) > MaxWakeDrives {
		return fmt.Errorf("%w: drives has more than %d entries", ErrInvalidWakeSpec, MaxWakeDrives)
	}
	out := make([]WakeDrive, 0, len(s.Drives))
	seen := map[string]bool{}
	for _, d := range s.Drives {
		d.ID = strings.TrimSpace(d.ID)
		if err := checkRef("drives[].id", d.ID, true); err != nil {
			return err
		}
		if seen[d.ID] {
			return fmt.Errorf("%w: drive %s is listed twice", ErrInvalidWakeSpec, d.ID)
		}
		if d.ID == s.StateDrive || d.ID == s.SecretsDrive {
			return fmt.Errorf("%w: drive %s is already the state or secrets drive", ErrInvalidWakeSpec, d.ID)
		}
		seen[d.ID] = true
		out = append(out, d)
	}
	s.Drives = out
	return nil
}

// cleanList trims, drops empty and duplicate entries, and checks each.
func cleanList(field string, in []string, check func(field, v string) error) ([]string, error) {
	out := []string{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || slices.Contains(out, v) {
			continue
		}
		if err := check(field, v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	if len(out) > maxWakeListLen {
		return nil, fmt.Errorf("%w: %s has more than %d entries", ErrInvalidWakeSpec, field, maxWakeListLen)
	}
	return out, nil
}

// Name returns the name of the VM to create for agentID.
func (s *AgentWakeSpec) Name(agentID string) string {
	if s.VMName != "" {
		return s.VMName
	}
	return agentID
}
