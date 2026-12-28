// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"time"
)

const (
	// ShutdownHandoffPromptID is the base_prompts row holding the prompt a
	// runtime gives its agent right before a restart. It is delivered as
	// ProvisioningResponse.ShutdownHandoffPrompt, never as a boot base prompt.
	ShutdownHandoffPromptID = "bp_shutdown_handoff"

	// MaxHandoffBytes is the maximum size of a handoff's content.
	MaxHandoffBytes = 32768
)

// AgentHandoff is the single-slot note an agent leaves for its next session.
// Reading it never clears it.
type AgentHandoff struct {
	AgentID   string
	Content   string
	UpdatedAt time.Time
	// NoteVersion is unique to the write that saved the note. Empty: the note
	// was written without a valid proof, and no session gets it.
	NoteVersion string
}

// HandoffWrite is a handoff to save.
type HandoffWrite struct {
	AgentID string
	Content string
	// ContextRef is the writer proof of the session that writes: SECRET, never
	// log or return it. Empty for a client from before the proof.
	ContextRef string
}

var (
	// ErrHandoffProofStale is returned when a handoff's writer proof is unknown
	// or from before the agent lost some of its access. It is final: the text
	// must not be sent again with a newer proof.
	ErrHandoffProofStale = errors.New("the handoff's context_ref is not valid anymore; discard the handoff")

	// ErrHandoffProofRequired is returned when a handoff is refused because it
	// has no writer proof.
	ErrHandoffProofRequired = errors.New("the handoff needs a context_ref")

	// ErrHandoffVersionMismatch is returned when the handoff to delete is not
	// the one the caller read, or the caller didn't say which one it read.
	ErrHandoffVersionMismatch = errors.New("the handoff is not the version in If-Match")
)

// ProvisioningHandoff is a pending handoff as surfaced in a provisioning
// response.
type ProvisioningHandoff struct {
	AgentID     string    `json:"agent_id"`
	Content     string    `json:"content"`
	UpdatedAt   time.Time `json:"updated_at"`
	NoteVersion string    `json:"note_version"`
}
