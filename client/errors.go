// SPDX-License-Identifier: Apache-2.0
package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Sentinel errors for common HTTP status codes. Use errors.Is to check.
var (
	// ErrBadRequest is returned when the server responds with 400.
	ErrBadRequest = errors.New("bad request")

	// ErrUnauthorized is returned when the server responds with 401.
	ErrUnauthorized = errors.New("unauthorized")

	// ErrForbidden is returned when the server responds with 403.
	ErrForbidden = errors.New("forbidden")

	// ErrNotFound is returned when the server responds with 404.
	ErrNotFound = errors.New("not found")

	// ErrConflict is returned when the server responds with 409.
	ErrConflict = errors.New("conflict")

	// ErrNotModified is returned by conditional reads when the caller's ETag
	// is still current.
	ErrNotModified = errors.New("not modified")

	// ErrPreconditionFailed is returned when the server responds with 412
	// (a stale If-Match).
	ErrPreconditionFailed = errors.New("precondition failed")

	// ErrTooLarge is returned when the server responds with 413.
	ErrTooLarge = errors.New("request entity too large")

	// ErrUnprocessable is returned when the server responds with 422.
	ErrUnprocessable = errors.New("unprocessable entity")

	// ErrNexusUnreachable is returned when DeleteAgent couldn't reach Nexus.
	// ForceDelete deletes the agent anyway.
	ErrNexusUnreachable = errors.New("nexus unreachable")
)

// APIError is returned for any non-2xx HTTP response. It carries the HTTP
// status code and the error message decoded from the server's JSON body.
type APIError struct {
	StatusCode int
	Message    string
	conflict   *DocumentConflictError
	// sentinel wraps one of the package-level sentinel errors when the status
	// code matches a known value.
	sentinel error
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("hive api error %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("hive api error %d", e.StatusCode)
}

// Unwrap allows errors.Is to match sentinel errors.
func (e *APIError) Unwrap() error { return e.sentinel }

// DocumentConflictError is the ErrConflict of a conditional document or base
// prompt write (WithBaseRevision, IfDocumentRevision,
// UpdateBasePromptRequest.BaseRevision) whose revision is no longer current.
// Nothing was changed. errors.As also finds its *APIError.
type DocumentConflictError struct {
	// CurrentRevision is the current revision, and UpdatedBy and
	// UpdatedAt are who made it and when.
	CurrentRevision int
	UpdatedBy       string
	UpdatedAt       time.Time
	api             *APIError
}

func (e *DocumentConflictError) Error() string { return e.api.Error() }

func (e *DocumentConflictError) Unwrap() error { return e.api }

// decodeAPIError reads the response body and returns an *APIError. It maps
// known status codes to sentinel errors via Unwrap.
//
// It handles three error response formats:
//   - Legacy:  {"error": "message"}
//   - Huma/RFC 9457: {"status": 404, "title": "Not Found", "detail": "message"}
//   - workfort.common.v1.ProvisioningError: {"code": "...", "message": "message"}
func decodeAPIError(resp *http.Response) *APIError {
	var body struct {
		Error   string `json:"error"`   // legacy format
		Detail  string `json:"detail"`  // Huma / RFC 9457 format
		Message string `json:"message"` // ProvisioningError
		Code    string `json:"code"`
		// Of a document or base prompt conflict.
		CurrentRevision *int      `json:"current_revision"`
		UpdatedBy       string    `json:"updated_by"`
		UpdatedAt       time.Time `json:"updated_at"`
	}
	// Best-effort decode; ignore errors (body may be empty or non-JSON).
	json.NewDecoder(resp.Body).Decode(&body) //nolint:errcheck

	msg := body.Error
	if msg == "" {
		msg = body.Detail
	}
	if msg == "" {
		msg = body.Message
	}

	ae := &APIError{StatusCode: resp.StatusCode, Message: msg}
	switch resp.StatusCode {
	case http.StatusNotModified:
		ae.sentinel = ErrNotModified
	case http.StatusBadRequest:
		ae.sentinel = ErrBadRequest
	case http.StatusUnauthorized:
		ae.sentinel = ErrUnauthorized
	case http.StatusForbidden:
		ae.sentinel = ErrForbidden
	case http.StatusNotFound:
		ae.sentinel = ErrNotFound
	case http.StatusConflict:
		ae.sentinel = ErrConflict
		if body.CurrentRevision != nil {
			ae.conflict = &DocumentConflictError{CurrentRevision: *body.CurrentRevision, UpdatedBy: body.UpdatedBy, UpdatedAt: body.UpdatedAt, api: ae}
		}
	case http.StatusPreconditionFailed:
		ae.sentinel = ErrPreconditionFailed
	case http.StatusRequestEntityTooLarge:
		ae.sentinel = ErrTooLarge
	case http.StatusUnprocessableEntity:
		ae.sentinel = ErrUnprocessable
	}
	if body.Code == "nexus_unreachable" {
		ae.sentinel = ErrNexusUnreachable
	}
	return ae
}
