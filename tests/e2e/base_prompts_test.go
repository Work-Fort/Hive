// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"errors"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

func provisioningBasePromptNames(p *client.ProvisioningResponse) []string {
	out := make([]string, len(p.BasePrompts))
	for i, b := range p.BasePrompts {
		out[i] = b.Name
	}
	return out
}

func sameNames(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestBasePrompts_CRUDAndProvisioning(t *testing.T) {
	h := newHarness(t)
	c := h.Client

	// Seeded guardrails are present.
	seeded, err := c.ListBasePrompts(ctx())
	if err != nil {
		t.Fatalf("ListBasePrompts: %v", err)
	}
	var seededNames []string
	for _, b := range seeded {
		seededNames = append(seededNames, b.Name)
	}
	if !sameNames(seededNames, []string{"global-bounded-execution", "team-lead-neon", "shutdown-handoff"}) {
		t.Fatalf("seeded base prompts = %v", seededNames)
	}

	team, err := c.CreateTeam(ctx(), "bp-team")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := c.CreateAgent(ctx(), "agent-bp-neon", "agent-bp-neon", team.ID, "gemini-3-pro", "agy"); err != nil {
		t.Fatalf("CreateAgent neon: %v", err)
	}
	if _, err := c.CreateAgent(ctx(), "agent-bp-opus", "agent-bp-opus", team.ID, "claude-opus-5-5", "claude-cli"); err != nil {
		t.Fatalf("CreateAgent opus: %v", err)
	}

	neon, err := c.GetAgentProvisioning(ctx(), "agent-bp-neon")
	if err != nil {
		t.Fatalf("provisioning neon: %v", err)
	}
	if got := provisioningBasePromptNames(neon); !sameNames(got, []string{"global-bounded-execution", "team-lead-neon"}) {
		t.Fatalf("neon base prompts = %v", got)
	}
	if neon.Agent.Provider != "google" {
		t.Errorf("neon provider = %q, want google", neon.Agent.Provider)
	}

	// Create a model-scoped profile.
	prio := 50
	created, err := c.CreateBasePrompt(ctx(), client.CreateBasePromptRequest{
		Name: "opus-workers", ProviderPattern: "anthropic", ModelPattern: "claude-opus-*",
		Priority: &prio, Content: "Opus worker guardrail",
	})
	if err != nil {
		t.Fatalf("CreateBasePrompt: %v", err)
	}
	if !created.Enabled || created.Priority != 50 {
		t.Fatalf("created = %+v", created)
	}
	if _, err := c.CreateBasePrompt(ctx(), client.CreateBasePromptRequest{Name: "opus-workers", Content: "dup"}); !errors.Is(err, client.ErrConflict) {
		t.Fatalf("duplicate create err = %v, want ErrConflict", err)
	}
	if _, err := c.CreateBasePrompt(ctx(), client.CreateBasePromptRequest{Name: "bad", ModelPattern: "[", Content: "x"}); err == nil {
		t.Fatalf("malformed pattern accepted")
	}

	opus, err := c.GetAgentProvisioning(ctx(), "agent-bp-opus")
	if err != nil {
		t.Fatalf("provisioning opus: %v", err)
	}
	if got := provisioningBasePromptNames(opus); !sameNames(got, []string{"global-bounded-execution", "opus-workers"}) {
		t.Fatalf("opus base prompts = %v", got)
	}

	// Disable via PATCH; it drops out of provisioning.
	off := false
	upd, err := c.UpdateBasePrompt(ctx(), created.ID, client.UpdateBasePromptRequest{Enabled: &off})
	if err != nil {
		t.Fatalf("UpdateBasePrompt: %v", err)
	}
	if upd.Enabled || upd.Content != "Opus worker guardrail" || upd.ModelPattern != "claude-opus-*" {
		t.Fatalf("patched = %+v", upd)
	}
	opus, err = c.GetAgentProvisioning(ctx(), "agent-bp-opus")
	if err != nil {
		t.Fatalf("provisioning opus after disable: %v", err)
	}
	if got := provisioningBasePromptNames(opus); !sameNames(got, []string{"global-bounded-execution"}) {
		t.Fatalf("opus base prompts after disable = %v", got)
	}

	// A write based on an old revision changes nothing.
	old, late := created.Revision, "late"
	var conflict *client.DocumentConflictError
	if _, err := c.UpdateBasePrompt(ctx(), created.ID, client.UpdateBasePromptRequest{Content: &late, BaseRevision: &old}); !errors.As(err, &conflict) ||
		old != 1 || upd.Revision != 2 || conflict.CurrentRevision != 2 || conflict.UpdatedBy == "" || conflict.UpdatedBy != upd.UpdatedBy {
		t.Errorf("update of revision %d = %v, current %+v", old, err, upd)
	}
	if err := c.DeleteBasePrompt(ctx(), created.ID, client.IfDocumentRevision(old)); !errors.As(err, &conflict) {
		t.Errorf("delete of revision %d = %v", old, err)
	}
	if got, err := c.GetBasePrompt(ctx(), created.ID); err != nil || *got != *upd {
		t.Errorf("after refused writes = %+v, %v, want %+v", got, err, upd)
	}

	if err := c.DeleteBasePrompt(ctx(), created.ID); err != nil {
		t.Fatalf("DeleteBasePrompt: %v", err)
	}
	if _, err := c.GetBasePrompt(ctx(), created.ID); !errors.Is(err, client.ErrNotFound) {
		t.Fatalf("GetBasePrompt after delete err = %v, want ErrNotFound", err)
	}
}
