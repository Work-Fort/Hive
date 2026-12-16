// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"strings"
	"testing"
)

func TestParseToolSet(t *testing.T) {
	in, err := parseToolSet([]byte(`
description: Audio and video
packages:
  - name: ffmpeg-free
    source: rpmfusion
binaries:
  - name: tool
    version: "1.10"
    arch:
      amd64: {url: "https://example.com/tool", sha256: abc}
env: {TOOL_HOME: /opt/tool}
checks:
  - name: runs
    script: |
      set -e
      tool --version
`))
	if err != nil {
		t.Fatal(err)
	}
	if in.Description != "Audio and video" || in.Packages[0].Source != "rpmfusion" || in.Binaries[0].Version != "1.10" ||
		in.Binaries[0].Arch["amd64"].SHA256 != "abc" || in.Env["TOOL_HOME"] != "/opt/tool" || in.Checks[0].Script != "set -e\ntool --version\n" {
		t.Errorf("parsed %+v", in)
	}
	if in, err := parseToolSet([]byte(`{"packages":[{"name":"git"}]}`)); err != nil || in.Packages[0].Name != "git" {
		t.Errorf("JSON: %+v, %v", in, err)
	}
	for raw, want := range map[string]string{
		"":                              "empty",
		"run: [make]":                   "unknown field",
		"packages: [{name: a, url: b}]": "unknown field",
		"env: {A: x, A: y}":             "already defined",
		"binaries: [{version: 1.10}]":   "number",
		"- name: git":                   "cannot unmarshal",
	} {
		if _, err := parseToolSet([]byte(raw)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", raw, err, want)
		}
	}
}
