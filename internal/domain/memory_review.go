// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidMemoryMarks is returned when the review marks of a document are
// malformed or set on a document that is not memory.
var ErrInvalidMemoryMarks = errors.New("invalid memory marks")

// MemorySource is a memory document a promoted rule was made from. The source
// is usually deleted after the promotion; its versions stay readable.
type MemorySource struct {
	DocumentID string `json:"document_id"`
	// Level is the memory level the source was at: agent, team or project.
	Level string `json:"level"`
	// OwnerID is the agent, team or project that held the source.
	OwnerID string `json:"owner_id,omitempty"`
}

// MaxMemorySources caps the sources recorded on one document.
const MaxMemorySources = 100

// DocumentMarks changes the review marks of a memory document; nil leaves a
// mark unchanged.
type DocumentMarks struct {
	// GivenBy names the person who gave the rule the document holds; ""
	// clears it.
	GivenBy *string
	// PromotedFrom replaces the documents a promoted rule was made from;
	// empty clears it.
	PromotedFrom *[]MemorySource
	// BaseRevision, unless nil, must be the current revision, as in
	// DocumentUpdate.
	BaseRevision *int
}

// ValidateDocumentMarks checks marks for a document of kind.
func ValidateDocumentMarks(kind DocumentKind, m DocumentMarks) error {
	if !kind.IsMemory() {
		return fmt.Errorf("%w: only memory documents carry review marks", ErrInvalidMemoryMarks)
	}
	if m.GivenBy != nil {
		g := *m.GivenBy
		if strings.TrimSpace(g) != g || len(g) > 200 || strings.ContainsAny(g, "\r\n") {
			return fmt.Errorf("%w: given_by must be a single line of at most 200 characters without surrounding spaces", ErrInvalidMemoryMarks)
		}
	}
	if m.PromotedFrom != nil {
		srcs := *m.PromotedFrom
		if len(srcs) > MaxMemorySources {
			return fmt.Errorf("%w: at most %d sources", ErrInvalidMemoryMarks, MaxMemorySources)
		}
		seen := make(map[string]bool, len(srcs))
		for i, s := range srcs {
			if s.DocumentID == "" {
				return fmt.Errorf("%w: source %d has no document_id", ErrInvalidMemoryMarks, i)
			}
			if seen[s.DocumentID] {
				return fmt.Errorf("%w: source %q is listed twice", ErrInvalidMemoryMarks, s.DocumentID)
			}
			seen[s.DocumentID] = true
			switch s.Level {
			case "agent", "team", "project":
			default:
				return fmt.Errorf("%w: source %q: level must be agent, team or project", ErrInvalidMemoryMarks, s.DocumentID)
			}
			if s.OwnerID == "" {
				return fmt.Errorf("%w: source %q has no owner_id", ErrInvalidMemoryMarks, s.DocumentID)
			}
		}
	}
	return nil
}

// EncodeMemorySources is the stored form of sources: "" for none, else JSON.
func EncodeMemorySources(srcs []MemorySource) (string, error) {
	if len(srcs) == 0 {
		return "", nil
	}
	b, err := json.Marshal(srcs)
	if err != nil {
		return "", fmt.Errorf("encode memory sources: %w", err)
	}
	return string(b), nil
}

// DecodeMemorySources reads sources stored by EncodeMemorySources.
func DecodeMemorySources(s string) ([]MemorySource, error) {
	if s == "" {
		return nil, nil
	}
	var srcs []MemorySource
	if err := json.Unmarshal([]byte(s), &srcs); err != nil {
		return nil, fmt.Errorf("decode memory sources: %w", err)
	}
	return srcs, nil
}
