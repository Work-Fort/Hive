// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/Work-Fort/Hive/internal/domain"
)

// agentMemoryOff returns why memory is off for agent: its primary team or one
// of its projects (its own and the one of its current assignment) has the
// memory switch disabled. It returns "" when memory is on.
func agentMemoryOff(ctx context.Context, store domain.Store, agent *domain.Agent) (string, error) {
	if agent == nil {
		return "", nil
	}
	if agent.TeamID != "" {
		team, err := store.GetTeam(ctx, agent.TeamID)
		switch {
		case err == nil:
			if team.Memory.Disabled() {
				return fmt.Sprintf("team %s (%s) has memory disabled", team.Slug, team.ID), nil
			}
		case !errors.Is(err, domain.ErrNotFound):
			return "", fmt.Errorf("get team %s: %w", agent.TeamID, err)
		}
	}
	seen := map[string]bool{}
	for _, name := range []string{agent.Project, agent.CurrentProject} {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		p, err := store.LookupProjectByName(ctx, name)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("lookup project %q: %w", name, err)
		}
		if p.Memory.Disabled() {
			return fmt.Sprintf("project %s (%s) has memory disabled", p.Name, p.ID), nil
		}
	}
	return "", nil
}

// memorySwitchStore refuses memory writes (create, update, restore, delete,
// and changes of attachments)
// with domain.ErrMemoryDisabled when the memory switch is off for the calling
// agent, or for the team, project or agent the memory belongs to. Every REST
// and MCP route writes through it, so no write path can skip the switch.
// Role documents are instructions, not memory, and pass untouched.
type memorySwitchStore struct {
	domain.Store
}

// guardMemoryWrites wraps store in memorySwitchStore once.
func guardMemoryWrites(store domain.Store) domain.Store {
	if store == nil {
		return nil
	}
	if _, ok := store.(memorySwitchStore); ok {
		return store
	}
	return memorySwitchStore{Store: store}
}

func memoryRefused(reason string) error {
	return fmt.Errorf("%w: %s; memory writes are refused (team:manage on that team can turn memory back on)",
		domain.ErrMemoryDisabled, reason)
}

// checkSwitch returns domain.ErrMemoryDisabled when memory is off for the
// caller or for the owner of doc.
func (s memorySwitchStore) checkSwitch(ctx context.Context, doc *domain.Document) error {
	if doc == nil || !domain.IsMemoryKind(doc.Kind) {
		return nil
	}
	if caller := callerAgent(ctx, s.Store); caller != nil {
		reason, err := agentMemoryOff(ctx, s.Store, caller)
		if err != nil {
			return err
		}
		if reason != "" {
			return memoryRefused(fmt.Sprintf("agent %s: %s", caller.ID, reason))
		}
	}
	switch doc.Kind {
	case domain.DocumentKindMemory:
		agent, err := s.Store.GetAgent(ctx, doc.AgentID)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		reason, err := agentMemoryOff(ctx, s.Store, agent)
		if err != nil {
			return err
		}
		if reason != "" {
			return memoryRefused(fmt.Sprintf("agent %s: %s", agent.ID, reason))
		}
	case domain.DocumentKindTeamMemory:
		return s.checkTeam(ctx, doc.TeamID)
	case domain.DocumentKindProjectMemory:
		p, err := s.Store.GetProject(ctx, doc.ProjectID)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if p.Memory.Disabled() {
			return memoryRefused(fmt.Sprintf("project %s (%s) has memory disabled", p.Name, p.ID))
		}
		return s.checkTeam(ctx, p.TeamID)
	}
	return nil
}

func (s memorySwitchStore) checkTeam(ctx context.Context, teamID string) error {
	if teamID == "" {
		return nil
	}
	team, err := s.Store.GetTeam(ctx, teamID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if team.Memory.Disabled() {
		return memoryRefused(fmt.Sprintf("team %s (%s) has memory disabled", team.Slug, team.ID))
	}
	return nil
}

// checkID is checkSwitch for the stored document id. An unknown document is
// left to the store, which reports it.
func (s memorySwitchStore) checkID(ctx context.Context, id string) error {
	doc, err := s.Store.GetDocument(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.checkSwitch(ctx, doc)
}

func (s memorySwitchStore) CreateDocument(ctx context.Context, d *domain.Document, actor domain.Actor) error {
	if err := s.checkSwitch(ctx, d); err != nil {
		return err
	}
	return s.Store.CreateDocument(ctx, d, actor)
}

func (s memorySwitchStore) UpdateDocument(ctx context.Context, id string, u domain.DocumentUpdate, actor domain.Actor) (*domain.Document, error) {
	if err := s.checkID(ctx, id); err != nil {
		return nil, err
	}
	return s.Store.UpdateDocument(ctx, id, u, actor)
}

func (s memorySwitchStore) UpdateTeamMemory(ctx context.Context, teamID, id string, u domain.DocumentUpdate, actor domain.Actor) (*domain.Document, error) {
	if err := s.checkID(ctx, id); err != nil {
		return nil, err
	}
	return s.Store.UpdateTeamMemory(ctx, teamID, id, u, actor)
}

func (s memorySwitchStore) UpdateSharedMemory(ctx context.Context, kind domain.DocumentKind, id string, u domain.DocumentUpdate, actor domain.Actor) (*domain.Document, error) {
	if err := s.checkID(ctx, id); err != nil {
		return nil, err
	}
	return s.Store.UpdateSharedMemory(ctx, kind, id, u, actor)
}

func (s memorySwitchStore) DeleteDocument(ctx context.Context, id string, base *int, actor domain.Actor) error {
	if err := s.checkID(ctx, id); err != nil {
		return err
	}
	return s.Store.DeleteDocument(ctx, id, base, actor)
}

func (s memorySwitchStore) RestoreDocumentRevision(ctx context.Context, documentID string, number int, base *int, actor domain.Actor) (*domain.Document, error) {
	if err := s.checkID(ctx, documentID); err != nil {
		return nil, err
	}
	return s.Store.RestoreDocumentRevision(ctx, documentID, number, base, actor)
}

func (s memorySwitchStore) CreateDocumentAttachment(ctx context.Context, a *domain.DocumentAttachmentData) error {
	if err := s.checkID(ctx, a.DocumentID); err != nil {
		return err
	}
	return s.Store.CreateDocumentAttachment(ctx, a)
}

func (s memorySwitchStore) CreateAttachmentUpload(ctx context.Context, u *domain.AttachmentUpload) error {
	if err := s.checkID(ctx, u.DocumentID); err != nil {
		return err
	}
	return s.Store.CreateAttachmentUpload(ctx, u)
}

func (s memorySwitchStore) CommitAttachmentUpload(ctx context.Context, id string, a *domain.DocumentAttachment) error {
	if err := s.checkID(ctx, a.DocumentID); err != nil {
		return err
	}
	return s.Store.CommitAttachmentUpload(ctx, id, a)
}

func (s memorySwitchStore) DeleteDocumentAttachment(ctx context.Context, documentID, id string) error {
	if err := s.checkID(ctx, documentID); err != nil {
		return err
	}
	return s.Store.DeleteDocumentAttachment(ctx, documentID, id)
}
