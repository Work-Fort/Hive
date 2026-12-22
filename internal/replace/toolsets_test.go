// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

const (
	mediaV1     = "localhost/adjutant-acp-tools:media-1"
	mediaV2     = "localhost/adjutant-acp-tools:media-2"
	mediaOpenAI = "localhost/adjutant-openai-tools:media-1"
)

// toolSetTest has an ACP agent with the tool set media, for which nothing is
// reported yet. Reports only queue; the test runs the worker.
func toolSetTest(t *testing.T, fn func(t *testing.T, e *env)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.useToolSet()
		fn(t, e)
	})
}

func (e *env) useToolSet() {
	e.t.Helper()
	if err := e.store.PutToolSet(context.Background(), &domain.ToolSet{Name: "media"}); err != nil {
		e.t.Fatal(err)
	}
	e.setToolSet("media")
	e.prof.Runtime = "adjutant-acp"
	e.vms.images = append(e.vms.images, mediaV1, mediaV2, mediaOpenAI)
}

func (e *env) setToolSet(name string) {
	e.t.Helper()
	e.agent.ToolSet = name
	if err := e.store.UpdateAgent(context.Background(), e.agent); err != nil {
		e.t.Fatal(err)
	}
}

func report(image string) *domain.ToolSetImage {
	runtime := "adjutant-acp"
	if image == mediaOpenAI {
		runtime = "adjutant-openai"
	}
	return &domain.ToolSetImage{ToolSet: "media", SetRevision: 1, Runtime: runtime, NodeID: "node-1", Image: image, ReportedBy: "builder"}
}

// report returns "queued", or why agent dev was skipped.
func (e *env) report(image string) string {
	e.t.Helper()
	queued, skipped, err := e.svc.ReportImage(context.Background(), report(image), "")
	if err != nil || len(queued)+len(skipped) != 1 {
		e.t.Fatalf("report %s: queued %v, skipped %v, %v", image, queued, skipped, err)
	}
	if len(queued) == 1 {
		return "queued"
	}
	return skipped[0].Reason
}

func (e *env) reported(image, want string) {
	e.t.Helper()
	if got := e.report(image); !strings.Contains(got, want) {
		e.t.Errorf("report %s = %q, want %q", image, got, want)
	}
}

// markedFailed checks whether any report of image is marked as failed.
func (e *env) markedFailed(image string, want bool) {
	e.t.Helper()
	list, err := e.store.ListToolSetImages(context.Background(), "", image)
	if err != nil {
		e.t.Fatal(err)
	}
	if got := slices.ContainsFunc(list, func(i *domain.ToolSetImage) bool { return i.Failed != "" }); got != want {
		e.t.Errorf("%s marked as failed = %t, want %t", image, got, want)
	}
}

func TestToolSet_ReportedImage(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		// Without a report nothing changes.
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "start")

		e.vms.calls = nil
		e.reported(mediaV1, "queued")
		if r := e.finished(domain.ReplacementApplied, ""); r.Source != domain.ReplacementSourceToolSet || r.Actor != "builder" || r.PrevImage != acpImage || r.TargetImage != mediaV1 {
			t.Errorf("replacement = %+v", r)
		}
		e.calls("drain", "stop", "image "+mediaV1, "start")

		// The same report again has nothing to do, a Replace restarts in place.
		e.vms.calls = nil
		e.reported(mediaV1, "runs this image already")
		e.calls()
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "start")

		// A newer one, and back to the older one.
		e.reported(mediaV2, "queued")
		e.finished(domain.ReplacementApplied, "")
		e.config(mediaV2, oldSecret, false)
		e.reported(mediaV1, "queued")
		e.finished(domain.ReplacementApplied, "")
		e.config(mediaV1, oldSecret, false)
	})
}

// Without a report, Replace and the generic images work as without a set.
func TestToolSet_NoReport(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		e.prof.Runtime = "adjutant-openai"
		other := report(mediaOpenAI)
		other.NodeID = "node-2"
		if err := e.store.AddToolSetImage(context.Background(), other); err != nil {
			t.Fatal(err)
		}
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.config(openaiImage, newSecret, true) // not the image on the other node
	})
}

func TestToolSet_PendingReplacement(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		// One pending replacement covers both reports and takes the last image.
		e.reported(mediaV2, "queued")
		e.reported(mediaV1, "queued")
		e.finished(domain.ReplacementApplied, "")
		e.config(mediaV1, oldSecret, false)
		if list, _ := e.store.ListAgentReplacements(ctx, "dev", 10); len(list) != 1 {
			t.Errorf("%d replacements", len(list))
		}

		// It ends without a restart when the agent got the image meanwhile.
		e.reported(mediaV2, "queued")
		e.vms.vm.Image, e.vms.calls = mediaV2, nil
		e.finished(domain.ReplacementApplied, "")
		e.calls()

		// A manual request on top still restarts the agent.
		e.reported(mediaV1, "queued")
		e.vms.vm.Image = mediaV1
		e.request(domain.ReplacementSourceManual)
		if r := e.finished(domain.ReplacementApplied, ""); r.Source != domain.ReplacementSourceManual {
			t.Errorf("replacement = %+v", r)
		}
		e.calls("drain", "stop", "start")

		// A report of the image it runs still counts while it may be leaving it.
		e.reported(mediaV2, "queued")
		e.reported(mediaV1, "queued")
		e.vms.calls = nil
		e.finished(domain.ReplacementApplied, "")
		e.calls()
		e.config(mediaV1, oldSecret, false)
	})
}

func TestToolSet_RuntimeChange(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		e.reported(mediaV1, "queued")
		e.finished(domain.ReplacementApplied, "")
		e.prof.Runtime = "adjutant-openai"

		// No other image is known to have the same tools.
		e.vms.calls = nil
		e.request(domain.ReplacementSourceProfile)
		e.finished(domain.ReplacementFailed, `no image of tool set "media" is reported for runtime "adjutant-openai"`)
		e.calls()

		e.reported(mediaV2, `its runtime is "adjutant-openai"`)
		e.reported(mediaOpenAI, "queued")
		e.finished(domain.ReplacementApplied, "")
		e.config(mediaOpenAI, newSecret, true)
	})
}

func TestToolSet_Cleared(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		e.reported(mediaV1, "queued")
		e.finished(domain.ReplacementApplied, "")
		e.setToolSet("")
		e.vms.calls = nil
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementFailed, "an operator must set a generic image")
		e.calls()
		e.vms.vm.Image = acpImage
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
	})
}

// An agent on an image of its set is never "not listed", even if none is current.
func TestToolSet_OlderImageIsKnown(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		e.reported(mediaV1, "queued")
		e.finished(domain.ReplacementApplied, "")
		if _, err := e.store.FailToolSetImage(context.Background(), mediaV1, "broken", "broken"); err != nil {
			t.Fatal(err)
		}
		e.vms.calls = nil
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "start")
	})
}

func TestToolSet_ReportRefused(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		refused := func(i *domain.ToolSetImage, want error) {
			t.Helper()
			if _, _, err := e.svc.ReportImage(ctx, i, ""); !errors.Is(err, want) {
				t.Errorf("report %+v: err = %v, want %v", i, err, want)
			}
		}
		refused(report("localhost/missing:1"), ErrImageNotOnNode)
		refused(report(acpImage), ErrImageListed)
		i := report(mediaV1)
		i.NodeID = "node-9" // the fake Nexus does not answer for it
		refused(i, ErrNexus)
		i = report(mediaV1)
		i.ToolSet = "nope"
		refused(i, domain.ErrNotFound)
		if _, _, err := (*Service)(nil).ReportImage(ctx, report(mediaV1), ""); !errors.Is(err, ErrDisabled) {
			t.Errorf("without Nexus err = %v", err)
		}
		if list, _ := e.store.ListToolSetImages(ctx, "", ""); len(list) != 0 {
			t.Errorf("refused reports were stored: %v", list)
		}
	})
}

// addAgent adds an agent with the tool set that runs on VM vm-<id>.
func (e *env) addAgent(vms cluster, id string) *fakeVMs {
	e.t.Helper()
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: id, Name: id, TeamID: "tm", NexusVMID: "vm-" + id, ToolSet: "media"}); err != nil {
		e.t.Fatal(err)
	}
	f := &fakeVMs{vm: e.vms.vm, container: true, drain: "running", ready: true, rev: 4, bootRev: 5, fail: map[string]error{}, brokenBoot: e.vms.brokenBoot}
	f.vm.ID, f.vm.Env = "vm-"+id, map[string]string{AgentNameEnv: id, FlowHoldTargetEnv: "agent:" + id}
	vms["vm-"+id] = f
	return f
}

// One agent finds out that an image is bad; the others are left alone.
func TestToolSet_BadImage(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		vms := cluster{"vm1": e.vms}
		e.svc.VMs = vms
		others := []*fakeVMs{e.addAgent(vms, "dev2"), e.addAgent(vms, "dev3")}
		e.addAgent(vms, "unreachable").fail["get"] = errors.New("connection refused")
		e.addAgent(vms, "elsewhere").vm.NodeID = "node-2"
		roll := func(image string, wantQueued int) {
			t.Helper()
			queued, skipped, err := e.svc.ReportImage(ctx, report(image), "")
			if err != nil || len(queued) != wantQueued || len(queued)+len(skipped) != 5 {
				t.Fatalf("report %s: queued %v, skipped %v, %v", image, queued, skipped, err)
			}
			e.svc.RunPending(ctx)
		}
		roll(mediaV1, 3)
		e.vms.brokenBoot[mediaV2] = true // shared by all
		for _, f := range others {
			f.calls = nil
		}
		failures := 0
		e.svc.OnFailed(func() { failures++ })
		roll(mediaV2, 3)
		if failures != 3 { // rolled back, and two that never started
			t.Errorf("OnFailed ran %d times, want 3", failures)
		}
		e.markedFailed(mediaV2, true)
		e.config(mediaV1, oldSecret, false)
		if r := e.latest(); r.State != domain.ReplacementFailed || !strings.Contains(r.Error, "credential folder") || !strings.Contains(r.Error, "returned to its previous") {
			t.Errorf("first agent = %+v", r)
		}
		for i, id := range []string{"dev2", "dev3"} {
			list, err := e.store.ListAgentReplacements(ctx, id, 1)
			if err != nil || list[0].State != domain.ReplacementFailed || !strings.HasPrefix(list[0].Error, "Not started: image "+mediaV2+" failed on agent dev.") ||
				!strings.Contains(list[0].Error, "credential folder") {
				t.Errorf("%s = %+v, %v", id, list[0], err)
			}
			if len(others[i].calls) != 0 || others[i].vm.Image != mediaV1 {
				t.Errorf("%s was touched: %v", id, others[i].calls)
			}
			if _, err := e.store.GetReplacementLock(ctx, id); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("%s: lock: %v", id, err)
			}
		}

		// The previous image is current again.
		e.vms.calls = nil
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "start")

		// Reporting it again is a retry.
		delete(e.vms.brokenBoot, mediaV2)
		roll(mediaV2, 3)
		for id, f := range vms {
			if want := map[bool]string{true: mediaV2, false: acpImage}[f.fail["get"] == nil && f.vm.NodeID == "node-1"]; f.vm.Image != want {
				t.Errorf("%s runs %s, want %s", id, f.vm.Image, want)
			}
		}
	})
}

// Only failures after the change say something about the image.
func TestToolSet_WhichFailuresMarkTheImage(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup  func(f *fakeVMs)
		want   string
		failed bool
	}{
		"drain timeout":       {func(f *fakeVMs) { f.polls = -1 }, "did not become idle", false},
		"not on node":         {func(f *fakeVMs) { f.images = []string{acpImage} }, "is not on node", false},
		"Nexus unreachable":   {func(f *fakeVMs) { f.fail["image "+mediaV1] = errors.New("connection refused") }, "could not be updated", false},
		"rejected by Nexus":   {func(f *fakeVMs) { f.fail["image "+mediaV1] = errState }, "could not be updated", true},
		"start":               {func(f *fakeVMs) { f.fail["start"], f.failTimes["start"] = errState, 3 }, "could not be started", true},
		"not ready":           {func(f *fakeVMs) { f.bootRev = 4 }, "was not ready", true},
		"broken after change": {func(f *fakeVMs) { f.brokenBoot[mediaV1] = true }, "credential folder", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			toolSetTest(t, func(t *testing.T, e *env) {
				e.reported(mediaV1, "queued")
				tc.setup(e.vms)
				e.finished(domain.ReplacementFailed, tc.want)
				e.config(acpImage, oldSecret, false)
				e.markedFailed(mediaV1, tc.failed)
			})
		})
	}
}

// Nexus would delete the container before it noticed the missing image.
func TestToolSet_ImageGoneAfterStop(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			t.Parallel()
			toolSetTest(t, func(t *testing.T, e *env) {
				e.reported(mediaV1, "queued")
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				e.vms.hook = func(op string) {
					if op == "stop" {
						e.set(func(f *fakeVMs) { f.images = []string{acpImage} })
					}
					if restart && op == "get" && e.latest().State == domain.ReplacementStopping && e.vms.vm.Draining {
						cancel()
					}
				}
				e.svc.RunPending(ctx)
				e.finished(domain.ReplacementFailed, "no longer on the node")
				e.calls("drain", "stop", "image "+acpImage, "start")
				e.config(acpImage, oldSecret, false)
				e.markedFailed(mediaV1, false)
			})
		})
	}
}

// Hive is stopped at every Nexus call of a rollout.
func TestToolSet_ResumesAfterCrash(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"drain", "status", "get", "stop", "image " + mediaV1, "start"} {
		for nth := 1; nth <= 4; nth++ {
			for _, broken := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/broken=%t", strings.Fields(op)[0], nth, broken), func(t *testing.T) {
					t.Parallel()
					toolSetTest(t, func(t *testing.T, e *env) {
						e.reported(mediaV1, "queued")
						e.vms.brokenBoot[mediaV1] = broken
						ctx, cancel := context.WithCancel(context.Background())
						defer cancel()
						seen := 0
						e.vms.hook = func(got string) {
							if got == op {
								if seen++; seen == nth {
									cancel()
								}
							}
						}
						e.svc.RunPending(ctx)
						e.vms.hook = nil
						e.svc = New(e.svc.Config)
						if broken {
							e.finished(domain.ReplacementFailed, "credential folder")
							e.config(acpImage, oldSecret, false)
						} else {
							e.finished(domain.ReplacementApplied, "")
							e.config(mediaV1, oldSecret, false)
						}
						e.markedFailed(mediaV1, broken)
					})
				})
			}
		}
	}
}

// Switching on cannot roll back, so it keeps a working image and leaves the
// newer one to a replacement.
func TestToolSet_SwitchOn(t *testing.T) {
	t.Parallel()
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("failed=%t", failed), func(t *testing.T) {
			t.Parallel()
			switchTest(t, func(t *testing.T, e *env) {
				e.useToolSet()
				e.reported(mediaV1, "queued")
				time.Sleep(time.Hour)
				e.config(mediaV1, oldSecret, false)
				e.switchTo(false, false)
				e.await(time.Hour, domain.SwitchOff, "")
				e.reported(mediaV2, "switched off")
				if failed {
					if _, err := e.store.FailToolSetImage(context.Background(), mediaV1, "broken", "broken"); err != nil {
						t.Fatal(err)
					}
				}
				e.vms.calls = nil
				e.switchTo(true, false)
				time.Sleep(time.Hour)
				e.await(0, domain.SwitchOn, "")
				e.config(mediaV2, oldSecret, false)
				if failed {
					e.calls("image "+mediaV2, "start")
					return
				}
				e.calls("start", "drain", "stop", "image "+mediaV2, "start")
				if r := e.latest(); r.Source != domain.ReplacementSourceToolSet || r.State != domain.ReplacementApplied || r.PrevImage != mediaV1 || r.Actor != "kim" {
					t.Errorf("follow-up = %+v", r)
				}
			})
		})
	}
}

// The report skipped the agent, because it was about to be switched off.
func TestToolSet_SwitchOffCancelled(t *testing.T) {
	t.Parallel()
	switchTest(t, func(t *testing.T, e *env) {
		e.useToolSet()
		e.vms.polls = -1
		e.switchTo(false, false)
		e.await(time.Hour, domain.SwitchDraining, "")
		e.reported(mediaV1, "switched off")
		e.set(func(f *fakeVMs) { f.polls = 2 })
		e.switchTo(true, false)
		time.Sleep(time.Hour)
		e.await(0, domain.SwitchOn, "")
		e.config(mediaV1, oldSecret, false)
	})
}

// A cleared set could not be started again, so the agent is not stopped.
func TestToolSet_SwitchOffWithClearedSet(t *testing.T) {
	t.Parallel()
	switchTest(t, func(t *testing.T, e *env) {
		e.useToolSet()
		e.reported(mediaV1, "queued")
		time.Sleep(time.Hour)
		e.setToolSet("")
		e.vms.calls = nil
		e.switchTo(false, false)
		time.Sleep(time.Minute)
		e.await(0, domain.SwitchOn, "an operator must set a generic image")
		e.calls()
		if e.vms.state() != nexus.StateRunning {
			t.Errorf("VM %s", e.vms.state())
		}
	})
}

// An agent that reports an image for its own set is not replaced by it.
func TestToolSet_ReporterNotReplaced(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		vms := cluster{"vm1": e.vms}
		e.svc.VMs = vms
		e.addAgent(vms, "dev2")
		queued, skipped, err := e.svc.ReportImage(context.Background(), report(mediaV1), "dev2")
		if err != nil || len(queued) != 1 || queued[0].AgentID != e.agent.ID ||
			len(skipped) != 1 || skipped[0].AgentID != "dev2" || !strings.Contains(skipped[0].Reason, "another agent or a person") {
			t.Fatalf("queued %v, skipped %v, %v", queued, skipped, err)
		}
	})
}

const (
	mediaNative  = "localhost/adjutant-native-tools:media-1"
	mediaOpenAI2 = "localhost/adjutant-openai-tools:media-2"
)

// reportAs reports image for runtime and returns "queued", or why agent dev
// was skipped.
func (e *env) reportAs(runtime, image string) string {
	e.t.Helper()
	i := report(image)
	i.Runtime = runtime
	queued, skipped, err := e.svc.ReportImage(context.Background(), i, "")
	if err != nil || len(queued)+len(skipped) != 1 {
		e.t.Fatalf("report %s: queued %v, skipped %v, %v", image, queued, skipped, err)
	}
	if len(queued) == 1 {
		return "queued"
	}
	return skipped[0].Reason
}

// An adjutant-native agent takes an image of its tool set reported for
// adjutant-openai until one for adjutant-native is reported, which wins.
func TestToolSet_NativeAlias(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		images, err := NewImages(map[string]map[string]string{
			"adjutant-acp":    {"base": acpImage},
			"adjutant-openai": {"base": openaiImage},
			"adjutant-native": {"base": nativeImage},
		})
		if err != nil {
			t.Fatal(err)
		}
		e.svc.Images = images
		e.vms.images = append(e.vms.images, nativeImage, mediaNative)
		e.prof.Runtime = "adjutant-native"

		if got := e.reportAs("adjutant-openai", mediaOpenAI); got != "queued" {
			t.Fatalf("alias report = %q", got)
		}
		e.finished(domain.ReplacementApplied, "")
		e.config(mediaOpenAI, newSecret, true) // the environment of the alias

		// A Replace keeps the alias image rather than failing or looping.
		e.vms.calls = nil
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "start")

		// An exact report wins.
		if got := e.reportAs("adjutant-native", mediaNative); got != "queued" {
			t.Fatalf("exact report = %q", got)
		}
		e.finished(domain.ReplacementApplied, "")
		e.config(mediaNative, newSecret, true)

		// An alias report does not replace an exact one.
		e.vms.images = append(e.vms.images, mediaOpenAI2)
		if got := e.reportAs("openai", mediaOpenAI2); !strings.Contains(got, "is reported for it") {
			t.Errorf("alias report after the exact one = %q", got)
		}
		e.vms.calls = nil
		e.request(domain.ReplacementSourceManual)
		e.finished(domain.ReplacementApplied, "")
		e.calls("drain", "stop", "start")
		e.config(mediaNative, newSecret, true)

		// Unrelated runtimes still do not match.
		if got := e.reportAs("adjutant-acp", mediaV1); !strings.Contains(got, `its runtime is "adjutant-native"`) {
			t.Errorf("acp report = %q", got)
		}
	})
}

// The reverse: an adjutant-openai agent takes an adjutant-native report.
func TestToolSet_OpenAIOnNativeReport(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		e.vms.images = append(e.vms.images, mediaNative)
		e.prof.Runtime = "adjutant-openai"
		if got := e.reportAs("native", mediaNative); got != "queued" {
			t.Fatalf("alias report = %q", got)
		}
		e.finished(domain.ReplacementApplied, "")
		e.config(mediaNative, newSecret, true)
	})
}

func TestSwitchTarget_NativeAlias(t *testing.T) {
	t.Parallel()
	toolSetTest(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		e.vms.images = append(e.vms.images, mediaNative)
		if err := e.store.AddToolSetImage(ctx, &domain.ToolSetImage{ToolSet: "media", SetRevision: 1, Runtime: "adjutant-openai", NodeID: "node-1", Image: mediaOpenAI, ReportedBy: "b"}); err != nil {
			t.Fatal(err)
		}
		e.agent.ToolSet = "media"
		vm := e.vms.vm
		vm.Image = mediaOpenAI
		w := &switchWork{Agent: e.agent, vm: &vm}
		if got, err := e.svc.switchTarget(ctx, w, "adjutant-native"); got != "" || err != nil {
			t.Errorf("switchTarget on an alias image = %q, %v", got, err)
		}
		// followUp's choice: the exact report wins once there is one.
		if got, _ := e.svc.currentImage(ctx, "media", "adjutant-native", "node-1"); got != mediaOpenAI {
			t.Errorf("currentImage without an exact report = %q", got)
		}
		if err := e.store.AddToolSetImage(ctx, &domain.ToolSetImage{ToolSet: "media", SetRevision: 1, Runtime: "adjutant-native", NodeID: "node-1", Image: mediaNative, ReportedBy: "b"}); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.svc.currentImage(ctx, "media", "adjutant-native", "node-1"); got != mediaNative {
			t.Errorf("currentImage with an exact report = %q", got)
		}
		if got, _ := e.svc.currentImage(ctx, "media", "adjutant-openai", "node-1"); got != mediaOpenAI {
			t.Errorf("currentImage for adjutant-openai = %q", got)
		}
	})
}
