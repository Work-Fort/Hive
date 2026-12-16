// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func validToolSet() *ToolSet {
	dl := ToolDownload{URL: "https://example.com/tool.tar.gz?v=1", SHA256: strings.Repeat("Ab", 32), Path: "./tool-1.0/bin/tool"}
	return &ToolSet{Name: "media", Description: "Audio\nand video", ToolSetContent: ToolSetContent{
		Packages: []ToolPackage{{Name: "ffmpeg-free"}, {Name: "gcc-c++", Source: "rpmfusion-free"}, {Name: "python3.12"}},
		Binaries: []ToolBinary{{Name: "tool", Version: "v1.10", Arch: map[string]ToolDownload{"amd64": dl, "arm64": dl}}},
		Env:      map[string]string{"TOOL_HOME": "/opt/tool", "_x": "", "PATHS": "a b", "OLD_STYLE": "1"},
		Checks:   []ToolCheck{{Name: "runs", Script: "set -e\ntool --version\n"}},
	}}
}

func TestToolSetNormalize(t *testing.T) {
	ts := validToolSet()
	if err := ts.Normalize(); err != nil {
		t.Fatal(err)
	}
	if got := ts.Binaries[0].Arch["amd64"].SHA256; got != strings.Repeat("ab", 32) {
		t.Errorf("sha256 = %s", got)
	}
	ts.Binaries[0].Arch = map[string]ToolDownload{"arm64": {URL: "https://example.com/tool", SHA256: strings.Repeat("0", 64)}}
	if err := ts.Normalize(); err != nil {
		t.Errorf("one arch and no path: %v", err)
	}
	if err := (&ToolSet{Name: "empty"}).Normalize(); err != nil {
		t.Errorf("empty set: %v", err)
	}

	bad := map[string]func(ts *ToolSet){}
	for _, v := range []string{"", "Media", "-media", "a/b", "a b", strings.Repeat("a", 65)} {
		bad["name "+v] = func(ts *ToolSet) { ts.Name = v }
	}
	for _, v := range []string{"", "-y", "--nogpgcheck", "/tmp/x", "./x", "a/b", "https://example.com/x", "@group", "a b", "a;b", "a\nb", "x.rpm", "x.RPM", "a*"} {
		bad["package "+v] = func(ts *ToolSet) { ts.Packages[0].Name = v }
	}
	for _, v := range []string{"Fusion", "https://example.com", "a b", "-x"} {
		bad["source "+v] = func(ts *ToolSet) { ts.Packages[0].Source = v }
	}
	for _, v := range []string{"", "-x", "../x", "a/b", "a b"} {
		bad["binary "+v] = func(ts *ToolSet) { ts.Binaries[0].Name = v }
		bad["version "+v] = func(ts *ToolSet) { ts.Binaries[0].Version = v }
		bad["check "+v] = func(ts *ToolSet) { ts.Checks[0].Name = v }
	}
	download := func(change func(d *ToolDownload)) func(ts *ToolSet) {
		return func(ts *ToolSet) {
			d := ts.Binaries[0].Arch["arm64"]
			change(&d)
			ts.Binaries[0].Arch["arm64"] = d
		}
	}
	for _, v := range []string{"", "http://example.com/x", "https://user:pw@example.com/x", "https://user@example.com/x", "https://", "https:///x",
		"https:x", "file:///x", "ftp://example.com/x", "example.com/x", "https://example.com/a b", "https://example.com/\n"} {
		bad["url "+v] = download(func(d *ToolDownload) { d.URL = v })
	}
	for _, v := range []string{"", "abc", strings.Repeat("g", 64), strings.Repeat("0", 63), strings.Repeat("0", 65), strings.Repeat("0", 64) + "\n"} {
		bad["sha256 "+v] = download(func(d *ToolDownload) { d.SHA256 = v })
	}
	for _, v := range []string{"/bin/x", "..", "../x", "a/../../x", "a/..", "-x", "a\nb", `..\x`} {
		bad["path "+v] = download(func(d *ToolDownload) { d.Path = v })
	}
	for _, v := range []string{"", "1A", "A-B", "A B", "A=B", "PATH", "LD_PRELOAD", "LD_LIBRARY_PATH", "ADJUTANT_AGENT_NAME", "HIVE_TOKEN"} {
		bad["env "+v] = func(ts *ToolSet) { ts.Env[v] = "x" }
	}
	for name, change := range map[string]func(ts *ToolSet){
		"description":       func(ts *ToolSet) { ts.Description = strings.Repeat("x", 3000) },
		"arch":              func(ts *ToolSet) { ts.Binaries[0].Arch["x86_64"] = ts.Binaries[0].Arch["amd64"] },
		"no arch":           func(ts *ToolSet) { ts.Binaries[0].Arch = nil },
		"env value":         func(ts *ToolSet) { ts.Env["A"] = "a\nb" },
		"long env value":    func(ts *ToolSet) { ts.Env["A"] = strings.Repeat("x", 3000) },
		"empty script":      func(ts *ToolSet) { ts.Checks[0].Script = " \n" },
		"NUL in script":     func(ts *ToolSet) { ts.Checks[0].Script = "a\x00" },
		"long script":       func(ts *ToolSet) { ts.Checks[0].Script = strings.Repeat("x", maxToolSetScript+1) },
		"duplicate package": func(ts *ToolSet) { ts.Packages[1].Name = ts.Packages[0].Name },
		"duplicate binary":  func(ts *ToolSet) { ts.Binaries = append(ts.Binaries, ts.Binaries[0]) },
		"duplicate check":   func(ts *ToolSet) { ts.Checks = append(ts.Checks, ts.Checks[0]) },
		"too many": func(ts *ToolSet) {
			for i := range maxToolSetEntries {
				ts.Packages = append(ts.Packages, ToolPackage{Name: fmt.Sprintf("p%d", i)})
			}
		},
		"too large": func(ts *ToolSet) {
			for i := range 20 {
				ts.Checks = append(ts.Checks, ToolCheck{Name: fmt.Sprintf("c%d", i), Script: strings.Repeat("x", maxToolSetScript)})
			}
		},
	} {
		bad[name] = change
	}
	for name, change := range bad {
		ts := validToolSet()
		change(ts)
		if err := ts.Normalize(); !errors.Is(err, ErrInvalidToolSet) {
			t.Errorf("%q: err = %v", name, err)
		} else if strings.Contains(err.Error(), "user:pw") {
			t.Errorf("%q: the error repeats the password", name)
		}
	}
}
