// SPDX-License-Identifier: Apache-2.0
package daemon

// Contract tests between Hive's live JSON shapes and the shared
// workfort.hive.v1 schemas (github.com/Work-Fort/Proto). They fail when a
// Hive wire shape drifts from the schema in a way that would break a
// consumer decoding it with wire.Unmarshal (wrong type, renamed key, lost
// value), or when a secret would leave Hive through a modeled message.
//
// Known, deliberate divergences of Hive's REST bodies from the event
// schemas are bridged explicitly by projectJSON below, so that each one is
// visible here:
//   - replacement and rollout bodies name their ID "id"; the events use
//     "replacement_id" / "rollout_id";
//   - "actor" is a plain name in REST bodies and an ActorRef in events;
//   - a resolved profile keeps context_window / max_output_tokens inside
//     "settings"; ProfileRef also carries them as top-level fields.

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
)

var contractTime = time.Date(2026, 12, 17, 9, 30, 0, 0, time.UTC)

// toJSONMap encodes v exactly as Hive serves it and decodes it generically.
func toJSONMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal %T: %v", v, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("json.Unmarshal %T: %v", v, err)
	}
	return m
}

// projectJSON applies the documented divergences (see the file comment) to a
// Hive JSON object: renames keys and turns a string actor into an ActorRef.
func projectJSON(m map[string]any, rename map[string]string) map[string]any {
	out := maps.Clone(m)
	for from, to := range rename {
		if v, ok := out[from]; ok {
			delete(out, from)
			out[to] = v
		}
	}
	if a, ok := out["actor"].(string); ok {
		out["actor"] = map[string]any{"username": a}
	}
	return out
}

// decodeInto encodes m and decodes it into msg with wire.Unmarshal.
func decodeInto(t *testing.T, m map[string]any, msg proto.Message) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.Unmarshal(raw, msg); err != nil {
		t.Fatalf("wire.Unmarshal into %T: %v\n%s", msg, err, raw)
	}
}

// remarshal encodes msg with wire.Marshal, checks the keys are snake_case,
// decodes it again into a fresh message, requires equality, and returns the
// top-level wire object.
func remarshal(t *testing.T, msg proto.Message) map[string]any {
	t.Helper()
	raw, err := wire.Marshal(msg)
	if err != nil {
		t.Fatalf("wire.Marshal %T: %v", msg, err)
	}
	assertSnakeCaseKeys(t, raw)
	again := msg.ProtoReflect().New().Interface()
	if err := wire.Unmarshal(raw, again); err != nil {
		t.Fatalf("wire.Unmarshal %T: %v", msg, err)
	}
	if !proto.Equal(msg, again) {
		t.Fatalf("%T round-trip mismatch:\n got %v\nwant %v", msg, again, msg)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// assertSnakeCaseKeys fails if any object key (outside free-form Struct
// values listed in freeForm) contains an upper-case letter.
func assertSnakeCaseKeys(t *testing.T, raw []byte) {
	t.Helper()
	freeForm := map[string]bool{"settings": true, "metadata": true, "env": true}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, child := range x {
				if strings.ToLower(k) != k {
					t.Errorf("camelCase key %q at %s", k, path)
				}
				if !freeForm[k] {
					walk(path+"."+k, child)
				}
			}
		case []any:
			for _, child := range x {
				walk(path+"[]", child)
			}
		}
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	walk("$", v)
}

func sampleResolvedProfile() *domain.ResolvedProfile {
	return &domain.ResolvedProfile{
		Account:       "acct-main",
		AccountKind:   "api_key",
		Runtime:       "claude",
		Harness:       "claude-code",
		Provider:      "anthropic",
		Model:         "claude-opus-5-5",
		BaseURL:       "https://llm.example.test",
		CredentialRef: "anthropic-main",
		Settings: map[string]any{
			"context_window":    float64(200000),
			"max_output_tokens": float64(64000),
			"temperature":       0.2,
		},
		ProfileRevision:          7,
		RestartRequestedRevision: 6,
		AllotProvider:            "claude-max",
		AllotAccount:             "work-fleet",
		Preset:                   "default",
	}
}

// profileRefFromResolved projects a resolved profile into hivev1.ProfileRef
// the way a Hive producer must: the served JSON, with context_window and
// max_output_tokens lifted from settings and the preset copied.
func profileRefFromResolved(t *testing.T, r *domain.ResolvedProfile) *hivev1.ProfileRef {
	t.Helper()
	m := toJSONMap(t, r)
	if s, ok := m["settings"].(map[string]any); ok {
		for _, k := range []string{"context_window", "max_output_tokens"} {
			if v, ok := s[k]; ok {
				m[k] = v
			}
		}
	}
	m["preset"] = r.Preset
	var ref hivev1.ProfileRef
	decodeInto(t, m, &ref)
	return &ref
}

func TestProtoContract_ResolvedProfileToProfileRef(t *testing.T) {
	r := sampleResolvedProfile()
	r.ModelContext = &hivev1.ModelContextMetadata{ContextWindow: proto.Int64(272000), MaxContextWindow: proto.Int64(872000), EffectiveContextWindowPercent: proto.Int32(95)}

	// Hive's served JSON decodes into ProfileRef as is.
	var direct hivev1.ProfileRef
	decodeInto(t, toJSONMap(t, r), &direct)
	if direct.GetAccount() != r.Account || direct.GetModel() != r.Model || direct.GetCredentialRef() != r.CredentialRef ||
		direct.GetProfileRevision() != uint32(r.ProfileRevision) ||
		direct.GetRestartRequestedRevision() != uint32(r.RestartRequestedRevision) {
		t.Fatalf("direct decode = %v", &direct)
	}
	if !proto.Equal(direct.ModelContext, r.ModelContext) {
		t.Fatalf("provider metadata: %v", direct.ModelContext)
	}
	if direct.ContextWindow != nil || direct.MaxOutputTokens != nil {
		t.Fatalf("context_window/max_output_tokens are settings in Hive JSON; got top-level %v / %v",
			direct.ContextWindow, direct.MaxOutputTokens)
	}

	ref := profileRefFromResolved(t, r)
	want := &hivev1.ProfileRef{
		Account: "acct-main", AccountKind: "api_key", Runtime: "claude", Harness: "claude-code",
		Provider: "anthropic", Model: "claude-opus-5-5", Preset: "default", BaseUrl: "https://llm.example.test",
		CredentialRef: "anthropic-main", ProfileRevision: 7, RestartRequestedRevision: 6,
		ModelContext: r.ModelContext, ContextWindow: proto.Uint32(200000), MaxOutputTokens: proto.Uint32(64000),
	}
	settings, err := structpb.NewStruct(r.Settings)
	if err != nil {
		t.Fatal(err)
	}
	want.Settings = settings
	if !proto.Equal(ref, want) {
		t.Fatalf("ProfileRef:\n got %v\nwant %v", ref, want)
	}

	wireMap := remarshal(t, ref)
	for _, k := range []string{"profile_revision", "restart_requested_revision", "context_window", "max_output_tokens", "settings", "credential_ref", "base_url", "account_kind"} {
		if _, ok := wireMap[k]; !ok {
			t.Errorf("wire ProfileRef lacks %q: %v", k, wireMap)
		}
	}
	// Revisions are JSON numbers (uint32), not strings.
	if _, ok := wireMap["profile_revision"].(float64); !ok {
		t.Errorf("profile_revision = %T, want JSON number", wireMap["profile_revision"])
	}
}

func TestProtoContract_ToolSetToToolSetRef(t *testing.T) {
	ts := &domain.ToolSet{
		Name: "go-dev", Description: "Go toolchain",
		ToolSetContent: domain.ToolSetContent{
			Packages: []domain.ToolPackage{{Name: "git"}},
			Env:      map[string]string{"GOFLAGS": "-mod=mod", "GOTOOLCHAIN": "local"},
		},
		Revision: 3, CreatedAt: contractTime, UpdatedAt: contractTime,
	}
	var ref hivev1.ToolSetRef
	decodeInto(t, toJSONMap(t, toolSetToResponse(ts, nil)), &ref)
	want := &hivev1.ToolSetRef{Name: "go-dev", Revision: 3, Env: map[string]string{"GOFLAGS": "-mod=mod", "GOTOOLCHAIN": "local"}}
	if !proto.Equal(&ref, want) {
		t.Fatalf("ToolSetRef:\n got %v\nwant %v", &ref, want)
	}
	wireMap := remarshal(t, &ref)
	if got := slices.Sorted(maps.Keys(wireMap)); !slices.Equal(got, []string{"env", "name", "revision"}) {
		t.Fatalf("ToolSetRef wire keys = %v", got)
	}
}

func TestProtoContract_ReplacementToReplacementStatus(t *testing.T) {
	secret := "sk-must-not-leak"
	r := &domain.AgentReplacement{
		ID: "rpl_1", AgentID: "agt_1", NexusVMID: "vm_1", TargetRevision: 7, TargetRuntime: "claude",
		State: "draining", PrevImage: "img:old", TargetImage: "img:new",
		PrevEnv: map[string]*string{"ANTHROPIC_API_KEY": &secret},
		Actor:   "hive-lead", Source: "profile",
		DrainStartedAt: contractTime, CreatedAt: contractTime.Add(-time.Minute), UpdatedAt: contractTime,
	}
	body := toJSONMap(t, replacementToResponse(r))
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "prev_env") {
		t.Fatalf("replacement body leaks the previous environment: %s", raw)
	}

	var st hivev1.ReplacementStatus
	decodeInto(t, projectJSON(body, map[string]string{"id": "replacement_id"}), &st)
	want := &hivev1.ReplacementStatus{
		ReplacementId: "rpl_1", AgentId: "agt_1", NexusVmId: "vm_1", TargetRevision: 7, State: "draining",
		PrevImage: "img:old", TargetImage: "img:new", Source: "profile",
		Actor:          &commonv1.ActorRef{Username: "hive-lead"},
		DrainStartedAt: timestamppb.New(contractTime),
		CreatedAt:      timestamppb.New(contractTime.Add(-time.Minute)),
		UpdatedAt:      timestamppb.New(contractTime),
	}
	if !proto.Equal(&st, want) {
		t.Fatalf("ReplacementStatus:\n got %v\nwant %v", &st, want)
	}
	wireMap := remarshal(t, &st)
	for _, k := range []string{"replacement_id", "agent_id", "target_revision", "state", "source", "drain_started_at", "created_at", "updated_at"} {
		if _, ok := wireMap[k]; !ok {
			t.Errorf("wire ReplacementStatus lacks %q: %v", k, wireMap)
		}
	}
	for _, k := range []string{"drained_at", "env", "prev_env"} {
		if _, ok := wireMap[k]; ok {
			t.Errorf("wire ReplacementStatus has unexpected %q", k)
		}
	}
	out, _ := wire.Marshal(&st)
	if strings.Contains(string(out), secret) {
		t.Fatalf("ReplacementStatus leaks a secret: %s", out)
	}
}

func TestProtoContract_RolloutToRolloutStatus(t *testing.T) {
	r := &domain.AccountRollout{
		ID: "rol_1", State: "running", Account: "acct-new", Model: "claude-opus-5-5", Scope: "team", TeamID: "team_1",
		Actor: "hive-lead", Confirmed: true, CreatedAt: contractTime.Add(-time.Hour), UpdatedAt: contractTime,
		Agents: []*domain.RolloutAgent{
			{AgentID: "agt_1", AgentName: "one", TeamID: "team_1", Action: "switch", Status: "switched",
				FromAccount: "acct-old", FromModel: "m-old", ToModel: "claude-opus-5-5", ReplacementID: "rpl_1", UpdatedAt: contractTime},
			{AgentID: "agt_2", AgentName: "two", TeamID: "team_1", Action: "switch", Status: "waiting", UpdatedAt: contractTime},
			{AgentID: "agt_3", AgentName: "three", TeamID: "team_1", Action: "skip", Status: "skipped", Reason: "already there", UpdatedAt: contractTime},
		},
	}
	resp := rolloutToResponse(r)
	var st hivev1.RolloutStatus
	decodeInto(t, projectJSON(toJSONMap(t, resp), map[string]string{"id": "rollout_id"}), &st)

	if st.GetRolloutId() != "rol_1" || st.GetState() != "running" || st.GetScope() != "team" || st.GetAccount() != "acct-new" ||
		st.GetTeamId() != "team_1" || !st.GetConfirmedAllAgents() || st.GetActor().GetUsername() != "hive-lead" {
		t.Fatalf("RolloutStatus header = %v", &st)
	}
	if st.GetSwitched() != uint32(resp.Switched) || st.GetTotal() != uint32(resp.Total) || resp.Total != 2 || resp.Switched != 1 {
		t.Fatalf("switched/total = %d/%d, Hive %d/%d", st.GetSwitched(), st.GetTotal(), resp.Switched, resp.Total)
	}
	if st.FinishedAt != nil || !st.GetUpdatedAt().AsTime().Equal(contractTime) {
		t.Fatalf("timestamps = finished %v updated %v", st.FinishedAt, st.UpdatedAt)
	}
	if len(st.GetAgents()) != 3 {
		t.Fatalf("agents = %d, want 3", len(st.GetAgents()))
	}
	wantFirst := &hivev1.RolloutAgentEntry{
		AgentId: "agt_1", AgentName: "one", TeamId: "team_1", Action: "switch", Status: "switched",
		FromAccount: "acct-old", FromModel: "m-old", ToModel: "claude-opus-5-5", ReplacementId: "rpl_1",
		UpdatedAt: timestamppb.New(contractTime),
	}
	if !proto.Equal(st.GetAgents()[0], wantFirst) {
		t.Fatalf("agents[0]:\n got %v\nwant %v", st.GetAgents()[0], wantFirst)
	}
	if st.GetAgents()[2].GetReason() != "already there" {
		t.Fatalf("agents[2].reason = %q", st.GetAgents()[2].GetReason())
	}

	wireMap := remarshal(t, &st)
	for _, k := range []string{"rollout_id", "state", "scope", "switched", "total", "agents", "confirmed_all_agents"} {
		if _, ok := wireMap[k]; !ok {
			t.Errorf("wire RolloutStatus lacks %q: %v", k, wireMap)
		}
	}
	agents, _ := wireMap["agents"].([]any)
	first, _ := agents[0].(map[string]any)
	for _, k := range []string{"agent_id", "agent_name", "team_id", "action", "status", "from_account", "replacement_id", "updated_at"} {
		if _, ok := first[k]; !ok {
			t.Errorf("wire RolloutAgentEntry lacks %q: %v", k, first)
		}
	}
}

func TestProtoContract_StandardWebhookEvents(t *testing.T) {
	meta := func(subject string) *commonv1.EventMeta {
		return &commonv1.EventMeta{Source: "hive", Subject: subject, TraceId: "tr_1"}
	}
	actor := &commonv1.ActorRef{Id: "agt_lead", Username: "hive-lead", Kind: "agent"}
	at := timestamppb.New(contractTime)

	profile := profileRefFromResolved(t, sampleResolvedProfile())
	var toolSet hivev1.ToolSetRef
	decodeInto(t, toJSONMap(t, toolSetToResponse(&domain.ToolSet{
		Name: "go-dev", Revision: 3, ToolSetContent: domain.ToolSetContent{Env: map[string]string{"GOFLAGS": "-mod=mod"}},
	}, nil)), &toolSet)

	cases := []struct {
		typ      string
		msg      proto.Message
		wantKeys []string
	}{
		{"agent.disabled", &hivev1.AgentDisabled{
			Meta: meta("agt_1"), AgentId: "agt_1", AgentName: "one", TeamId: "team_1", Project: "hive",
			NexusVmId: "vm_1", Step: "draining", Actor: actor, Reason: "idle", OccurredAt: at,
		}, []string{"meta", "agent_id", "agent_name", "team_id", "nexus_vm_id", "step", "occurred_at"}},
		{"agent.deleted", &hivev1.AgentDeleted{
			Meta: meta("agt_1"), AgentId: "agt_1", AgentName: "one", TeamId: "team_1", Project: "hive",
			NexusVmId: "vm_1", Actor: actor, OccurredAt: at,
		}, []string{"meta", "agent_id", "agent_name", "team_id", "nexus_vm_id", "occurred_at"}},
		{"agent.provisioning_changed", &hivev1.AgentProvisioningChanged{
			Meta: meta("agt_1"), AgentId: "agt_1", AgentName: "one", TeamId: "team_1", Project: "hive",
			ChangedSections: []string{"profile", "tool_set"}, ProfileRevision: profile.GetProfileRevision(),
			RestartRequestedRevision: profile.GetRestartRequestedRevision(), RestartRequested: true,
			Profile: profile, ToolSet: &toolSet, Actor: actor, OccurredAt: at,
		}, []string{"meta", "agent_id", "changed_sections", "profile_revision", "restart_requested_revision", "restart_requested", "profile", "tool_set", "occurred_at"}},
		{"memory.updated", &hivev1.MemoryUpdated{
			Meta: meta("doc_1"),
			Memory: &hivev1.MemoryRef{
				Id: "doc_1", Scope: "team", Title: "Rules", OwnerId: "team_1", AuthorId: "agt_lead", UpdatedBy: "agt_lead", UpdatedAt: at,
			},
			Action: "updated", DocumentKind: "team_memory", Actor: actor, OccurredAt: at,
		}, []string{"meta", "memory", "action", "document_kind", "occurred_at"}},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			raw, err := wire.MarshalStandardWebhook(tc.typ, contractTime, tc.msg)
			if err != nil {
				t.Fatal(err)
			}
			assertSnakeCaseKeys(t, raw)

			var env map[string]json.RawMessage
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatal(err)
			}
			if got := slices.Sorted(maps.Keys(env)); !slices.Equal(got, []string{"data", "timestamp", "type"}) {
				t.Fatalf("envelope keys = %v", got)
			}
			var data map[string]any
			if err := json.Unmarshal(env["data"], &data); err != nil {
				t.Fatal(err)
			}
			for _, k := range tc.wantKeys {
				if _, ok := data[k]; !ok {
					t.Errorf("data lacks %q: %s", k, env["data"])
				}
			}
			m, _ := data["meta"].(map[string]any)
			if m["source"] != "hive" || m["trace_id"] != "tr_1" {
				t.Errorf("data.meta = %v", m)
			}

			got := tc.msg.ProtoReflect().New().Interface()
			typ, ts, err := wire.UnmarshalStandardWebhook(raw, got)
			if err != nil {
				t.Fatal(err)
			}
			if typ != tc.typ || !ts.Equal(contractTime) {
				t.Fatalf("envelope type/ts = %q/%v", typ, ts)
			}
			if !proto.Equal(got, tc.msg) {
				t.Fatalf("round-trip:\n got %v\nwant %v", got, tc.msg)
			}
			if strings.Contains(string(raw), "sk-") {
				t.Fatalf("event carries a secret-looking value: %s", raw)
			}
		})
	}
}
