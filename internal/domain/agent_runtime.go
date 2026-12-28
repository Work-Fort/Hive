// SPDX-License-Identifier: Apache-2.0
package domain

// The types in this file are what Hive says to and reads from Flow's local
// agent runtime; internal/infra/flowruntime translates them to and from the
// wire format.

// Statuses the runtime answers a start with.
const (
	RuntimeStarted          = "started"
	RuntimeAlreadyRunning   = "already_running"
	RuntimeCapacityExceeded = "capacity_exceeded"
	RuntimeNotWakeable      = "not_wakeable"
)

// RuntimeStartRequest asks the runtime to run an agent.
type RuntimeStartRequest struct {
	AgentID string
	// WakeSpec is nil when the agent has none.
	WakeSpec *AgentWakeSpec
}

// RuntimeStopRequest asks the runtime to stop an agent.
type RuntimeStopRequest struct {
	AgentID string
}

// RuntimeAnswer is the runtime's answer to a start or stop, whatever its HTTP
// status.
type RuntimeAnswer struct {
	// HTTPStatus is the HTTP status code of the answer.
	HTTPStatus int
	// Status is the runtime's own status, such as RuntimeStarted; empty when
	// it gave none.
	Status string
	// RetryAfterSeconds is when to try again; 0 when the runtime did not say.
	RetryAfterSeconds int
	// Detail is the runtime's error or detail message, clipped.
	Detail string
	// WasRunning is set by a stop only: whether the agent ran when the stop
	// was requested. Nil when Flow did not say (an older Flow).
	WasRunning *bool
}

// OK reports whether the runtime answered 2xx.
func (a *RuntimeAnswer) OK() bool { return a.HTTPStatus >= 200 && a.HTTPStatus <= 299 }
