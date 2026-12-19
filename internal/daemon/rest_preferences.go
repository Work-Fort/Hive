// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// Per-user namespaced preferences (#workfort#1729). Any authenticated caller
// reads and writes only its own settings: no capability is checked, nobody
// (not even an admin) can reach another principal's settings, and nothing is
// audited.

const mergePatchContentType = "application/merge-patch+json"

type preferenceDocument struct {
	Namespace string         `json:"namespace" doc:"Namespace name"`
	Value     map[string]any `json:"value" doc:"The namespace's settings (a JSON object; {} when never written)"`
	Revision  int64          `json:"revision" doc:"Grows by one per write; 0 when never written. The ETag is the quoted revision"`
	UpdatedAt *time.Time     `json:"updated_at" nullable:"true" doc:"Time of the last write; null when never written"`
}

type preferencesResponse struct {
	Preferences map[string]preferenceDocument `json:"preferences" doc:"Every namespace the caller has written, by name; each entry is the single-namespace document"`
}

type PreferencesListInput struct {
	IfNoneMatch string `header:"If-None-Match" doc:"ETag of the caller's copy of the whole set; 304 when unchanged"`
}

type PreferencesListOutput struct {
	Status int
	ETag   string `header:"ETag"`
	Body   *preferencesResponse
}

type PreferenceGetInput struct {
	Namespace   string `path:"namespace" doc:"Namespace: ^[a-z][a-z0-9-]{0,62}$"`
	IfNoneMatch string `header:"If-None-Match" doc:"ETag of the caller's copy; 304 when unchanged"`
}

type PreferenceWriteInput struct {
	Namespace   string `path:"namespace" doc:"Namespace: ^[a-z][a-z0-9-]{0,62}$"`
	IfMatch     string `header:"If-Match" doc:"Expected ETag (quoted revision, \"0\" for never written); 412 when stale"`
	ContentType string `header:"Content-Type"`
	RawBody     []byte `contentType:"application/json"`
}

type PreferenceDeleteInput struct {
	Namespace string `path:"namespace" doc:"Namespace: ^[a-z][a-z0-9-]{0,62}$"`
	IfMatch   string `header:"If-Match" doc:"Expected ETag; 412 when stale"`
}

type PreferenceOutput struct {
	Status int
	ETag   string `header:"ETag"`
	Body   *preferenceDocument
}

type PreferenceDeleteOutput struct {
	Status int
}

// preferencePrincipal returns the key of the caller's settings: the OIDC
// subject for OIDC callers (stable across username changes), else the
// canonical name (username, falling back to subject) of the API key or mTLS
// certificate.
func preferencePrincipal(ctx context.Context) (string, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return "", huma.Error401Unauthorized("no authenticated identity")
	}
	if id.AuthMethod == "oidc" && id.Subject != "" {
		return id.Subject, nil
	}
	if name := id.CanonicalName(); name != "" {
		return name, nil
	}
	return "", huma.Error401Unauthorized("no authenticated identity")
}

func preferenceETag(revision int64) string {
	return `"` + strconv.FormatInt(revision, 10) + `"`
}

// parsePreferenceIfMatch parses an If-Match header: "" or * (no condition),
// or one strong ETag "N".
func parsePreferenceIfMatch(h string) (int64, error) {
	h = strings.TrimSpace(h)
	if h == "" || h == "*" {
		return domain.NoPreferenceRevision, nil
	}
	if len(h) >= 2 && h[0] == '"' && h[len(h)-1] == '"' {
		if n, err := strconv.ParseInt(h[1:len(h)-1], 10, 64); err == nil && n >= 0 {
			return n, nil
		}
	}
	return 0, huma.Error400BadRequest(`If-Match must be one ETag such as "3"`)
}

// emptyPreferencesETag is the ETag of GET /v1/me/preferences when the
// caller has no namespaces.
const emptyPreferencesETag = "empty"

// preferencesSetETag is the (unquoted) ETag of the whole set: sha256 over
// the sorted "namespace:revision" pairs of the live namespaces, hex,
// truncated to 16 characters. Revisions never repeat (resets leave a
// tombstone with the next revision), so any write, reset or new namespace
// changes it.
func preferencesSetETag(prefs []domain.UserPreference) string {
	if len(prefs) == 0 {
		return emptyPreferencesETag
	}
	pairs := make([]string, len(prefs))
	for i := range prefs {
		pairs[i] = prefs[i].Namespace + ":" + strconv.FormatInt(prefs[i].Revision, 10)
	}
	sort.Strings(pairs)
	sum := sha256.Sum256([]byte(strings.Join(pairs, "\n")))
	return hex.EncodeToString(sum[:])[:16]
}

func toPreferenceDocument(p *domain.UserPreference) preferenceDocument {
	d := preferenceDocument{Namespace: p.Namespace, Value: p.Value, Revision: p.Revision}
	if d.Value == nil {
		d.Value = map[string]any{}
	}
	if !p.UpdatedAt.IsZero() {
		t := p.UpdatedAt.UTC()
		d.UpdatedAt = &t
	}
	return d
}

func preferenceOutput(p *domain.UserPreference) *PreferenceOutput {
	d := toPreferenceDocument(p)
	return &PreferenceOutput{Status: http.StatusOK, ETag: preferenceETag(p.Revision), Body: &d}
}

func mapPreferenceErr(err error) error {
	var se huma.StatusError
	switch {
	case errors.As(err, &se):
		return err
	case errors.Is(err, domain.ErrInvalidPreference):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, domain.ErrPreferenceTooLarge):
		return huma.NewError(http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, domain.ErrPreferenceLimit):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, domain.ErrPreconditionFailed):
		return huma.NewError(http.StatusPreconditionFailed, err.Error())
	default:
		return mapDomainErr(err)
	}
}

// decodePreferenceBody checks the media type against allowed ("" counts as
// JSON) and decodes the body as a JSON object.
func decodePreferenceBody(contentType string, body []byte, allowed ...string) (map[string]any, error) {
	if strings.TrimSpace(contentType) != "" {
		mt, _, err := mime.ParseMediaType(contentType)
		ok := false
		for _, a := range allowed {
			ok = ok || (err == nil && mt == a)
		}
		if !ok {
			return nil, huma.NewError(http.StatusUnsupportedMediaType, "Content-Type must be one of "+strings.Join(allowed, ", "))
		}
	}
	return domain.DecodePreferenceObject(body)
}

func registerPreferenceRoutes(api huma.API, store domain.Store) {
	const tag = "Preferences"
	nsPath := "/v1/me/preferences/{namespace}"

	huma.Register(api, huma.Operation{
		OperationID: "list-my-preferences",
		Method:      http.MethodGet,
		Path:        "/v1/me/preferences",
		Summary:     "Get all of the caller's preferences",
		Description: "Every namespace the caller has written, in one round trip; each entry is the single-namespace document. " +
			"The ETag is a hash of the sorted (namespace, revision) pairs (\"empty\" when there are none); " +
			"send it in If-None-Match to get 304 when nothing changed. " +
			"Settings are keyed by the OIDC subject, or by the canonical name for API-key and mTLS callers; " +
			"callers only ever see their own.",
		Tags: []string{tag},
	}, func(ctx context.Context, in *PreferencesListInput) (*PreferencesListOutput, error) {
		principal, err := preferencePrincipal(ctx)
		if err != nil {
			return nil, err
		}
		prefs, err := store.ListUserPreferences(ctx, principal)
		if err != nil {
			return nil, mapPreferenceErr(err)
		}
		etag := preferencesSetETag(prefs)
		out := &PreferencesListOutput{Status: http.StatusOK, ETag: `"` + etag + `"`}
		if etagMatches(in.IfNoneMatch, etag) {
			out.Status = http.StatusNotModified
			return out, nil
		}
		resp := &preferencesResponse{Preferences: make(map[string]preferenceDocument, len(prefs))}
		for i := range prefs {
			resp.Preferences[prefs[i].Namespace] = toPreferenceDocument(&prefs[i])
		}
		out.Body = resp
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-my-preference",
		Method:      http.MethodGet,
		Path:        nsPath,
		Summary:     "Get one namespace of the caller's preferences",
		Description: "Returns the namespace with its revision as ETag; send it in If-None-Match to get 304 when unchanged. " +
			"A namespace never written returns value {}, revision 0 and updated_at null.",
		Tags: []string{tag},
	}, func(ctx context.Context, in *PreferenceGetInput) (*PreferenceOutput, error) {
		principal, err := preferencePrincipal(ctx)
		if err != nil {
			return nil, err
		}
		if err := domain.ValidatePreferenceNamespace(in.Namespace); err != nil {
			return nil, mapPreferenceErr(err)
		}
		p, err := store.GetUserPreference(ctx, principal, in.Namespace)
		if errors.Is(err, domain.ErrNotFound) {
			p, err = &domain.UserPreference{Principal: principal, Namespace: in.Namespace, Value: map[string]any{}}, nil
		}
		if err != nil {
			return nil, mapPreferenceErr(err)
		}
		out := preferenceOutput(p)
		if etagMatches(in.IfNoneMatch, strconv.FormatInt(p.Revision, 10)) {
			out.Status, out.Body = http.StatusNotModified, nil
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "patch-my-preference",
		// The body is validated by the handler (merge-patch media type, object, limits).
		SkipValidateBody: true,
		Method:           http.MethodPatch,
		Path:             nsPath,
		Summary:          "Merge-patch one namespace of the caller's preferences",
		Description: "Applies an RFC 7396 JSON merge patch (Content-Type application/merge-patch+json; application/json is accepted too) " +
			"to the stored value in one transaction, so concurrent patches of different keys both survive; null deletes a key. " +
			"Optional If-Match \"N\" returns 412 when the revision moved on. The merged value must be at most 16 KiB (413), " +
			"and a caller may hold at most 64 namespaces (409). Returns the full document and its ETag.",
		Tags: []string{tag},
	}, func(ctx context.Context, in *PreferenceWriteInput) (*PreferenceOutput, error) {
		return writePreference(ctx, store, in, true)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-my-preference",
		// The body is validated by the handler (merge-patch media type, object, limits).
		SkipValidateBody: true,
		Method:           http.MethodPut,
		Path:             nsPath,
		Summary:          "Replace one namespace of the caller's preferences",
		Description: "Replaces the whole value with the JSON object in the body. Optional If-Match \"N\" (\"0\": only if never written) " +
			"returns 412 when stale. Same limits as PATCH. Returns the full document and its ETag.",
		Tags: []string{tag},
	}, func(ctx context.Context, in *PreferenceWriteInput) (*PreferenceOutput, error) {
		return writePreference(ctx, store, in, false)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-my-preference",
		Method:        http.MethodDelete,
		Path:          nsPath,
		Summary:       "Reset one namespace of the caller's preferences",
		Description:   "Resets the namespace to {} (the revision still grows, so old ETags never match again) and frees its slot. Optional If-Match.",
		Tags:          []string{tag},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *PreferenceDeleteInput) (*PreferenceDeleteOutput, error) {
		principal, err := preferencePrincipal(ctx)
		if err != nil {
			return nil, err
		}
		if err := domain.ValidatePreferenceNamespace(in.Namespace); err != nil {
			return nil, mapPreferenceErr(err)
		}
		ifMatch, err := parsePreferenceIfMatch(in.IfMatch)
		if err != nil {
			return nil, err
		}
		if err := store.DeleteUserPreference(ctx, principal, in.Namespace, ifMatch); err != nil {
			return nil, mapPreferenceErr(err)
		}
		return &PreferenceDeleteOutput{Status: http.StatusNoContent}, nil
	})

	documentPreferenceBodies(api, nsPath)
}

func writePreference(ctx context.Context, store domain.Store, in *PreferenceWriteInput, merge bool) (*PreferenceOutput, error) {
	principal, err := preferencePrincipal(ctx)
	if err != nil {
		return nil, err
	}
	if err := domain.ValidatePreferenceNamespace(in.Namespace); err != nil {
		return nil, mapPreferenceErr(err)
	}
	ifMatch, err := parsePreferenceIfMatch(in.IfMatch)
	if err != nil {
		return nil, err
	}
	allowed := []string{"application/json"}
	if merge {
		allowed = []string{mergePatchContentType, "application/json"}
	}
	body, err := decodePreferenceBody(in.ContentType, in.RawBody, allowed...)
	if err != nil {
		return nil, mapPreferenceErr(err)
	}
	p, err := store.UpdateUserPreference(ctx, principal, in.Namespace, ifMatch, func(cur map[string]any) (map[string]any, error) {
		if merge {
			return domain.MergePatch(cur, body), nil
		}
		return body, nil
	})
	if err != nil {
		return nil, mapPreferenceErr(err)
	}
	return preferenceOutput(p), nil
}

// documentPreferenceBodies replaces the binary request bodies huma derives
// from RawBody with JSON object schemas in the OpenAPI document.
func documentPreferenceBodies(api huma.API, path string) {
	item := api.OpenAPI().Paths[path]
	if item == nil {
		return
	}
	object := func() *huma.MediaType {
		return &huma.MediaType{Schema: &huma.Schema{Type: huma.TypeObject, AdditionalProperties: true}}
	}
	if item.Patch != nil && item.Patch.RequestBody != nil {
		item.Patch.RequestBody.Required = true
		item.Patch.RequestBody.Content = map[string]*huma.MediaType{mergePatchContentType: object(), "application/json": object()}
	}
	if item.Put != nil && item.Put.RequestBody != nil {
		item.Put.RequestBody.Required = true
		item.Put.RequestBody.Content = map[string]*huma.MediaType{"application/json": object()}
	}
}
