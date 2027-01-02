// SPDX-License-Identifier: Apache-2.0

// Package builtinroles holds the roles that ship inside the Hive binary,
// such as "onboarding", the role of the fort's first-run onboarding agent.
//
// Each built-in role is a versioned instruction bundle, analogous to Flow's
// built-in templates. Ensure runs on every start, in local mode and on
// cluster forts alike: it creates missing built-in roles and updates stored
// ones in place when the embedded version is newer, so upgrading the fort
// also upgrades the prompts. Built-in roles are read-only through the API;
// operators customise them by creating a child role or adding memory.
package builtinroles

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"fmt"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

//go:embed bundles/*.md
var bundles embed.FS

// Document is one document of a built-in role. Title identifies it across
// versions.
type Document struct {
	Title   string
	Content string
}

// Role is a built-in role bundle. Bump Version whenever Documents change.
type Role struct {
	Name      string
	Version   int
	Documents []Document
}

// OnboardingRole is the name of the first-run onboarding agent's role.
const OnboardingRole = "onboarding"

// onboardingVersion is the version of the embedded onboarding bundle. Bump
// it whenever bundles/onboarding.md changes.
const onboardingVersion = 1

// All returns the built-in roles.
func All() []Role {
	return []Role{{
		Name:    OnboardingRole,
		Version: onboardingVersion,
		Documents: []Document{{
			Title:   "Onboarding instructions",
			Content: mustRead("bundles/onboarding.md"),
		}},
	}}
}

func mustRead(name string) string {
	b, err := bundles.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("builtinroles: %v", err))
	}
	return string(b)
}

// Store is the part of domain.Store that Ensure needs.
type Store interface {
	CreateRole(ctx context.Context, r *domain.Role) error
	LookupRoleByName(ctx context.Context, name string) (*domain.Role, error)
	MarkRoleBuiltin(ctx context.Context, id string, version int) error
	CreateDocument(ctx context.Context, d *domain.Document, actor domain.Actor) error
	UpdateDocument(ctx context.Context, id string, u domain.DocumentUpdate, actor domain.Actor) (*domain.Document, error)
	DeleteDocument(ctx context.Context, id string, base *int, actor domain.Actor) error
	ListRoleDocuments(ctx context.Context, roleID string) ([]*domain.Document, error)
}

// Ensure makes the stored built-in roles match roles: it creates missing ones
// and updates those whose stored version is older. Roles at the same or a
// newer version (a downgraded binary) are left alone. An ordinary role that
// an operator created under a built-in name is left alone too, with a
// warning: Hive never overwrites operator content.
func Ensure(ctx context.Context, store Store, roles []Role) error {
	for _, br := range roles {
		if err := ensureRole(ctx, store, br); err != nil {
			return fmt.Errorf("built-in role %q: %w", br.Name, err)
		}
	}
	return nil
}

func ensureRole(ctx context.Context, store Store, br Role) error {
	existing, err := store.LookupRoleByName(ctx, br.Name)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		// Created at version 0: the version is recorded only once the
		// documents are in, so a failed sync is retried on the next start.
		r := &domain.Role{ID: newID("rl"), Name: br.Name, Builtin: true}
		err = store.CreateRole(ctx, r)
		if errors.Is(err, domain.ErrAlreadyExists) {
			// Another daemon starting at the same time created it first.
			if existing, err = store.LookupRoleByName(ctx, br.Name); err != nil {
				return err
			}
			break
		}
		if err != nil {
			return err
		}
		if err := syncDocuments(ctx, store, r.ID, br.Documents); err != nil {
			return err
		}
		if err := store.MarkRoleBuiltin(ctx, r.ID, br.Version); err != nil {
			return err
		}
		log.Info("created built-in role", "role", br.Name, "version", br.Version)
		return nil
	case err != nil:
		return err
	}
	if !existing.Builtin {
		log.Warn("a role with a built-in name exists and is not built-in; leaving it unchanged",
			"role", br.Name, "id", existing.ID)
		return nil
	}
	if existing.BuiltinVersion >= br.Version {
		return nil
	}
	if err := syncDocuments(ctx, store, existing.ID, br.Documents); err != nil {
		return err
	}
	if err := store.MarkRoleBuiltin(ctx, existing.ID, br.Version); err != nil {
		return err
	}
	log.Info("updated built-in role", "role", br.Name, "from", existing.BuiltinVersion, "to", br.Version)
	return nil
}

// syncDocuments makes the role's documents match docs, matched by title.
// The version is recorded only after this succeeds, so a failed sync is
// retried on the next start.
func syncDocuments(ctx context.Context, store Store, roleID string, docs []Document) error {
	stored, err := store.ListRoleDocuments(ctx, roleID)
	if err != nil {
		return err
	}
	byTitle := make(map[string]*domain.Document, len(stored))
	for _, d := range stored {
		if _, dup := byTitle[d.Title]; dup {
			if err := store.DeleteDocument(ctx, d.ID, nil, domain.SystemActor); err != nil {
				return err
			}
			continue
		}
		byTitle[d.Title] = d
	}
	for _, d := range docs {
		if cur, ok := byTitle[d.Title]; ok {
			delete(byTitle, d.Title)
			if cur.Content == d.Content {
				continue
			}
			if _, err := store.UpdateDocument(ctx, cur.ID, domain.DocumentUpdate{Title: d.Title, Content: d.Content}, domain.SystemActor); err != nil {
				return err
			}
			continue
		}
		doc := &domain.Document{
			ID: newID("doc"), Kind: domain.DocumentKindRole,
			Title: d.Title, Content: d.Content, RoleID: roleID,
		}
		if err := store.CreateDocument(ctx, doc, domain.SystemActor); err != nil {
			return err
		}
	}
	for _, d := range byTitle {
		if err := store.DeleteDocument(ctx, d.ID, nil, domain.SystemActor); err != nil {
			return err
		}
	}
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmt.Sprintf("%s_%x", prefix, b)
}
