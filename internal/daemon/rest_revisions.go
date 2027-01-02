// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// RevisionSummary is a document revision without its content. Exported because
// Huma drops the fields of an embedded unexported struct.
type RevisionSummary struct {
	DocumentID string     `json:"DocumentID" doc:"Document ID"`
	Number     int        `json:"Number" doc:"Version number, counting from 1 for each document"`
	Kind       string     `json:"Kind" doc:"Document kind: role, memory, team_memory, org_memory or project_memory"`
	OwnerID    string     `json:"OwnerID,omitempty" doc:"Owning role, agent, team or project ID, depending on Kind; absent for org_memory"`
	Title      string     `json:"Title" doc:"Document title in this version"`
	Load       string     `json:"Load" doc:"Document load in this version" enum:"always,reference"`
	Action     string     `json:"Action" doc:"What produced the version: create, update, delete (holds the last title and content), restore, import (directly into the database) or baseline (the content when Hive started to keep versions)" enum:"create,update,delete,restore,import,baseline"`
	Actor      string     `json:"Actor" doc:"Who made the change: the caller's name, system (Hive itself), import, or unknown"`
	CreatedAt  time.Time  `json:"CreatedAt" doc:"When the change was made"`
	Purged     bool       `json:"Purged,omitempty" doc:"True when the title and content were purged: they are empty and the version cannot be restored"`
	PurgedAt   *time.Time `json:"PurgedAt,omitempty" doc:"When the version was purged"`
	PurgedBy   string     `json:"PurgedBy,omitempty" doc:"Who purged the version"`
}

type revisionResponse struct {
	RevisionSummary
	Content string `json:"Content" doc:"Markdown content in this version"`
}

type revisionListResponse struct {
	Revisions  []RevisionSummary `json:"Revisions" doc:"Versions, newest first, without content"`
	NextBefore int               `json:"NextBefore,omitempty" doc:"Pass as before to get the next page; absent on the last page"`
}

type RevisionOutput struct {
	Body revisionResponse
}

type RevisionListOutput struct {
	Body revisionListResponse
}

type ListRevisionsInput struct {
	ID     string `path:"id" doc:"Document ID"`
	Before int    `query:"before" minimum:"1" doc:"Only versions with a lower number"`
	Limit  int    `query:"limit" default:"50" minimum:"1" maximum:"200" doc:"Maximum number of versions"`
}

type RevisionPathInput struct {
	ID     string `path:"id" doc:"Document ID"`
	Number int    `path:"number" minimum:"1" doc:"Version number"`
}

func revisionToSummary(r *domain.DocumentRevision) RevisionSummary {
	return RevisionSummary{
		DocumentID: r.DocumentID, Number: r.Number, Kind: string(r.Kind), OwnerID: r.OwnerID, Title: r.Title,
		Load: string(r.Load), Action: string(r.Action), Actor: r.Actor, CreatedAt: r.CreatedAt,
		Purged: r.Purged(), PurgedAt: r.PurgedAt, PurgedBy: r.PurgedBy,
	}
}

// documentOwnerExists reports whether the owner of doc still exists.
// Organization memory has none, so nothing can be missing.
func documentOwnerExists(ctx context.Context, store domain.Store, doc *domain.Document) (bool, error) {
	var err error
	switch doc.Kind {
	case domain.DocumentKindRole:
		_, err = store.GetRole(ctx, doc.RoleID)
	case domain.DocumentKindMemory:
		_, err = store.GetAgent(ctx, doc.AgentID)
	case domain.DocumentKindTeamMemory:
		_, err = store.GetTeam(ctx, doc.TeamID)
	case domain.DocumentKindProjectMemory:
		_, err = store.GetProject(ctx, doc.ProjectID)
	}
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// authorizeRevisions allows reading the revisions of document id to whoever
// may read the document or, once it is deleted, could read it if it still
// existed. When its owner is gone as well, that takes policy:manage or policy:admin. An unknown
// document and one the caller may not read both give the same ErrNotFound.
func authorizeRevisions(ctx context.Context, store domain.Store, authz *AuthzService, id string) error {
	notFound := documentNotFound(id)
	last, err := store.ListDocumentRevisions(ctx, id, 0, 1)
	if err != nil {
		return err
	}
	if len(last) == 0 {
		return notFound
	}
	doc := last[0].Document()
	exists, err := documentOwnerExists(ctx, store, doc)
	if err != nil {
		return err
	}
	if exists {
		err = authorizeDocument(ctx, store, authz, doc, false)
	} else {
		err = authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin")
	}
	if errors.Is(err, domain.ErrPermissionDenied) || errors.Is(err, domain.ErrNotFound) {
		return notFound
	}
	return err
}

// authorizeRestore allows restoring a version of document id to whoever may
// read its history and write the document. Once the document is deleted, its
// owner must still exist.
func authorizeRestore(ctx context.Context, store domain.Store, authz *AuthzService, id string) error {
	if err := authorizeRevisions(ctx, store, authz, id); err != nil {
		return err
	}
	last, err := store.ListDocumentRevisions(ctx, id, 0, 1)
	if err != nil || len(last) == 0 {
		return fmt.Errorf("%w: document %q", domain.ErrNotFound, id)
	}
	doc := last[0].Document()
	exists, err := documentOwnerExists(ctx, store, doc)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: the owner of document %q no longer exists", domain.ErrRestoreConflict, id)
	}
	if err := authorizeDocument(ctx, store, authz, doc, true); err != nil {
		return err
	}
	return refuseBuiltinDocument(ctx, store, doc)
}

// documentTeamID is the team that decides who may change a document: the
// team of its agent, team or project. Empty for organization memory, roles
// and documents whose owner is gone.
func documentTeamID(ctx context.Context, store domain.Store, doc *domain.Document) string {
	switch doc.Kind {
	case domain.DocumentKindTeamMemory:
		return doc.TeamID
	case domain.DocumentKindMemory:
		if a, err := store.GetAgent(ctx, doc.AgentID); err == nil {
			return a.TeamID
		}
	case domain.DocumentKindProjectMemory:
		return documentTeam(ctx, store, doc)
	}
	return ""
}

type restoreInput struct {
	ID      string `path:"id" doc:"Document ID"`
	Number  int    `path:"number" minimum:"1" doc:"Version number to restore"`
	IfMatch string `header:"If-Match" doc:"Latest revision the document must still have (of a deleted document, its deletion), as sent in ETag (for example \"12\"); 409 otherwise. Omit to restore in any case"`
}

type purgeTargetBody struct {
	Document string `json:"document,omitempty" doc:"Purge the versions of this document"`
	Agent    string `json:"agent,omitempty" doc:"Purge the versions of all memory documents of this agent, also deleted ones"`
	Team     string `json:"team,omitempty" doc:"Purge the versions of all memory documents of this team"`
	Project  string `json:"project,omitempty" doc:"Purge the versions of all memory documents of this project"`
	Role     string `json:"role,omitempty" doc:"Purge the versions of all documents of this role"`
	Org      bool   `json:"org,omitempty" doc:"Purge the versions of all organization memory documents"`
}

type purgeBody struct {
	Target    purgeTargetBody `json:"target" doc:"What to purge: set exactly one field"`
	Before    *time.Time      `json:"before,omitempty" doc:"Rule: purge versions made before this time"`
	KeepLast  *int            `json:"keep_last,omitempty" minimum:"1" doc:"Rule: per document, keep the newest versions up to this count and purge the rest"`
	Revisions []int           `json:"revisions,omitempty" doc:"Rule: purge these version numbers of the target document (for a secret saved by mistake). Naming the current version is refused"`
	Reason    string          `json:"reason,omitempty" maxLength:"500" doc:"Why, for the audit log"`
	DryRun    bool            `json:"dry_run,omitempty" doc:"Count what would be purged without changing anything"`
}

type PurgeInput struct{ Body purgeBody }

type purgeResponse struct {
	Documents int  `json:"Documents" doc:"Documents that lose at least one version"`
	Revisions int  `json:"Revisions" doc:"Versions whose title and content are (or, for a dry run, would be) removed"`
	DryRun    bool `json:"DryRun" doc:"True when nothing was changed"`
}

type PurgeOutput struct{ Body purgeResponse }

// purgeTarget reads the single target of a purge body.
func purgeTarget(t purgeTargetBody) (domain.PurgeTarget, error) {
	var found []domain.PurgeTarget
	add := func(kind domain.PurgeTargetKind, id string) {
		if id != "" {
			found = append(found, domain.PurgeTarget{Kind: kind, ID: id})
		}
	}
	add(domain.PurgeDocument, t.Document)
	add(domain.PurgeAgent, t.Agent)
	add(domain.PurgeTeam, t.Team)
	add(domain.PurgeProject, t.Project)
	add(domain.PurgeRole, t.Role)
	if t.Org {
		found = append(found, domain.PurgeTarget{Kind: domain.PurgeOrg})
	}
	if len(found) != 1 {
		return domain.PurgeTarget{}, fmt.Errorf("%w: target needs exactly one of document, agent, team, project, role or org", domain.ErrInvalidPurge)
	}
	return found[0], nil
}

// authorizePurge checks history:purge against the team of the target. That
// isn't the right to read organization memory: a restricted agent without it
// can't purge it, and its documents are unknown to such an agent.
func authorizePurge(ctx context.Context, store domain.Store, authz *AuthzService, t domain.PurgeTarget, rule domain.PurgeRule) (teamID string, err error) {
	orgMemory := t.Kind == domain.PurgeOrg
	switch t.Kind {
	case domain.PurgeDocument:
		last, err := store.ListDocumentRevisions(ctx, t.ID, 0, 1)
		if err != nil {
			return "", err
		}
		if len(last) > 0 {
			doc := last[0].Document()
			orgMemory = doc.Kind == domain.DocumentKindOrgMemory
			exists, err := documentOwnerExists(ctx, store, doc)
			if err != nil {
				return "", err
			}
			if exists {
				teamID = documentTeamID(ctx, store, doc)
			}
		}
	case domain.PurgeAgent:
		if a, err := store.GetAgent(ctx, t.ID); err == nil {
			teamID = a.TeamID
		}
	case domain.PurgeTeam:
		teamID = t.ID
	case domain.PurgeProject:
		teamID = documentTeam(ctx, store, &domain.Document{ProjectID: t.ID})
	}
	if err := authz.AuthorizeREST(ctx, "history:purge", teamID); err != nil {
		return "", err
	}
	if !orgMemory {
		return teamID, nil
	}
	hidden, err := authz.orgMemoryHidden(ctx)
	switch {
	case err != nil:
		return "", err
	case hidden && t.Kind == domain.PurgeOrg:
		return "", errOrgMemoryRestricted
	case hidden && len(rule.Revisions) > 0:
		return "", documentNotFound(t.ID) // the store's answer for this rule
	case hidden:
		return "", purgeTargetNotFound(t)
	}
	return teamID, nil
}

func purgeTargetNotFound(t domain.PurgeTarget) error {
	return fmt.Errorf("%w: no %s with the ID %q, and no versions left to purge", domain.ErrNotFound, t.Kind, t.ID)
}

// purgeRevisions purges for an authorized caller and writes the audit entry. A
// target that does not exist and has no versions left is ErrNotFound: a
// mistyped ID must not look like a purge that worked.
func purgeRevisions(ctx context.Context, store domain.Store, event, teamID string, target domain.PurgeTarget, rule domain.PurgeRule, actor domain.Actor, reason string, dryRun bool) (domain.PurgeResult, error) {
	res, err := store.PurgeDocumentRevisions(ctx, target, rule, actor, dryRun)
	if err != nil {
		return res, err
	}
	if res.Revisions == 0 {
		known, err := purgeTargetKnown(ctx, store, target)
		if err != nil {
			return res, err
		}
		if !known {
			return res, purgeTargetNotFound(target)
		}
	}
	if !dryRun {
		name, value := "revisions", fmt.Sprint(rule.Revisions)
		switch {
		case rule.Before != nil:
			name, value = "before", rule.Before.UTC().Format(time.RFC3339)
		case rule.KeepLast > 0:
			name, value = "keep_last", fmt.Sprint(rule.KeepLast)
		}
		auditTeam(ctx, event, teamID, "", "target", string(target.Kind), "target_id", target.ID,
			"rule", name, "rule_value", value, "documents", res.Documents, "revisions", res.Revisions, "reason", reason)
	}
	return res, nil
}

// purgeTargetKnown reports whether the target exists, or for a document
// whether it ever did.
func purgeTargetKnown(ctx context.Context, store domain.Store, t domain.PurgeTarget) (bool, error) {
	var doc domain.Document
	switch t.Kind {
	case domain.PurgeDocument:
		last, err := store.ListDocumentRevisions(ctx, t.ID, 0, 1)
		return len(last) > 0, err
	case domain.PurgeAgent:
		doc = domain.Document{Kind: domain.DocumentKindMemory, AgentID: t.ID}
	case domain.PurgeTeam:
		doc = domain.Document{Kind: domain.DocumentKindTeamMemory, TeamID: t.ID}
	case domain.PurgeProject:
		doc = domain.Document{Kind: domain.DocumentKindProjectMemory, ProjectID: t.ID}
	case domain.PurgeRole:
		doc = domain.Document{Kind: domain.DocumentKindRole, RoleID: t.ID}
	default:
		return true, nil
	}
	return documentOwnerExists(ctx, store, &doc)
}

func registerRevisionRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "restore-document-revision",
		Method:      http.MethodPost,
		Path:        "/v1/documents/{id}/revisions/{number}/restore",
		Summary:     "Restore a version of a document",
		Description: "Writes the title, content and load of the version as a new version; history is never rewritten. " +
			"A deleted document comes back under its ID if its owner still exists (409 otherwise). A purged version cannot be restored (409). " +
			"Needs the permission to write the document, and to read its history.",
		Tags: []string{"Documents"},
	}, func(ctx context.Context, input *restoreInput) (*DocumentOutput, error) {
		if err := authorizeRestore(ctx, store, authz, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		base, err := documentBase(input.IfMatch, nil)
		if err != nil {
			return nil, err
		}
		doc, err := store.RestoreDocumentRevision(ctx, input.ID, input.Number, base, callerActor(ctx))
		if err != nil {
			return nil, mapDomainErr(err)
		}
		auditTeam(ctx, "document.restore", documentTeamID(ctx, store, doc), "", "document_id", doc.ID, "kind", string(doc.Kind), "from_version", input.Number)
		return documentOutput(doc), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "purge-document-revisions",
		Method:      http.MethodPost,
		Path:        "/v1/document-revisions/purge",
		Summary:     "Purge old versions of documents",
		Description: "Removes the title and content of old versions for good; the rows stay, with their number, action, actor and time, and who purged them and when. " +
			"Give one target and exactly one rule: before, keep_last or revisions. The current version of an existing document is never purged; " +
			"naming it in revisions is refused. All versions of a deleted document may be purged. dry_run returns the counts without changing anything. An unknown target is 404. " +
			"Needs history:purge on the team of the target; organization memory, roles and documents whose owner is gone need a team \"*\" grant. An agent whose team has no organization memory, and without a grant to read it, gets 403 for org, and for one of its documents the answer for an unknown ID.",
		Tags: []string{"Documents"},
	}, func(ctx context.Context, input *PurgeInput) (*PurgeOutput, error) {
		b := input.Body
		target, err := purgeTarget(b.Target)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		rule := domain.PurgeRule{Before: b.Before, Revisions: b.Revisions}
		if b.KeepLast != nil {
			rule.KeepLast = *b.KeepLast
			if rule.KeepLast < 1 {
				return nil, mapDomainErr(fmt.Errorf("%w: keep_last must be at least 1", domain.ErrInvalidPurge))
			}
		}
		if err := rule.Validate(); err != nil {
			return nil, mapDomainErr(err)
		}
		teamID, err := authorizePurge(ctx, store, authz, target, rule)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		res, err := purgeRevisions(ctx, store, "document.revisions.purge", teamID, target, rule, callerActor(ctx), b.Reason, b.DryRun)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &PurgeOutput{Body: purgeResponse{Documents: res.Documents, Revisions: res.Revisions, DryRun: b.DryRun}}, nil
	})

	const access = "Needs the permission to read the document, also after its deletion; when its owner is deleted too, policy:manage or policy:admin. Answers 404 for an unknown document and for one the caller may not read."

	huma.Register(api, huma.Operation{
		OperationID: "list-document-revisions",
		Method:      http.MethodGet,
		Path:        "/v1/documents/{id}/revisions",
		Summary:     "List the versions of a document",
		Description: "Newest first, without content. " + access,
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *ListRevisionsInput) (*RevisionListOutput, error) {
		if err := authorizeRevisions(ctx, store, authz, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		// One more than asked for tells whether there is another page.
		revs, err := store.ListDocumentRevisions(ctx, input.ID, input.Before, input.Limit+1)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &RevisionListOutput{Body: revisionListResponse{Revisions: []RevisionSummary{}}}
		if len(revs) > input.Limit {
			revs = revs[:input.Limit]
			out.Body.NextBefore = revs[len(revs)-1].Number
		}
		for _, r := range revs {
			out.Body.Revisions = append(out.Body.Revisions, revisionToSummary(r))
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-document-revision",
		Method:      http.MethodGet,
		Path:        "/v1/documents/{id}/revisions/{number}",
		Summary:     "Get one version of a document, with its content",
		Description: access,
		Tags:        []string{"Documents"},
	}, func(ctx context.Context, input *RevisionPathInput) (*RevisionOutput, error) {
		if err := authorizeRevisions(ctx, store, authz, input.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		r, err := store.GetDocumentRevision(ctx, input.ID, input.Number)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &RevisionOutput{Body: revisionResponse{RevisionSummary: revisionToSummary(r), Content: r.Content}}, nil
	})
}
