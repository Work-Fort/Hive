// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
)

// The types in this file are what Hive says to and reads from Nexus about an
// agent's VM. They have only the fields that Hive uses; internal/infra/nexus
// translates them to and from the wire types.

const (
	// VMStateRunning is the state of a VM whose main process runs. A draining
	// VM is still running.
	VMStateRunning = "running"
	// VMStateStopped is the state of a VM that was stopped and is not
	// stopping.
	VMStateStopped = "stopped"
)

// ErrVMNotFound is returned when Nexus has no VM with the registered ID.
var ErrVMNotFound = errors.New("nexus has no VM with this ID")

// ErrSharesUnsupported is returned by a Nexus that cannot change the shares of
// an existing VM.
var ErrSharesUnsupported = errors.New("this Nexus cannot change the shares of a VM; it needs v0.57.0 or later, with PATCH /v1/vms/{id}/shares")

// VM is the part of a Nexus VM that Hive reads. Env may hold secrets.
type VM struct {
	ID       string
	NodeID   string
	Name     string
	State    string
	Draining bool
	// ExitReason says why the VM last stopped: exited, crashed or stopped.
	ExitReason string
	Image      string
	Env        map[string]string
	Tags       []string
	// Shares are the names of the attached host shares, <share> or
	// <share>/<folder>.
	Shares []string
	// StoppedTTLSec is how long Nexus keeps the stopped VM; 0 is forever.
	StoppedTTLSec int
	// Cores is the VM's CPU core limit; 0 is no limit.
	Cores int
	// MemoryMiB is the VM's memory limit in MiB; 0 is no limit, or a Nexus
	// that only reports MemoryGiB.
	MemoryMiB int
	// MemoryGiB is the memory limit in GiB, rounded up from MemoryMiB.
	MemoryGiB int
	// Health is Nexus' restart supervision of the VM; nil for Nexus releases
	// that do not report it.
	Health *VMHealth
	// RestartGaveUp is set when Nexus stopped restarting the VM.
	RestartGaveUp bool
	// Hold is the VM's Nexus hold; nil when the VM was never held or Nexus
	// does not report holds.
	Hold *VMHold
}

// VMHold is a Nexus VM hold. While held, Nexus starts nothing on the VM until
// an explicit release; Hive never overrides it.
type VMHold struct {
	Held       bool
	Generation uint32
	// HoldID is the caller's opaque ID; Flow passes its own hold ID.
	HoldID string
	Reason string
}

// VMHealth is how Nexus' restart supervision sees a VM.
type VMHealth struct {
	State    string
	Restarts int
	// GaveUp is set when Nexus stopped restarting the VM after it kept failing.
	GaveUp      bool
	LastFailure string
}

// Held reports whether Nexus holds the VM.
func (vm *VM) Held() bool { return vm.Hold != nil && vm.Hold.Held }

// Asleep reports whether the VM was stopped on purpose and is down for good:
// not running, not draining, and not one that Nexus may restart.
func (vm *VM) Asleep() bool {
	return vm.State == VMStateStopped && !vm.Draining && !vm.StoppedItself()
}

// DeletedWhenStopped reports whether Nexus would delete the VM some time after
// it stopped.
func (vm *VM) DeletedWhenStopped() bool {
	return vm.StoppedTTLSec > 0 && !slices.Contains(vm.Tags, "do-not-reap")
}

// StoppedItself reports whether the VM is down without having been told to
// stop. Nexus may then be about to restart it; a stop prevents that.
func (vm *VM) StoppedItself() bool {
	return vm.State != VMStateRunning && (vm.ExitReason == "exited" || vm.ExitReason == "crashed")
}

// DrainStatus is an agent's drain state and boot result, as its Adjutant
// reports them.
type DrainStatus struct {
	State string
	// ProfileRevision, Ready and Healthy are nil for Adjutant releases that
	// cannot report them.
	ProfileRevision *uint32
	Ready           *bool
	// Error says why the agent could not start with its profile.
	Error   string
	Healthy *bool
	// UnhealthyReason says why the agent is not healthy: start_failed,
	// sign_in, provider_limit, prompt_failed or starting.
	UnhealthyReason string
	UnhealthyDetail string
	// AuthRefs are the credential directories mounted under
	// ADJUTANT_AUTH_SHARE_DIR (default /run/workfort-auth) and SecretRefs the
	// secret files under ADJUTANT_SECRETS_DIR (default /run/secrets). An
	// empty or nil list means that none is mounted.
	AuthRefs   []string
	SecretRefs []string
}

// SetImageOptions are the optional parts of changing a VM's image.
type SetImageOptions struct {
	// AllowRoot lets the VM run from a root (USER 0) image, which Nexus
	// refuses without it under vm-root-check=enforce; AllowRootReason must
	// be set with it. When false, neither is sent and Nexus keeps the VM's
	// setting.
	AllowRoot       bool
	AllowRootReason string
}

// CreateVMRequest is the VM Hive creates to wake an agent. It names no owner,
// so Nexus makes Hive's identity the owner, which its vm_scope needs. Env may
// hold values that must not appear in errors.
type CreateVMRequest struct {
	Name           string
	Tags           []string
	Image          string
	NetworkID      string
	RootSize       string
	Cores          int
	MemoryGiB      int
	IdleTimeoutSec int
	MaxDurationSec int
	StoppedTTLSec  int
	RunsAs         string
	RestartPolicy  string
	Env            map[string]string
	Shares         []string
	// AllowRoot lets the VM run from a root (USER 0) image; AllowRootReason
	// must be set with it.
	AllowRoot       bool
	AllowRootReason string
}

// checkHeld is the check Nexus (v0.75.0 and later) sets on a 409 when it
// refuses to start or resume a held VM.
const checkHeld = "held"

var holdWord = regexp.MustCompile(`(?i)\b(held|hold)\b`)

// IsHoldRefusal reports whether Nexus refused a call because the VM is held:
// a 409 with check "held". Nexus releases before v0.75.0 set no check; for
// them it falls back to a 4xx whose detail has "held" or "hold" as a whole
// word.
func IsHoldRefusal(err error) bool {
	a, ok := AsRemoteAnswer(err)
	if !ok {
		return false
	}
	if a.Check != "" {
		return a.Status == http.StatusConflict && a.Check == checkHeld
	}
	return a.Status >= 400 && a.Status <= 499 && holdWord.MatchString(a.Detail)
}
