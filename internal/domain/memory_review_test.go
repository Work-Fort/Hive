// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"slices"
	"testing"
)

func TestValidateDocumentMarks(t *testing.T) {
	str := func(s string) *string { return &s }
	srcs := func(s ...MemorySource) *[]MemorySource { return &s }
	ok := MemorySource{DocumentID: "doc_1", Level: "agent", OwnerID: "ag_1"}
	cases := []struct {
		name  string
		kind  DocumentKind
		marks DocumentMarks
		valid bool
	}{
		{"given by", DocumentKindTeamMemory, DocumentMarks{GivenBy: str("kaz")}, true},
		{"clear", DocumentKindOrgMemory, DocumentMarks{GivenBy: str(""), PromotedFrom: srcs()}, true},
		{"sources", DocumentKindProjectMemory, DocumentMarks{PromotedFrom: srcs(ok, MemorySource{DocumentID: "doc_2", Level: "team", OwnerID: "tm_1"})}, true},
		{"role document", DocumentKindRole, DocumentMarks{GivenBy: str("kaz")}, false},
		{"padded name", DocumentKindMemory, DocumentMarks{GivenBy: str("kaz ")}, false},
		{"multi-line name", DocumentKindMemory, DocumentMarks{GivenBy: str("a\nb")}, false},
		{"org source", DocumentKindOrgMemory, DocumentMarks{PromotedFrom: srcs(MemorySource{DocumentID: "d", Level: "org", OwnerID: "x"})}, false},
		{"no owner", DocumentKindOrgMemory, DocumentMarks{PromotedFrom: srcs(MemorySource{DocumentID: "d", Level: "team"})}, false},
		{"no id", DocumentKindOrgMemory, DocumentMarks{PromotedFrom: srcs(MemorySource{Level: "team", OwnerID: "x"})}, false},
		{"duplicate", DocumentKindOrgMemory, DocumentMarks{PromotedFrom: srcs(ok, ok)}, false},
	}
	for _, c := range cases {
		err := ValidateDocumentMarks(c.kind, c.marks)
		if (err == nil) != c.valid || (err != nil && !errors.Is(err, ErrInvalidMemoryMarks)) {
			t.Errorf("%s: err = %v, want valid %v", c.name, err, c.valid)
		}
	}
}

func TestMemorySourcesRoundTrip(t *testing.T) {
	if s, err := EncodeMemorySources(nil); err != nil || s != "" {
		t.Fatalf("encode nil = %q, %v", s, err)
	}
	in := []MemorySource{{DocumentID: "doc_1", Level: "agent", OwnerID: "ag_1"}}
	s, err := EncodeMemorySources(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := DecodeMemorySources(s)
	if err != nil || !slices.Equal(out, in) {
		t.Fatalf("round trip = %v, %v", out, err)
	}
	if out, err := DecodeMemorySources(""); err != nil || out != nil {
		t.Fatalf("decode empty = %v, %v", out, err)
	}
}
