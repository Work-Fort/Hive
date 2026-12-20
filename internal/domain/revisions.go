// SPDX-License-Identifier: Apache-2.0
package domain

import "time"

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
}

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
	Action  RevisionAction
	Actor   string
	// CreatedAt is when the change was made.
	CreatedAt time.Time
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
