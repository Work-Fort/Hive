// SPDX-License-Identifier: Apache-2.0
package domain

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
