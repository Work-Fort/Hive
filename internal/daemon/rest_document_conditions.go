// SPDX-License-Identifier: Apache-2.0
package daemon

// Conditional writes of documents and base prompts: the revision is the ETag,
// and a write may name the revision it is based on.

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

func documentETag(rev int) string { return `"` + strconv.Itoa(rev) + `"` }

// documentOutput is the answer with d, whose revision is also in the headers.
func documentOutput(d *domain.Document) *DocumentOutput {
	return &DocumentOutput{ETag: documentETag(d.Revision), Revision: d.Revision, Body: docToResponse(d)}
}

// DeleteDocumentInput is the input of DELETE /v1/documents/{id}.
type DeleteDocumentInput struct {
	ID      string `path:"id" doc:"Resource ID"`
	IfMatch string `header:"If-Match" doc:"Revision the document must still have, as sent in ETag (for example \"12\"); 409 otherwise. Omit to delete in any case"`
}

// documentBase returns the revision a write is based on, from its If-Match
// header and body base_revision, which mean the same; nil when neither is set.
// "*" sets no condition: the document must exist anyway. Call it only after
// the caller was authorized.
func documentBase(ifMatch string, body *int) (*int, error) {
	base, err := parseDocumentIfMatch(ifMatch)
	if err != nil {
		return nil, err
	}
	if body == nil {
		return base, nil
	}
	if *body < 0 {
		return nil, badBaseRevision(*body, "base_revision %d is negative", *body)
	}
	if base != nil && *base != *body {
		return nil, badBaseRevision(*body, "base_revision %d does not match If-Match revision %d", *body, *base)
	}
	return body, nil
}

func badBaseRevision(value int, format string, args ...any) error {
	msg := "invalid_base_revision: " + fmt.Sprintf(format, args...)
	return huma.NewError(http.StatusBadRequest, msg, &huma.ErrorDetail{Message: msg, Location: "body.base_revision", Value: value})
}

// parseDocumentIfMatch reads one revision: "12", W/"12" or a bare 12. Unlike
// a bundles revision, 0 is a condition, which no document meets.
func parseDocumentIfMatch(h string) (*int, error) {
	h = strings.TrimSpace(h)
	if h == "" || h == "*" {
		return nil, nil
	}
	tag := strings.TrimPrefix(h, "W/")
	if unquoted, ok := strings.CutPrefix(tag, `"`); ok {
		if tag, ok = strings.CutSuffix(unquoted, `"`); !ok {
			tag = ""
		}
	} else if tag != h {
		tag = "" // W/ without quotes
	}
	rev, err := strconv.ParseUint(tag, 10, 31)
	if err != nil {
		return nil, badIfMatch(h, `must be one revision as sent in ETag (for example "12")`)
	}
	n := int(rev)
	return &n, nil
}

func badIfMatch(h, why string) error {
	msg := fmt.Sprintf("invalid_if_match: If-Match %q %s", h, why)
	return huma.NewError(http.StatusBadRequest, msg, &huma.ErrorDetail{Message: msg, Location: ifMatchLocation, Value: h})
}

// refuseCreateBase is the 400 of a create that names a base revision: what is
// new, such as a document, has none.
func refuseCreateBase(what, ifMatch string, body *int) error {
	if body != nil {
		return badBaseRevision(*body, "a new %s has no base revision", what)
	}
	if ifMatch != "" {
		return badIfMatch(ifMatch, "is not for creating: a new "+what+" has no revision")
	}
	return nil
}

// documentConflict is the body of a 409 for a base revision that is not
// current, of a document or a base prompt.
type documentConflict struct {
	*huma.ErrorModel
	CurrentRevision int       `json:"current_revision"`
	UpdatedBy       string    `json:"updated_by"`
	Actor           string    `json:"actor"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// mapDocumentConflict also sends the current revision in the headers, as a
// read of the document would.
func mapDocumentConflict(c *domain.DocumentRevisionConflictError) error {
	return conflictAnswer(c, "X-Document-Revision")
}

// mapBasePromptConflict is mapDocumentConflict for a base prompt.
func mapBasePromptConflict(c *domain.BasePromptRevisionConflictError) error {
	return conflictAnswer((*domain.DocumentRevisionConflictError)(c), "X-Base-Prompt-Revision")
}

func conflictAnswer(c *domain.DocumentRevisionConflictError, revisionHeader string) error {
	return huma.ErrorWithHeaders(&documentConflict{
		ErrorModel:      &huma.ErrorModel{Status: http.StatusConflict, Title: http.StatusText(http.StatusConflict), Detail: c.Error()},
		CurrentRevision: c.Current, UpdatedBy: c.UpdatedBy, Actor: c.UpdatedBy, UpdatedAt: c.UpdatedAt.UTC(),
	}, http.Header{
		"Etag":         {documentETag(c.Current)},
		revisionHeader: {strconv.Itoa(c.Current)},
	})
}
