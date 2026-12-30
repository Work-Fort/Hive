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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"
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
	r.ModelContext = &domain.ModelContextMetadata{ContextWindow: proto.Int64(272000), MaxContextWindow: proto.Int64(872000), EffectiveContextWindowPercent: proto.Int32(95)}

	// Hive's served JSON decodes into ProfileRef as is.
	var direct hivev1.ProfileRef
	decodeInto(t, toJSONMap(t, r), &direct)
	if direct.GetAccount() != r.Account || direct.GetModel() != r.Model || direct.GetCredentialRef() != r.CredentialRef ||
		direct.GetProfileRevision() != uint32(r.ProfileRevision) ||
		direct.GetRestartRequestedRevision() != uint32(r.RestartRequestedRevision) {
		t.Fatalf("direct decode = %v", &direct)
	}
	if !proto.Equal(direct.ModelContext, modelContextProto(r.ModelContext)) {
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
		ModelContext: modelContextProto(r.ModelContext), ContextWindow: proto.Uint32(200000), MaxOutputTokens: proto.Uint32(64000),
		AllotProvider: "claude-max", AllotAccount: "work-fleet",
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

// --- REST answers read by other services ---------------------------------
//
// The tests below decode Hive's real answers (served by the HTTP handlers
// over a test store) with Proto's types and compare every field by value.
// Hive keeps sending its own JSON; Proto only describes it.

// assertWireDecodes decodes raw into msg with wire.Unmarshal and then walks
// Hive's JSON alongside msg's descriptor: every key must be a field of the
// message (wire.Unmarshal drops unknown keys, so a renamed key would
// otherwise go unnoticed), every JSON value must have the JSON type Proto's
// encoding uses for that field (strict: a number sent as text fails, except
// 64-bit integers, which Proto itself writes as text), and the decoded value
// must equal Hive's value. Values are compared, not raw text.
func assertWireDecodes(t *testing.T, raw []byte, msg proto.Message) {
	t.Helper()
	if err := wire.Unmarshal(raw, msg); err != nil {
		t.Fatalf("wire.Unmarshal into %T: %v\n%s", msg, err, raw)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	compareWireMessage(t, string(msg.ProtoReflect().Descriptor().Name()), obj, msg.ProtoReflect())
}

func compareWireMessage(t *testing.T, path string, obj map[string]any, m protoreflect.Message) {
	t.Helper()
	fields := m.Descriptor().Fields()
	for key, v := range obj {
		if strings.HasPrefix(key, "$") {
			continue // huma's "$schema" link, not part of the answer's shape
		}
		fd := fields.ByName(protoreflect.Name(key))
		if fd == nil {
			t.Errorf("%s.%s: Hive sends a key that %s does not have", path, key, m.Descriptor().FullName())
			continue
		}
		p := path + "." + key
		if v == nil {
			if fd.IsList() || fd.IsMap() {
				if m.Get(fd).List().Len() != 0 {
					t.Errorf("%s: null decoded as non-empty", p)
				}
			} else if m.Has(fd) {
				t.Errorf("%s: null decoded as set (%v)", p, m.Get(fd))
			}
			continue
		}
		switch {
		case fd.IsMap():
			jm, ok := v.(map[string]any)
			if !ok {
				t.Errorf("%s: want an object, Hive sends %T", p, v)
				continue
			}
			pm := m.Get(fd).Map()
			if pm.Len() != len(jm) {
				t.Errorf("%s: %d entries decoded, Hive sends %d", p, pm.Len(), len(jm))
			}
			for k, jv := range jm {
				pv := pm.Get(protoreflect.ValueOfString(k).MapKey())
				if !pv.IsValid() {
					t.Errorf("%s[%q]: missing after decoding", p, k)
					continue
				}
				compareWireValue(t, fmt.Sprintf("%s[%q]", p, k), fd.MapValue(), jv, pv)
			}
		case fd.IsList():
			jl, ok := v.([]any)
			if !ok {
				t.Errorf("%s: want an array, Hive sends %T", p, v)
				continue
			}
			pl := m.Get(fd).List()
			if pl.Len() != len(jl) {
				t.Errorf("%s: %d elements decoded, Hive sends %d", p, pl.Len(), len(jl))
				continue
			}
			for i, jv := range jl {
				compareWireValue(t, fmt.Sprintf("%s[%d]", p, i), fd, jv, pl.Get(i))
			}
		default:
			compareWireValue(t, p, fd, v, m.Get(fd))
		}
	}
}

func compareWireValue(t *testing.T, path string, fd protoreflect.FieldDescriptor, v any, pv protoreflect.Value) {
	t.Helper()
	switch fd.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		if fd.Message().FullName() == "google.protobuf.Timestamp" {
			s, ok := v.(string)
			if !ok {
				t.Errorf("%s: want an RFC 3339 string, Hive sends %T", path, v)
				return
			}
			want, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				t.Errorf("%s: %v", path, err)
				return
			}
			if got := pv.Message().Interface().(*timestamppb.Timestamp).AsTime(); !got.Equal(want) {
				t.Errorf("%s: decoded %v, Hive sends %v", path, got, want)
			}
			return
		}
		jm, ok := v.(map[string]any)
		if !ok {
			t.Errorf("%s: want an object, Hive sends %T", path, v)
			return
		}
		compareWireMessage(t, path, jm, pv.Message())
	case protoreflect.StringKind:
		if s, ok := v.(string); !ok || s != pv.String() {
			t.Errorf("%s: decoded %q, Hive sends %#v", path, pv.String(), v)
		}
	case protoreflect.BoolKind:
		if b, ok := v.(bool); !ok || b != pv.Bool() {
			t.Errorf("%s: decoded %v, Hive sends %#v", path, pv.Bool(), v)
		}
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		n, ok := v.(json.Number)
		if s, isStr := v.(string); isStr && fd.Kind() != protoreflect.Int32Kind &&
			fd.Kind() != protoreflect.Sint32Kind && fd.Kind() != protoreflect.Sfixed32Kind {
			n, ok = json.Number(s), true // 64-bit integers may be sent as text
		}
		if !ok {
			t.Errorf("%s: want a number, Hive sends %#v", path, v)
			return
		}
		if i, err := n.Int64(); err != nil || i != pv.Int() {
			t.Errorf("%s: decoded %d, Hive sends %v", path, pv.Int(), v)
		}
	case protoreflect.Uint64Kind:
		// ProtoJSON, and Hive, send these as text.
		if s, ok := v.(string); !ok || s != strconv.FormatUint(pv.Uint(), 10) {
			t.Errorf("%s: decoded %d, Hive sends %#v", path, pv.Uint(), v)
		}
	default:
		t.Errorf("%s: comparison for %s not implemented", path, fd.Kind())
	}
}

// requireKeys fails unless obj has a non-empty value for each key in want,
// so a test fixture can't leave a field empty and hide a type change.
func requireKeys(t *testing.T, label string, obj map[string]any, want ...string) {
	t.Helper()
	for _, k := range want {
		v, ok := obj[k]
		if !ok || v == nil || v == "" {
			t.Errorf("%s: fixture leaves %q empty (%v)", label, k, v)
		}
		if l, isList := v.([]any); isList && len(l) == 0 {
			t.Errorf("%s: fixture leaves %q empty", label, k)
		}
	}
}

func jsonObject(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return m
}

func TestProtoContract_TeamDirectory(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	e.grant("rita", "*", "team:read")
	ctx := context.Background()
	// Team B has no handle (null) and no members; team A has a handle and
	// agent members.
	if err := e.store.CreateTeam(ctx, &domain.Team{ID: NewID("tm"), Name: "team-b"}); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusOK, http.MethodPatch, "/v1/teams/"+e.teamA.ID, "root-tok", map[string]any{"sharkfin_handle": "team-a"})
	if err := e.store.UpsertTeamMember(ctx, &domain.TeamMember{
		TeamID: e.teamA.ID, Kind: domain.MemberKindUser, Principal: "sub-dana", Username: "dana", CanHoldHandle: true,
	}); err != nil {
		t.Fatal(err)
	}
	e.expect(http.StatusCreated, http.MethodPost, "/v1/projects", "root-tok",
		map[string]any{"name": "proj-a", "team_id": e.teamA.ID})
	if err := e.store.CreateRole(ctx, &domain.Role{ID: "rl_ops", Name: "ops"}); err != nil {
		t.Fatal(err)
	}
	if err := e.store.GrantTeamRole(ctx, e.teamA.ID, "rl_ops", domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}

	rr := e.directory("reader-tok", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("directory = %d %s", rr.Code, rr.Body)
	}
	raw := rr.Body.Bytes()
	top := jsonObject(t, raw)
	requireKeys(t, "directory", top, "etag", "team_count", "teams", "directory_epoch", "team_creation_watermark", "team_creation_digest")
	teams := top["teams"].([]any)
	a, b := teams[0].(map[string]any), teams[1].(map[string]any)
	requireKeys(t, "team-a", a, "id", "slug", "display_name", "sharkfin_handle", "members", "projects", "created_seq", "creation_history_digest")
	requireKeys(t, "team-a member", a["members"].([]any)[0].(map[string]any), "kind", "principal", "username")
	requireKeys(t, "team-a project", a["projects"].([]any)[0].(map[string]any), "id", "name")
	if b["sharkfin_handle"] != nil {
		t.Fatalf("team-b handle = %v, want null", b["sharkfin_handle"])
	}

	var dir hivev1.TeamDirectory
	assertWireDecodes(t, raw, &dir)
	if dir.TeamCount == nil || int(dir.GetTeamCount()) != len(dir.GetTeams()) || len(dir.GetTeams()) != 2 {
		t.Fatalf("team_count = %v, teams = %d", dir.TeamCount, len(dir.GetTeams()))
	}
	if dir.GetTeams()[1].SharkfinHandle != nil {
		t.Errorf("null handle decoded as %q", dir.GetTeams()[1].GetSharkfinHandle())
	}

	// role_ids for the person only, and left out for the agents.
	for i, m := range dir.GetTeams()[0].GetMembers() {
		_, sent := a["members"].([]any)[i].(map[string]any)["role_ids"]
		if person := m.GetKind() == "user"; sent != person || person != slices.Equal(m.GetRoleIds(), []string{"rl_ops"}) {
			t.Errorf("%s %s: role_ids %v (sent %t)", m.GetKind(), m.GetPrincipal(), m.GetRoleIds(), sent)
		}
	}

	// can_hold_handle true for at least one member, so a rename of the bool
	// can't hide behind false.
	var holder bool
	for _, m := range dir.GetTeams()[0].GetMembers() {
		holder = holder || m.GetCanHoldHandle()
	}
	if !holder {
		t.Errorf("fixture has no member with can_hold_handle: %s", raw)
	}

	// An empty directory: team_count 0 is sent and still present after
	// decoding. Built from the handler's own response type, which huma
	// encodes with encoding/json.
	empty, err := directoryToResponse(&domain.TeamDirectory{Epoch: "e", CreationDigest: domain.TeamHistoryGenesis("e")})
	if err != nil {
		t.Fatal(err)
	}
	emptyRaw, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	var none hivev1.TeamDirectory
	assertWireDecodes(t, emptyRaw, &none)
	if none.TeamCount == nil || none.GetTeamCount() != 0 || len(none.GetTeams()) != 0 {
		t.Errorf("empty directory = %v (%s)", &none, emptyRaw)
	}
	if none.TeamCreationWatermark == nil || none.GetTeamCreationWatermark() != 0 {
		t.Errorf("empty directory: want an explicit watermark 0: %s", emptyRaw)
	}
}

func TestProtoContract_TeamCreationCheckpoint(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	raw := e.expect(http.StatusOK, http.MethodGet, historyPath+"?seq=1", "root-tok", nil)
	obj := jsonObject(t, raw)
	requireKeys(t, "checkpoint", obj, "directory_epoch", "team_creation_watermark", "team_creation_digest", "seq", "history_digest")
	if obj["seq"] != "1" || obj["team_creation_watermark"] != "1" {
		t.Errorf("uint64 fields are not ProtoJSON strings: %s", raw)
	}
	assertWireDecodes(t, raw, &hivev1.TeamCreationCheckpoint{})
}

// modelIssueFixture makes one retired model (m-old) used by team A's default
// profile, inherited by its other agents, and by agent a-own's own profile.
func modelIssueFixture(t *testing.T, e *dbPolicyEnv) {
	t.Helper()
	const root = "root-tok"
	const models = "/v1/catalog/accounts/claude-work/models"
	e.expect(http.StatusCreated, http.MethodPost, "/v1/catalog/accounts", root,
		map[string]any{"name": "claude-work", "kind": "claude-acp", "credential_ref": "claude-work"})
	if err := e.store.CreateAgent(context.Background(), &domain.Agent{ID: "a-own", Name: "a-own", TeamID: e.teamA.ID}); err != nil {
		t.Fatal(err)
	}
	report := func(complete bool, ids ...string) {
		ms := []map[string]any{}
		for _, id := range ids {
			ms = append(ms, map[string]any{"id": id, "display_name": "Name " + id})
		}
		e.expect(http.StatusOK, http.MethodPut, models, root, map[string]any{"models": ms, "complete": complete})
	}
	report(false, "m-old", "m-new")
	e.expect(http.StatusOK, http.MethodPut, "/v1/teams/"+e.teamA.ID+"/profile", root, map[string]any{"account": "claude-work", "model": "m-old"})
	e.expect(http.StatusOK, http.MethodPut, "/v1/agents/a-own/profile", root, map[string]any{"account": "claude-work", "model": "m-old"})
	report(true, "m-new")
}

func TestProtoContract_ModelIssues(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	modelIssueFixture(t, e)
	// A second server on the same store with --public-url, so "url" is sent.
	srv := NewServer(ServerConfig{
		OIDCValidator: e.tokens, Policy: e.prov, BootstrapAdmins: []string{"root-admin"},
		Health: NewHealthService(), Store: e.store, PublicURL: "https://hive.example/hive",
	})
	r := httptest.NewRequest(http.MethodGet, "/v1/model-issues", nil)
	r.Header.Set("Authorization", "Bearer root-tok")
	rr := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rr, r)
	if rr.Code != http.StatusOK {
		t.Fatalf("model-issues = %d %s", rr.Code, rr.Body)
	}
	raw := rr.Body.Bytes()

	issues := jsonObject(t, raw)["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues = %s", raw)
	}
	is := issues[0].(map[string]any)
	requireKeys(t, "issue", is, "id", "account", "model", "display_name", "reason", "since", "url", "teams", "agents")
	requireKeys(t, "issue team", is["teams"].([]any)[0].(map[string]any), "id", "name", "inheriting_agents")
	requireKeys(t, "issue agent", is["agents"].([]any)[0].(map[string]any), "id", "name", "team_id")

	var got hivev1.ListModelIssuesResponse
	assertWireDecodes(t, raw, &got)
	if n := got.GetIssues()[0].GetTeams()[0].GetInheritingAgents(); n < 1 {
		t.Errorf("inheriting_agents = %d, fixture wants at least 1", n)
	}

	// Without --public-url "url" and with no display name "display_name" are
	// left out; without issues the list is [], never null.
	var plain hivev1.ListModelIssuesResponse
	assertWireDecodes(t, e.expect(http.StatusOK, http.MethodGet, "/v1/model-issues", "root-tok", nil), &plain)
	if plain.GetIssues()[0].GetUrl() != "" {
		t.Errorf("url without --public-url = %q", plain.GetIssues()[0].GetUrl())
	}
	fresh := newDBPolicyEnv(t, []string{"root-admin"})
	var none hivev1.ListModelIssuesResponse
	assertWireDecodes(t, fresh.expect(http.StatusOK, http.MethodGet, "/v1/model-issues", "root-tok", nil), &none)
	if len(none.GetIssues()) != 0 {
		t.Errorf("no issues = %v", &none)
	}
}

func TestProtoContract_Refs(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	modelIssueFixture(t, e)
	ctx := context.Background()
	doc := &domain.Document{ID: NewID("doc"), Kind: domain.DocumentKindTeamMemory, Title: "Team rules", Content: "body", TeamID: e.teamA.ID}
	if err := e.store.CreateDocument(ctx, doc, domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	var issues issuesBody
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/model-issues", "root-tok", nil), &issues); err != nil || len(issues.Issues) != 1 {
		t.Fatalf("issues = %+v, %v", issues, err)
	}
	issueID := issues.Issues[0].ID

	raw := e.expect(http.StatusOK, http.MethodPost, "/v1/refs", "root-tok",
		map[string]any{"ids": []string{doc.ID, issueID, "doc_0000000000000000"}})
	refs := jsonObject(t, raw)["refs"].(map[string]any)
	if len(refs) != 2 {
		t.Fatalf("refs = %s", raw)
	}
	for id, v := range refs {
		requireKeys(t, "ref "+id, v.(map[string]any), "id", "kind", "title", "url", "status", "subtitle", "tone")
	}

	var got commonv1.ResolveRefsResponse
	assertWireDecodes(t, raw, &got)
	if got.GetRefs()[doc.ID].GetKind() != "memory_doc" || got.GetRefs()[issueID].GetKind() != "model_issue" {
		t.Errorf("refs = %v", &got)
	}
	// Status is display text and may contain spaces.
	if s := got.GetRefs()[issueID].GetStatus(); s != "no longer offered" {
		t.Errorf("model issue status = %q", s)
	}

	// Nothing resolvable: an empty object.
	var none commonv1.ResolveRefsResponse
	assertWireDecodes(t, e.expect(http.StatusOK, http.MethodPost, "/v1/refs", "root-tok", map[string]any{"ids": []string{"bogus"}}), &none)
	if len(none.GetRefs()) != 0 {
		t.Errorf("empty refs = %v", &none)
	}
}

// Tool accounts, grants and bindings are encoded from Proto's own types;
// the test pins that every response, including the tool_bindings of a
// provisioning (which huma encodes with encoding/json), decodes as those
// types with every field set and nothing extra.
func TestProtoContract_ToolAccounts(t *testing.T) {
	e := newDBPolicyEnv(t, []string{"root-admin"})
	const root = "root-tok"
	raw := e.expect(http.StatusCreated, http.MethodPost, "/v1/tool-accounts", root, map[string]any{
		"tool": "web-search.example", "name": "search-main", "description": "Shared account",
		"credential_source": map[string]any{"kind": "file", "ref": "search-config"},
	})
	requireKeys(t, "tool account", jsonObject(t, raw), "id", "tool", "name", "description", "credential_source", "created_at", "updated_at")
	requireKeys(t, "credential source", jsonObject(t, raw)["credential_source"].(map[string]any), "kind", "ref")
	var acct hivev1.ToolAccount
	assertWireDecodes(t, raw, &acct)
	base := "/v1/tool-accounts/" + acct.GetId()
	assertWireDecodes(t, e.expect(http.StatusOK, http.MethodGet, base, root, nil), &hivev1.ToolAccount{})

	var list []json.RawMessage
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, "/v1/tool-accounts", root, nil), &list); err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	assertWireDecodes(t, list[0], &hivev1.ToolAccount{})

	raw = e.expect(http.StatusOK, http.MethodPut, base+"/grants/"+e.agentA.ID, root, nil)
	requireKeys(t, "grant", jsonObject(t, raw), "tool_account_id", "agent_id", "granted_by", "granted_at")
	assertWireDecodes(t, raw, &hivev1.ToolGrant{})
	if err := json.Unmarshal(e.expect(http.StatusOK, http.MethodGet, base+"/grants", root, nil), &list); err != nil || len(list) != 1 {
		t.Fatalf("grants = %v, %v", list, err)
	}
	assertWireDecodes(t, list[0], &hivev1.ToolGrant{})

	raw = e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/tool-bindings", root, nil)
	b := jsonObject(t, raw)["bindings"].([]any)
	requireKeys(t, "binding", b[0].(map[string]any), "tool", "tool_account_id", "credential_source")
	var bindings hivev1.ListToolBindingsResponse
	assertWireDecodes(t, raw, &bindings)
	if len(bindings.GetBindings()) != 1 || bindings.GetBindings()[0].GetToolAccountId() != acct.GetId() {
		t.Fatalf("bindings = %v", &bindings)
	}

	// The provisioning field is a ListToolBindingsResponse's bindings.
	prov := jsonObject(t, e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+e.agentA.ID+"/provisioning", root, nil))
	provRaw, err := json.Marshal(map[string]any{"bindings": prov["tool_bindings"]})
	if err != nil {
		t.Fatal(err)
	}
	var fromProv hivev1.ListToolBindingsResponse
	assertWireDecodes(t, provRaw, &fromProv)
	if !proto.Equal(&fromProv, &bindings) {
		t.Errorf("provisioning tool_bindings = %v, want %v", &fromProv, &bindings)
	}
}

// bundleWire sends msg (nil: no body) as ProtoJSON, written by Proto's own
// wire helpers, and returns the status and raw answer.
func (s *bundleTestServer) bundleWire(method, path string, msg proto.Message) (int, []byte) {
	s.t.Helper()
	var body []byte
	if msg != nil {
		var err error
		if body, err = wire.Marshal(msg); err != nil {
			s.t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	if msg != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Authorization", "Bearer mia")
	rr := httptest.NewRecorder()
	s.srv.Handler.ServeHTTP(rr, r)
	return rr.Code, rr.Body.Bytes()
}

// Bundle and assignment management (workfort.policy.v1 BundleService):
// writes are Proto's Create/Update*Request as Proto writes them (base_revision
// is an int64, so a JSON string), and the get, write and list answers decode
// as the matching responses with the bundles revision.
func TestProtoContract_PolicyBundleRevisions(t *testing.T) {
	s := newBundleTestServer(t)
	grants := []*policyv1.Grant{{Permission: "*:*:read"}}

	code, raw := s.bundleWire(http.MethodPost, "/v1/policy/bundles", &policyv1.CreateBundleRequest{
		Name: "reader", Label: "Reader", Description: "Reads everything", Grants: grants,
	})
	if code != http.StatusCreated {
		t.Fatalf("create = %d: %s", code, raw)
	}
	requireKeys(t, "create bundle", jsonObject(t, raw), "name", "label", "description", "grants", "can_replace", "revision")
	var created policyv1.CreateBundleResponse
	assertWireDecodes(t, raw, &created)
	rev := created.GetRevision()
	if rev < 1 || !created.GetCanReplace() {
		t.Fatalf("created = %v", &created)
	}

	code, raw = s.bundleWire(http.MethodGet, "/v1/policy/bundles/reader", nil)
	if code != http.StatusOK {
		t.Fatalf("get = %d: %s", code, raw)
	}
	var got policyv1.GetBundleResponse
	assertWireDecodes(t, raw, &got)
	if got.GetRevision() != rev || got.GetLabel() != "Reader" {
		t.Fatalf("get = %v, want revision %d", &got, rev)
	}

	stale := rev
	update := &policyv1.UpdateBundleRequest{Label: "Readers", Grants: grants, BaseRevision: &stale}
	code, raw = s.bundleWire(http.MethodPut, "/v1/policy/bundles/reader", update)
	if code != http.StatusOK {
		t.Fatalf("update = %d: %s", code, raw)
	}
	var updated policyv1.UpdateBundleResponse
	assertWireDecodes(t, raw, &updated)
	if updated.GetRevision() != rev+1 || updated.GetLabel() != "Readers" {
		t.Fatalf("updated = %v", &updated)
	}
	rev = updated.GetRevision()
	if code, raw = s.bundleWire(http.MethodPut, "/v1/policy/bundles/reader", update); code != http.StatusConflict {
		t.Fatalf("stale update (base_revision %d) = %d: %s", stale, code, raw)
	}

	code, raw = s.bundleWire(http.MethodPost, "/v1/policy/assignments", &policyv1.CreateBundleAssignmentRequest{
		Id: "a1", Bundle: "reader", Principals: []string{"team:core"}, Scope: map[string]string{"project": "hive"},
		Description: "Core team reads", BaseRevision: proto.Int64(rev),
	})
	if code != http.StatusCreated {
		t.Fatalf("create assignment = %d: %s", code, raw)
	}
	requireKeys(t, "create assignment", jsonObject(t, raw), "id", "bundle", "principals", "scope", "description", "revision")
	var ca policyv1.CreateBundleAssignmentResponse
	assertWireDecodes(t, raw, &ca)
	if ca.GetRevision() != rev+1 {
		t.Fatalf("created assignment = %v", &ca)
	}
	rev = ca.GetRevision()

	code, raw = s.bundleWire(http.MethodGet, "/v1/policy/assignments/a1", nil)
	if code != http.StatusOK {
		t.Fatalf("get assignment = %d: %s", code, raw)
	}
	var ga policyv1.GetBundleAssignmentResponse
	assertWireDecodes(t, raw, &ga)
	if ga.GetRevision() != rev || ga.GetScope()["project"] != "hive" {
		t.Fatalf("get assignment = %v", &ga)
	}

	code, raw = s.bundleWire(http.MethodPut, "/v1/policy/assignments/a1", &policyv1.UpdateBundleAssignmentRequest{
		Bundle: "reader", Principals: []string{"team:core"}, Description: "Core team", BaseRevision: proto.Int64(rev),
	})
	if code != http.StatusOK {
		t.Fatalf("update assignment = %d: %s", code, raw)
	}
	var ua policyv1.UpdateBundleAssignmentResponse
	assertWireDecodes(t, raw, &ua)
	if ua.GetRevision() != rev+1 || ua.GetDescription() != "Core team" {
		t.Fatalf("updated assignment = %v", &ua)
	}
	rev = ua.GetRevision()

	code, raw = s.bundleWire(http.MethodGet, "/v1/policy/assignments", nil)
	if code != http.StatusOK {
		t.Fatalf("list assignments = %d: %s", code, raw)
	}
	var la policyv1.ListBundleAssignmentsResponse
	assertWireDecodes(t, raw, &la)
	if la.GetRevision() != rev || len(la.GetAssignments()) != 1 {
		t.Fatalf("list assignments = %v", &la)
	}

	// The editor's bundle list is a ListBundlesResponse with bundles and
	// revision; can_create says whether the caller may create bundles.
	code, raw = s.bundleWire(http.MethodGet, "/v1/policy/bundles", nil)
	if code != http.StatusOK {
		t.Fatalf("list bundles = %d: %s", code, raw)
	}
	var lb policyv1.ListBundlesResponse
	if err := wire.Unmarshal(raw, &lb); err != nil {
		t.Fatal(err)
	}
	if lb.GetRevision() != rev || len(lb.GetBundles()) != 1 {
		t.Fatalf("list bundles = %v", &lb)
	}
}

// GET /v1/auto-switch/agents decodes as a ListAutoSwitchAgentsResponse.
// usable is an optional bool there: Flow reads a missing usable as usable (an
// older Hive), so Hive must send "usable":false for an account a switch cannot
// use, and off_list must come through for an agent moved off its list by hand.
func TestProtoContract_AutoSwitchAgents(t *testing.T) {
	e, _ := newPreflightEnv(t)
	ctx := context.Background()
	if _, err := e.store.AddDiscoveredModels(ctx, "agy", []domain.DiscoveredModel{{ModelID: "gemini-pro"}}, 100); err != nil {
		t.Fatal(err)
	}
	e.grant(e.opsName, e.teamA.Name, "agent:auto-switch")
	const list = "/v1/auto-switch/agents"
	put := func(id string, accounts []map[string]any) {
		e.expect(http.StatusOK, http.MethodPut, "/v1/agents/"+id+"/profile", "root-tok", map[string]any{
			"account": "agy", "model": "gemini-pro",
			"auto_switch": map[string]any{"enabled": true, "accounts": accounts},
		})
	}
	// agentA has a VM without the claude login mounted: claude is not usable.
	put(e.agentA.ID, []map[string]any{{"account": "claude", "model": "m"}, {"account": "agy"}})
	// hive-lead is on agy, which its list leaves out: off_list.
	put("hive-lead", []map[string]any{{"account": "claude", "model": "m"}})

	raw := e.expect(http.StatusOK, http.MethodGet, list, "ops-tok", nil)
	for _, want := range []string{`"usable":false`, `"usable":true`, `"off_list":true`, `"off_list":false`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("wire lacks %s: %s", want, raw)
		}
	}
	var resp hivev1.ListAutoSwitchAgentsResponse
	assertWireDecodes(t, raw, &resp)

	byID := map[string]*hivev1.AutoSwitchAgent{}
	for _, a := range resp.GetAgents() {
		byID[a.GetId()] = a
	}
	a := byID[e.agentA.ID]
	if a == nil || a.GetOffList() || a.GetAccount() != "agy" || a.GetModel() != "gemini-pro" || len(a.GetAccounts()) != 2 {
		t.Fatalf("agentA = %v", a)
	}
	claude, agy := a.GetAccounts()[0], a.GetAccounts()[1]
	if claude.GetAccount() != "claude" || claude.GetModel() != "m" || claude.Usable == nil || claude.GetUsable() || claude.GetReason() == "" {
		t.Errorf("unusable account = %v (usable set: %v)", claude, claude.Usable != nil)
	}
	if agy.GetAccount() != "agy" || agy.Usable == nil || !agy.GetUsable() {
		t.Errorf("usable account = %v", agy)
	}
	if h := byID["hive-lead"]; h == nil || !h.GetOffList() {
		t.Errorf("hive-lead = %v", h)
	}

	// A consumer re-marshalling the decoded list keeps "usable":false.
	again, err := wire.Marshal(&resp)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ReplaceAll(string(again), " ", ""), `"usable":false`) {
		t.Errorf("round trip lost usable=false: %s", again)
	}
}
