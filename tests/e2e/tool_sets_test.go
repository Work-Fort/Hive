// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/client"
)

// The way of a build script: apply a set, report its image, and the set's agent
// moves to it. The set then survives an export and import over the API.
func TestToolSets(t *testing.T) {
	nexus := newStubNexus(t)
	h := newHarnessWithOpts(t, harnessOptions{ExtraArgs: []string{"--nexus-url", nexus.URL}})
	ctx := context.Background()
	team, err := h.Client.CreateTeam(ctx, "platform")
	if err != nil {
		t.Fatal(err)
	}
	ws := adminWorkspace(t, h)
	content := `{description: Audio, packages: [{name: ffmpeg-free}], checks: [{name: runs, script: ffmpeg -version}]}`
	if out := runHiveCLI(t, ws, content, "tool-sets", "apply", "media", "--file", "-"); !strings.Contains(out, "media\trevision=1\tpackages=1") {
		t.Errorf("apply = %q", out)
	}
	runHiveCLI(t, ws, "", "agents", "create", "--id", "dev", "--name", "dev", "--team", team.ID, "--runtime", "claude", "--nexus-vm-id", "vm1")
	if out := runHiveCLI(t, ws, "", "agents", "update", "dev", "--tool-set", "media"); !strings.Contains(out, "tool_set=media") {
		t.Errorf("agents update = %q", out)
	}
	report := []string{"tool-sets", "report-image", "media", "--runtime", "adjutant-acp", "--node", "n1", "--image", stubNewImage, "--revision", "1"}
	if out := runHiveCLI(t, ws, "", report...); !strings.Contains(out, "queued\tdev\trp_") {
		t.Errorf("report = %q", out)
	}
	if r := awaitReplacement(t, h.Client, "dev"); r.State != "applied" || r.Source != "tool_set" || r.TargetImage != stubNewImage {
		t.Errorf("replacement = %+v", r)
	}
	if out := runHiveCLI(t, ws, "", report...); !strings.Contains(out, "skipped\tdev\tit runs this image already") {
		t.Errorf("report again = %q", out)
	}
	if out := runHiveCLI(t, ws, "", "tool-sets", "get", "media"); !strings.Contains(out, "adjutant-acp\tnode=n1\t"+stubNewImage+"\trevision=1") {
		t.Errorf("get = %q", out)
	}

	dir := filepath.Join(t.TempDir(), "export")
	if out := runHiveCLI(t, ws, "", "export", dir); !strings.Contains(out, "1 tool sets") {
		t.Errorf("export = %q", out)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "agents", "dev.yaml")); err != nil || !strings.Contains(string(raw), "tool_set: media") {
		t.Errorf("exported agent = %s, %v", raw, err)
	}
	runHiveCLI(t, ws, "", "agents", "update", "dev", "--tool-set", "")
	runHiveCLI(t, ws, "", "tool-sets", "delete", "media")
	runHiveCLI(t, ws, "", "import", dir, "--upsert")
	if a, err := h.Client.GetAgent(ctx, "dev"); err != nil || a.ToolSet != "media" || a.NexusVMID != "vm1" {
		t.Errorf("imported agent = %+v, %v", a, err)
	}
	if ts, err := h.Client.GetToolSet(ctx, "media"); err != nil || ts.Description != "Audio" || ts.Checks[0] != (client.ToolCheck{Name: "runs", Script: "ffmpeg -version"}) || len(ts.Images) != 0 {
		t.Errorf("imported set = %+v, %v", ts, err)
	}
}
