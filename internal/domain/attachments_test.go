// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeAttachmentFilename(t *testing.T) {
	for in, want := range map[string]string{
		"a.txt":              "a.txt",
		"/etc/passwd":        "passwd",
		"../../x.sh":         "x.sh",
		`C:\Users\me\r.pdf`:  "r.pdf",
		" spaced name.md ":   "spaced name.md",
		"résumé 日本.pdf":      "résumé 日本.pdf",
		".hidden":            ".hidden",
		"":                   "",
		"  ":                 "",
		".":                  "",
		"..":                 "",
		"dir/":               "",
		"a/..":               "",
		"a\nb":               "",
		"a\x00.txt":          "",
		"a\u0085b":           "",
		"dir\r\n/a.txt":      "",
		string([]byte{0xff}): "",
	} {
		got, err := SanitizeAttachmentFilename(in)
		if got != want || (want == "") != errors.Is(err, ErrInvalidAttachment) {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{strings.Repeat("é", 200) + ".tar", strings.Repeat("a", 300), "a." + strings.Repeat("x", 300)} {
		got, err := SanitizeAttachmentFilename(in)
		if err != nil || len(got) > 255 || len(got) < 253 || !utf8.ValidString(got) || (strings.HasSuffix(in, ".tar") && !strings.HasSuffix(got, ".tar")) {
			t.Errorf("long name = %q (%d bytes), %v", got, len(got), err)
		}
	}
}

func TestAttachmentContentType(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n"
	for _, c := range []struct{ given, name, data, want string }{
		{"", "a.bin", png, "image/png"},
		{"application/octet-stream", "a", png, "image/png"},
		{"text/x-custom", "a.png", png, "text/x-custom"},
		{"", "a.md", "# hi", "text/markdown; charset=utf-8"},
		{"", "a.svg", `<?xml version="1.0"?><svg/>`, "image/svg+xml"},
		{"", "a.JSON", "{}", "application/json"},
		{"", "a.nope", "hi", "text/plain; charset=utf-8"},
		{"", "a.md", "\x00\x01\x02", "application/octet-stream"},
		{"", "a.png", "<html><body>", "text/html; charset=utf-8"},
		{"nonsense", "a", "x", ""},
		{"text/plain\r\nX-Evil: 1", "a", "x", ""},
		{"text/" + strings.Repeat("a", 300), "a", "x", ""},
	} {
		got, err := attachmentContentType(c.given, c.name, []byte(c.data))
		if got != c.want || (c.want == "") != errors.Is(err, ErrInvalidAttachment) {
			t.Errorf("%q %q = %q, %v; want %q", c.given, c.name, got, err, c.want)
		}
	}
}
