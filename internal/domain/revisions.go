// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"fmt"
	"time"
)

// Actor is who changes a document, as recorded in its revisions. Every store
// call that can change a document takes one.
type Actor struct {
	name     string
	imported bool
}

// SystemActor is Hive itself, such as when it updates the built-in roles.
var SystemActor = Actor{name: "system"}

// ImportActor is an import that writes directly to the database.
var ImportActor = Actor{name: "import", imported: true}

// ActorNamed is the authenticated caller with this canonical name.
func ActorNamed(name string) Actor { return Actor{name: name} }

// Name is the recorded name, "unknown" for a caller without one.
func (a Actor) Name() string {
	if a.name == "" {
		return "unknown"
	}
	return a.name
}

// Action is the action to record for a create or update by a.
func (a Actor) Action(action RevisionAction) RevisionAction {
	if a.imported {
		return RevisionImport
	}
	return action
}

// RevisionAction is what produced a document revision.
type RevisionAction string

const (
	RevisionCreate  RevisionAction = "create"
	RevisionUpdate  RevisionAction = "update"
	RevisionDelete  RevisionAction = "delete"
	RevisionRestore RevisionAction = "restore"
	RevisionImport  RevisionAction = "import"
	// RevisionBaseline is the content a document had when Hive started to
	// keep revisions.
	RevisionBaseline RevisionAction = "baseline"
)

// DocumentUpdate is the new state of a document.
type DocumentUpdate struct {
	Title   string
	Content string
	// Load changes the load; empty keeps the current one.
	Load DocumentLoad
	// UpdatedBy is the last editor to show on shared memory; empty means the
	// actor. Imports set it to keep the editor of the imported document.
	UpdatedBy string
	// BaseRevision makes the update fail with a DocumentRevisionConflictError
	// unless it is the document's current revision; nil updates in any case.
	BaseRevision *int
}

// DocumentRevisionConflictError is the ErrRevisionConflict of a conditional
// document write whose base revision is not the current one. Nothing was
// changed. UpdatedBy and UpdatedAt are from the current revision.
type DocumentRevisionConflictError struct {
	Base, Current int
	UpdatedBy     string
	UpdatedAt     time.Time
}

func (e *DocumentRevisionConflictError) Error() string {
	return fmt.Sprintf("%s: base revision %d is not the current revision %d, changed by %s at %s",
		ErrRevisionConflict, e.Base, e.Current, e.UpdatedBy, e.UpdatedAt.UTC().Format(time.RFC3339))
}

func (e *DocumentRevisionConflictError) Is(target error) bool { return target == ErrRevisionConflict }

// DocumentRevision is one version of a document. It outlives the document and
// the document's owner.
type DocumentRevision struct {
	DocumentID string
	Number     int // 1, 2, 3... per document
	Kind       DocumentKind
	// OwnerID is the role, agent, team or project of the document, depending
	// on Kind; empty for organization memory.
	OwnerID string
	Title   string
	Content string // empty in lists
	Load    DocumentLoad
	// GivenBy and PromotedFrom are the document's review marks at this
	// version (see Document).
	GivenBy      string
	PromotedFrom []MemorySource
	Action       RevisionAction
	Actor        string
	// CreatedAt is when the change was made.
	CreatedAt time.Time
	// PurgedAt and PurgedBy say when and by whom the title and content were
	// removed for good; both are empty for a version that is still intact.
	PurgedAt *time.Time
	PurgedBy string
}

// Purged reports whether the title and content were removed.
func (r *DocumentRevision) Purged() bool { return r.PurgedAt != nil }

var (
	// ErrRestoreConflict is returned when a version cannot be restored: it
	// was purged, or the document is deleted and its owner is gone or its
	// title is taken.
	ErrRestoreConflict = errors.New("cannot restore this version")
	// ErrInvalidPurge is returned for a purge that names no or several rules,
	// or the current version of a document.
	ErrInvalidPurge = errors.New("invalid purge")
)

// PurgeTargetKind says which documents a purge covers.
type PurgeTargetKind string

const (
	PurgeDocument PurgeTargetKind = "document"
	PurgeAgent    PurgeTargetKind = "agent"
	PurgeTeam     PurgeTargetKind = "team"
	PurgeProject  PurgeTargetKind = "project"
	PurgeRole     PurgeTargetKind = "role"
	PurgeOrg      PurgeTargetKind = "org"
)

// Valid reports whether k is a known target kind.
func (k PurgeTargetKind) Valid() bool {
	switch k {
	case PurgeDocument, PurgeAgent, PurgeTeam, PurgeProject, PurgeRole, PurgeOrg:
		return true
	}
	return false
}

// PurgeTarget is what a purge covers: one document, or every document of an
// agent, team, project or role, or of the organization (ID empty). Documents
// that are already deleted are covered as well.
type PurgeTarget struct {
	Kind PurgeTargetKind
	ID   string
}

// PurgeRule picks the versions to purge; exactly one field is set.
type PurgeRule struct {
	// Before purges versions made before this time.
	Before *time.Time
	// KeepLast purges all but the newest KeepLast versions of each document.
	KeepLast int
	// Revisions purges these version numbers of one document.
	Revisions []int
}

// Validate checks that exactly one rule is set and its value is sane.
func (r PurgeRule) Validate() error {
	n := 0
	if r.Before != nil {
		n++
	}
	if r.KeepLast != 0 {
		n++
	}
	if len(r.Revisions) > 0 {
		n++
	}
	if n != 1 {
		return fmt.Errorf("%w: give exactly one of before, keep_last or revisions", ErrInvalidPurge)
	}
	if r.KeepLast < 0 {
		return fmt.Errorf("%w: keep_last must be at least 1", ErrInvalidPurge)
	}
	for _, v := range r.Revisions {
		if v < 1 {
			return fmt.Errorf("%w: version numbers start at 1", ErrInvalidPurge)
		}
	}
	return nil
}

// PurgeResult counts what a purge removed, or would remove for a dry run.
type PurgeResult struct {
	// Documents is the number of documents that lose at least one version.
	Documents int
	// Revisions is the number of versions whose title and content are removed.
	Revisions int
}

// Document returns the document the revision belongs to, without its text.
func (r *DocumentRevision) Document() *Document {
	d := &Document{ID: r.DocumentID, Kind: r.Kind}
	switch r.Kind {
	case DocumentKindRole:
		d.RoleID = r.OwnerID
	case DocumentKindMemory:
		d.AgentID = r.OwnerID
	case DocumentKindTeamMemory:
		d.TeamID = r.OwnerID
	case DocumentKindProjectMemory:
		d.ProjectID = r.OwnerID
	}
	return d
}

// LoadedDocument is one document version that provisioning served to an agent.
type LoadedDocument struct {
	DocumentID string
	Number     int
	Kind       DocumentKind
	Title      string // empty once the version was purged
	// Purged is true when the title and content of the version were purged.
	Purged bool
	// OwnerID as in DocumentRevision.
	OwnerID string
	// Gone is true when the version row is missing altogether.
	Gone bool
}

// LoadedSet is what provisioning served to an agent from RecordedAt until the
// next set was recorded.
type LoadedSet struct {
	AgentID    string
	RecordedAt time.Time
	Documents  []LoadedDocument
}
