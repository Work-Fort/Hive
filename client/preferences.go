// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Preference is one namespace of the caller's own settings. Revision is 0
// and UpdatedAt nil for a namespace that was never written; Revision is also
// the ETag.
type Preference struct {
	Namespace string                     `json:"namespace"`
	Value     map[string]json.RawMessage `json:"value"`
	Revision  int64                      `json:"revision"`
	UpdatedAt *time.Time                 `json:"updated_at"`
}

// Preferences holds every namespace the caller has written, by name.
// ETag is the server's opaque version of the whole set (a hash of the
// sorted namespace/revision pairs, taken from the ETag response header,
// unquoted): pass it to ListPreferences to get ErrNotModified when nothing
// changed.
type Preferences struct {
	ETag        string                `json:"-"`
	Preferences map[string]Preference `json:"preferences"`
}

// PreferenceWriteOptions makes a write conditional.
type PreferenceWriteOptions struct {
	// IfMatch, when set, is the revision the caller last saw (0: never
	// written); the write fails with ErrPreconditionFailed when it is stale.
	IfMatch *int64
}

func preferencePath(namespace string) string {
	return "/v1/me/preferences/" + url.PathEscape(namespace)
}

func (o PreferenceWriteOptions) header(contentType string) http.Header {
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	if o.IfMatch != nil {
		h.Set("If-Match", `"`+strconv.FormatInt(*o.IfMatch, 10)+`"`)
	}
	return h
}

// ListPreferences returns all of the caller's namespaces in one call. With
// a non-empty ifNoneMatch (the ETag of an earlier result) it returns
// ErrNotModified when the set is unchanged.
func (c *Client) ListPreferences(ctx context.Context, ifNoneMatch string) (*Preferences, error) {
	h := http.Header{}
	if ifNoneMatch != "" {
		h.Set("If-None-Match", `"`+ifNoneMatch+`"`)
	}
	var out Preferences
	resp, err := c.doWithHeaders(ctx, http.MethodGet, "/v1/me/preferences", h, nil, &out)
	if err != nil {
		return nil, err
	}
	out.ETag = strings.Trim(strings.TrimPrefix(resp.Get("ETag"), "W/"), `"`)
	if out.Preferences == nil {
		out.Preferences = map[string]Preference{}
	}
	for ns, p := range out.Preferences {
		if p.Namespace == "" {
			p.Namespace = ns
			out.Preferences[ns] = p
		}
	}
	return &out, nil
}

// GetPreference returns one namespace. With ifNoneMatch (a revision the
// caller already has, or a negative value for none) it returns
// ErrNotModified when that revision is still current.
func (c *Client) GetPreference(ctx context.Context, namespace string, ifNoneMatch int64) (*Preference, error) {
	h := http.Header{}
	if ifNoneMatch >= 0 {
		h.Set("If-None-Match", `"`+strconv.FormatInt(ifNoneMatch, 10)+`"`)
	}
	var out Preference
	if err := c.doWithHeader(ctx, http.MethodGet, preferencePath(namespace), h, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PatchPreference applies an RFC 7396 JSON merge patch (a JSON object; null
// members delete keys) to one namespace and returns the result.
func (c *Client) PatchPreference(ctx context.Context, namespace string, patch json.RawMessage, opts PreferenceWriteOptions) (*Preference, error) {
	var out Preference
	if err := c.doWithHeader(ctx, http.MethodPatch, preferencePath(namespace),
		opts.header("application/merge-patch+json"), patch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PutPreference replaces the value of one namespace with a JSON object.
func (c *Client) PutPreference(ctx context.Context, namespace string, value json.RawMessage, opts PreferenceWriteOptions) (*Preference, error) {
	var out Preference
	if err := c.doWithHeader(ctx, http.MethodPut, preferencePath(namespace), opts.header("application/json"), value, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ResetPreference resets one namespace to {}.
func (c *Client) ResetPreference(ctx context.Context, namespace string, opts PreferenceWriteOptions) error {
	return c.doWithHeader(ctx, http.MethodDelete, preferencePath(namespace), opts.header(""), nil, nil)
}
