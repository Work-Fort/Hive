// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"fmt"
	"strings"
)

// Outcomes of a hold check that kept Hive from changing an agent. Flow owns
// holds; Hive only looks them up (see replace.Holds).
const (
	// HoldCheckHeld is an open Flow hold of the agent.
	HoldCheckHeld = "held"
	// HoldCheckUnavailable is a Flow hold lookup that failed: Hive could not
	// tell whether the agent is held, so it left it alone.
	HoldCheckUnavailable = "unavailable"
	// HoldCheckNexusHeld is a direct Nexus hold of the agent's VM.
	HoldCheckNexusHeld = "nexus_held"
	// HoldCheckPaused is a pause of the agent, its team or the Fort, which Hive
	// itself keeps (see AgentPause).
	HoldCheckPaused = "paused"
)

// HoldSkip is an agent that a change fanning out to many agents left alone
// because of a hold, or because the hold lookup failed.
type HoldSkip struct {
	AgentID   string
	AgentName string
	// Check is one of the HoldCheck* outcomes.
	Check string
	// HoldID is the hold's ID, when one is known.
	HoldID string
	// Detail is a human-readable account, without secrets.
	Detail string
}

// Held reports whether a hold is known to be open, as opposed to a lookup
// that failed.
func (s HoldSkip) Held() bool { return s.Check != HoldCheckUnavailable }

// Label is how results name the skip: "held" or "lookup unavailable".
func (s HoldSkip) Label() string { return HoldLabel(s.Check) }

// HoldLabel names a HoldCheck* outcome in results: "held" or "lookup
// unavailable"; "" for no hold check.
func HoldLabel(check string) string {
	switch check {
	case "":
		return ""
	case HoldCheckUnavailable:
		return "lookup unavailable"
	}
	return "held"
}

// HoldState is the outcome of a Flow hold lookup.
type HoldState string

const (
	// HoldClear means Flow answered explicitly that the target has no open
	// hold ("active": false). It is the only outcome that lets Hive act.
	HoldClear HoldState = "clear"
	// HoldHeld means Flow has an open hold on the target.
	HoldHeld HoldState = "held"
	// HoldUnavailable means Hive could not learn whether the target is held:
	// a transport error, a timeout, any non-2xx answer (also 401, 403 and
	// 404) or a body that is not an ActiveHoldResponse.
	HoldUnavailable HoldState = "unavailable"
)

// maxHoldReason caps the reason of a hold in Describe, in characters.
const maxHoldReason = 200

// Hold is the part of an open Flow hold that Hive reports.
type Hold struct {
	ID         string
	Generation uint32
	// State is Flow's own state of the hold, such as "holding".
	State  string
	Reason string
}

// HoldResult is the outcome of one lookup.
type HoldResult struct {
	State HoldState
	// Hold is the open hold when State is HoldHeld.
	Hold *Hold
	// Err says why State is HoldUnavailable. It never names Flow's host.
	Err error
	// HTTPStatus is Flow's HTTP status code, or 0 when Flow did not answer.
	HTTPStatus int
}

// HoldID returns the open hold's ID, or "".
func (r HoldResult) HoldID() string {
	if r.Hold == nil {
		return ""
	}
	return r.Hold.ID
}

// Describe is a short human-readable account of the result.
func (r HoldResult) Describe() string {
	switch r.State {
	case HoldClear:
		return "no Flow hold"
	case HoldHeld:
		var h Hold
		if r.Hold != nil {
			h = *r.Hold
		}
		msg := fmt.Sprintf("held by Flow hold %s (generation %d, state %s", h.ID, h.Generation, h.State)
		reason := strings.TrimSpace(h.Reason)
		if c := []rune(reason); len(c) > maxHoldReason {
			reason = string(c[:maxHoldReason]) + "…"
		}
		if reason != "" {
			msg += ", reason: " + reason
		}
		return msg + ")"
	default:
		if r.Err == nil {
			return "the Flow hold lookup is unavailable"
		}
		return "the Flow hold lookup is unavailable: " + r.Err.Error()
	}
}
