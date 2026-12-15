// SPDX-License-Identifier: Apache-2.0
package domain

import "time"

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
}

// ProvisioningHandoff is a pending handoff as surfaced in a provisioning
// response.
type ProvisioningHandoff struct {
	Content   string    `json:"content"`
	UpdatedAt time.Time `json:"updated_at"`
}
