// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"

	"github.com/Work-Fort/Hive/internal/domain"
)

// Revisions and rollback of the shared bundles (wi_3a1969c3). Every bundle
// or assignment write saves an immutable revision; a rollback saves an old
// snapshot as a new revision after validating it again.

const (
	defaultBundleRevisionsLimit = 50
	maxBundleRevisionsLimit     = 200
)

// BundlesRevisionBody is the metadata of a saved revision, in the field
// names of workfort.policy.v1 PolicyRevision.
type BundlesRevisionBody struct {
	Revision       int64     `json:"revision" doc:"Revision number"`
	Sha256         string    `json:"sha256" doc:"Hex SHA-256 of the stored canonical snapshot"`
	CreatedBy      string    `json:"created_by,omitempty" doc:"Principal that saved it (empty for the baseline)"`
	Note           string    `json:"note,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	RolledBackFrom *int64    `json:"rolled_back_from,omitempty" doc:"Set when a rollback to that revision saved this one"`
}

func revisionBody(r *domain.BundlesRevision) BundlesRevisionBody {
	return BundlesRevisionBody{
		Revision: r.Revision, Sha256: r.Sha256, CreatedBy: r.CreatedBy, Note: r.Note,
		CreatedAt: r.CreatedAt, RolledBackFrom: r.RolledBackFrom,
	}
}

type ListBundleRevisionsInput struct {
	Before int64 `query:"before" minimum:"0" doc:"Only revisions older than this one (0 = from the newest)"`
	Limit  int   `query:"limit" minimum:"0" maximum:"200" doc:"Page size (default 50)"`
}

type ListBundleRevisionsOutput struct {
	Body struct {
		Revisions  []BundlesRevisionBody `json:"revisions"`
		NextBefore *int64                `json:"next_before,omitempty" doc:"Pass as before for the next page; absent on the last page"`
	}
}

type BundleRevisionInput struct {
	Revision int64 `path:"revision" doc:"Revision number"`
}

type BundleRevisionOutput struct {
	Body struct {
		Revision    BundlesRevisionBody          `json:"revision"`
		Bundles     []*policyv1.Bundle           `json:"bundles"`
		Assignments []*policyv1.BundleAssignment `json:"assignments"`
	}
}

type RollbackBundlesInput struct {
	IfMatch string `header:"If-Match" doc:"Same as base_revision, as the ETag of a list or get; when both are set they must agree"`
	Body    struct {
		Revision     int64  `json:"revision" minimum:"1" doc:"Revision to restore"`
		BaseRevision *int64 `json:"base_revision,omitempty" doc:"If set, refuse (409) unless this is still the current revision"`
		Note         string `json:"note,omitempty" maxLength:"500"`
	}
}

type RollbackBundlesOutput struct {
	Revision int64  `header:"X-Bundles-Revision" doc:"Bundles revision after this call"`
	ETag     string `header:"ETag" doc:"The same revision as an entity tag, for If-Match"`
	Body     struct {
		Saved    bool                `json:"saved"`
		Revision BundlesRevisionBody `json:"revision"`
	}
}

// validateSnapshot runs a revision's snapshot through the checks a write
// of each bundle and assignment gets today.
func (b *bundleAPI) validateSnapshot(snap *domain.BundlesSnapshot) error {
	names := map[string]*domain.PolicyBundle{}
	for i := range snap.Bundles {
		bundle := &snap.Bundles[i]
		if _, err := b.normalizeBundle(bundle.Name, b.toProto(bundle)); err != nil {
			return fmt.Errorf("bundle %q: %w", bundle.Name, err)
		}
		names[bundle.Name] = bundle
	}
	for i := range snap.Assignments {
		a := &snap.Assignments[i]
		if _, err := normalizeAssignment(a.ID, assignmentToProto(a)); err != nil {
			return fmt.Errorf("assignment %q: %w", a.ID, err)
		}
		bundle, ok := names[a.Bundle]
		if !ok {
			return fmt.Errorf("assignment %q: bundle %q is not in the revision", a.ID, a.Bundle)
		}
		if !domain.IsUnscoped(a.Scope) && b.rules.AnyUnscopedOnly(bundle.Grants) {
			return fmt.Errorf("assignment %q: bundle %q can't be assigned with a scope", a.ID, a.Bundle)
		}
	}
	return nil
}

// errSnapshotInvalid marks a validateSnapshot failure.
type errSnapshotInvalid struct{ err error }

func (e errSnapshotInvalid) Error() string { return e.err.Error() }

func registerBundleRevisionRoutes(api huma.API, b *bundleAPI) {
	tags := []string{"Policy bundles"}

	huma.Register(api, huma.Operation{
		OperationID: "list-policy-bundle-revisions", Method: http.MethodGet, Path: "/v1/policy/bundles/revisions",
		Summary: "List saved revisions of the shared bundles and assignments, newest first", Tags: tags,
	}, func(ctx context.Context, in *ListBundleRevisionsInput) (*ListBundleRevisionsOutput, error) {
		if err := b.authorizeRead(ctx); err != nil {
			return nil, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = defaultBundleRevisionsLimit
		}
		limit = min(limit, maxBundleRevisionsLimit)
		list, err := b.store.ListBundlesRevisions(ctx, in.Before, limit+1)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &ListBundleRevisionsOutput{}
		if len(list) > limit {
			list = list[:limit]
			next := list[limit-1].Revision
			out.Body.NextBefore = &next
		}
		out.Body.Revisions = make([]BundlesRevisionBody, len(list))
		for i := range list {
			out.Body.Revisions[i] = revisionBody(&list[i])
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-policy-bundle-revision", Method: http.MethodGet, Path: "/v1/policy/bundles/revisions/{revision}",
		Summary: "Get a saved revision with its bundles and assignments", Tags: tags,
	}, func(ctx context.Context, in *BundleRevisionInput) (*BundleRevisionOutput, error) {
		if err := b.authorizeRead(ctx); err != nil {
			return nil, err
		}
		rev, snap, err := b.store.GetBundlesRevisionSnapshot(ctx, in.Revision)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &BundleRevisionOutput{}
		out.Body.Revision = revisionBody(rev)
		out.Body.Bundles = make([]*policyv1.Bundle, len(snap.Bundles))
		for i := range snap.Bundles {
			out.Body.Bundles[i] = b.toProto(&snap.Bundles[i])
		}
		out.Body.Assignments = make([]*policyv1.BundleAssignment, len(snap.Assignments))
		for i := range snap.Assignments {
			out.Body.Assignments[i] = assignmentToProto(&snap.Assignments[i])
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "rollback-policy-bundles", Method: http.MethodPost, Path: "/v1/policy/bundles/rollback",
		Summary:     "Restore the bundles and assignments of a saved revision as a new revision",
		Description: "Needs policy:manage, and policy:admin when it would change a privileged bundle or an assignment of one. The snapshot is validated again (422 if it no longer validates).",
		Tags:        tags,
	}, func(ctx context.Context, in *RollbackBundlesInput) (*RollbackBundlesOutput, error) {
		admin, err := b.authorizeWrite(ctx)
		if err != nil {
			return nil, err
		}
		base, err := parseIfMatch(in.IfMatch)
		if err != nil {
			return nil, err
		}
		location := "header.If-Match"
		if in.Body.BaseRevision != nil {
			if base > 0 && base != *in.Body.BaseRevision {
				return nil, invalidBundle("invalid_base_revision", "base_revision",
					"base_revision %d does not match If-Match revision %d", *in.Body.BaseRevision, base)
			}
			base, location = *in.Body.BaseRevision, "body.base_revision"
			if base < 1 {
				// Never current: a 0 must not mean "no check".
				return nil, b.notCurrent(ctx, base, location)
			}
		}
		validate := func(snap *domain.BundlesSnapshot) error {
			if err := b.validateSnapshot(snap); err != nil {
				return errSnapshotInvalid{err}
			}
			return nil
		}
		rev, err := b.store.RollbackBundles(ctx, in.Body.Revision, base, in.Body.Note, validate, b.guard(ctx, admin, 0))
		var invalid errSnapshotInvalid
		var conflict *domain.RevisionConflictError
		switch {
		case errors.As(err, &conflict):
			return nil, revisionConflict(conflict, location)
		case errors.As(err, &invalid):
			return nil, invalidBundle("invalid_snapshot", "revision",
				"revision %d no longer validates: %s", in.Body.Revision, invalid.Error())
		case err != nil:
			return nil, mapBundleErr(err, "revision", location)
		}
		b.authz.InvalidateBundles()
		out := &RollbackBundlesOutput{Revision: rev.Revision, ETag: bundlesETag(rev.Revision)}
		out.Body.Saved = true
		out.Body.Revision = revisionBody(rev)
		return out, nil
	})
}
