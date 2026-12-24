// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

// wakeStatusInternalError is the status of a wake that failed inside Hive.
const wakeStatusInternalError = "internal_error"

// wakeStatusForbidden is the status of a caller without agent:wake.
const wakeStatusForbidden = "forbidden"

// wakeResponse is every answer of POST /v1/agents/{id}/wake: it always has a
// status (locked contract, #workfort#1396).
type wakeResponse struct {
	Status            string          `json:"status" enum:"waking,already_running,disabled,locked,not_wakeable,capacity_exceeded,drive_attached,nexus_unavailable,runtime_unavailable,held,hold_unavailable,forbidden,internal_error"`
	AgentID           string          `json:"agent_id,omitempty"`
	NexusVMID         string          `json:"nexus_vm_id,omitempty"`
	Recreated         *bool           `json:"recreated,omitempty" doc:"Set on success: Hive created a new VM from the wake spec"`
	RetryAfterSeconds int             `json:"retry_after_seconds,omitempty" doc:"With capacity_exceeded: when to try again"`
	HoldCheck         string          `json:"hold_check,omitempty" enum:"held,nexus_held,unavailable" doc:"With held or hold_unavailable: held (a Flow hold), nexus_held (a direct Nexus hold of the VM) or unavailable (Flow could not say)"`
	HoldID            string          `json:"hold_id,omitempty" doc:"With held: the hold's ID, when known"`
	Resize            *resizeResponse `json:"resize,omitempty" doc:"Set when Hive resized the stopped VM to the wake spec's cores and memory_gib before starting it, or tried to"`
	Error             string          `json:"error,omitempty"`
}

// WakeAgentInput reads an optional workfort.hive.v1 WakeAgentRequest.
type WakeAgentInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body *wakeAgentBody
}

type wakeAgentBody struct {
	protoBody[hivev1.WakeAgentRequest, *hivev1.WakeAgentRequest]
}

func (wakeAgentBody) Schema(huma.Registry) *huma.Schema {
	s := maxLengths(protoSchema(&hivev1.WakeAgentRequest{}), map[string]int{
		"reason": 512, "channel": 128, "message_id": 128, "requested_by": 128,
	})
	s.Properties["reason"].Description = "Why the agent is woken, for the audit log"
	s.Properties["channel"].Description = "Sharkfin channel of the message that woke it"
	s.Properties["message_id"].Description = "ID of the message that woke it"
	s.Properties["requested_by"].Description = "Who the wake is for, e.g. the sender of the message"
	return s
}

type WakeAgentOutput struct {
	Status     int
	RetryAfter string `header:"Retry-After"`
	Body       wakeResponse
}

func wakeOut(code int, body wakeResponse) *WakeAgentOutput {
	return &WakeAgentOutput{Status: code, Body: body}
}

// wakeErrorOut maps a failed wake to the locked contract.
func wakeErrorOut(err error) *WakeAgentOutput {
	var we *replace.WakeError
	if !errors.As(err, &we) {
		log.Error("wake failed", "err", err)
		return wakeOut(http.StatusInternalServerError, wakeResponse{Status: wakeStatusInternalError, Error: err.Error()})
	}
	body := wakeResponse{Status: we.Status, Error: we.Error()}
	switch we.Status {
	case replace.WakeDisabled, replace.WakeLocked:
		return wakeOut(http.StatusConflict, body)
	case replace.WakeNotWakeable:
		return wakeOut(http.StatusUnprocessableEntity, body)
	case replace.WakeCapacityExceeded:
		body.RetryAfterSeconds = max(we.RetryAfterSec, 1)
		out := wakeOut(http.StatusServiceUnavailable, body)
		out.RetryAfter = strconv.Itoa(body.RetryAfterSeconds)
		return out
	case replace.WakeDriveAttached:
		return wakeOut(http.StatusServiceUnavailable, body)
	case replace.WakeRuntimeUnavailable:
		return wakeOut(http.StatusBadGateway, body)
	case replace.WakeHeld:
		body.HoldCheck, body.HoldID = we.HoldCheck, we.HoldID
		return wakeOut(http.StatusConflict, body)
	case replace.WakeHoldUnavailable:
		body.HoldCheck = we.HoldCheck
		return wakeOut(http.StatusServiceUnavailable, body)
	}
	body.Status = replace.WakeNexusUnavailable
	return wakeOut(http.StatusBadGateway, body)
}

// wakeSpecResponse is an agent's wake spec. Env holds only non-secret values.
type wakeSpecResponse struct {
	AgentID              string             `json:"agent_id"`
	NodeURL              string             `json:"node_url"`
	NodeID               string             `json:"node_id,omitempty"`
	VMName               string             `json:"vm_name,omitempty"`
	StateDrive           string             `json:"state_drive,omitempty"`
	SecretsDrive         string             `json:"secrets_drive,omitempty"`
	SecretsDriveReadOnly bool               `json:"secrets_drive_read_only"`
	Drives               []domain.WakeDrive `json:"drives"`
	Shares               []string           `json:"shares"`
	NetworkID            string             `json:"network_id,omitempty"`
	Cores                int                `json:"cores"`
	MemoryGiB            int                `json:"memory_gib"`
	RootSize             string             `json:"root_size,omitempty"`
	Tags                 []string           `json:"tags"`
	RunsAs               string             `json:"runs_as,omitempty"`
	Env                  map[string]string  `json:"env"`
	RestartPolicy        string             `json:"restart_policy,omitempty"`
	MaxIdleMinutes       int                `json:"max_idle_minutes,omitempty"`
	MaxDurationMinutes   int                `json:"max_duration_minutes,omitempty"`
	StoppedTTLSec        int                `json:"stopped_ttl_sec"`
	AllowRoot            bool               `json:"allow_root,omitempty"`
	AllowRootReason      string             `json:"allow_root_reason,omitempty"`
	UpdatedBy            string             `json:"updated_by,omitempty"`
	CreatedAt            time.Time          `json:"created_at"`
	UpdatedAt            time.Time          `json:"updated_at"`
}

func wakeSpecToResponse(w *domain.AgentWakeSpec) wakeSpecResponse {
	return wakeSpecResponse{
		AgentID: w.AgentID, NodeURL: w.NodeURL, NodeID: w.NodeID, VMName: w.VMName, StateDrive: w.StateDrive,
		SecretsDrive: w.SecretsDrive, SecretsDriveReadOnly: w.SecretsDriveReadOnly, Drives: wakeDrives(w.Drives), Shares: w.Shares,
		NetworkID: w.NetworkID, Cores: w.Cores, MemoryGiB: w.MemoryGiB, RootSize: w.RootSize, Tags: w.Tags, RunsAs: w.RunsAs, Env: w.Env,
		RestartPolicy: w.RestartPolicy, MaxIdleMinutes: w.MaxIdleMinutes, MaxDurationMinutes: w.MaxDurationMinutes,
		StoppedTTLSec: w.StoppedTTLSec, AllowRoot: w.AllowRoot, AllowRootReason: w.AllowRootReason,
		UpdatedBy: w.UpdatedBy, CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt,
	}
}

// wakeDrives never returns nil, so that drives is always a JSON array.
func wakeDrives(d []domain.WakeDrive) []domain.WakeDrive {
	if d == nil {
		return []domain.WakeDrive{}
	}
	return d
}

type WakeSpecOutput struct {
	Body wakeSpecResponse
}

// PutWakeSpecInput reads a workfort.hive.v1 PutWakeSpecRequest.
type PutWakeSpecInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body putWakeSpecBody
}

type putWakeSpecBody struct {
	protoBody[hivev1.PutWakeSpecRequest, *hivev1.PutWakeSpecRequest]
	// allowRoot and allowRootReason are not in workfort.hive.v1
	// PutWakeSpecRequest yet, so Hive reads them beside it, by their
	// snake_case or camelCase key.
	allowRoot       bool
	allowRootReason string
}

func (b *putWakeSpecBody) UnmarshalJSON(data []byte) error {
	if err := b.protoBody.UnmarshalJSON(data); err != nil {
		return err
	}
	var extra struct {
		AllowRoot      *bool   `json:"allow_root"`
		AllowRootCamel *bool   `json:"allowRoot"`
		Reason         *string `json:"allow_root_reason"`
		ReasonCamel    *string `json:"allowRootReason"`
	}
	// Never wrap the decoder's error: it can quote the input.
	if json.Unmarshal(data, &extra) != nil {
		return errors.New("allow_root must be a boolean and allow_root_reason a string")
	}
	if extra.AllowRoot == nil {
		extra.AllowRoot = extra.AllowRootCamel
	}
	if extra.Reason == nil {
		extra.Reason = extra.ReasonCamel
	}
	b.allowRoot = extra.AllowRoot != nil && *extra.AllowRoot
	if extra.Reason != nil {
		b.allowRootReason = *extra.Reason
	}
	return nil
}

func (putWakeSpecBody) Schema(huma.Registry) *huma.Schema {
	s := maxLengths(protoSchema(&hivev1.PutWakeSpecRequest{}), map[string]int{
		"node_url": 512, "node_id": 128, "vm_name": 128, "state_drive": 128, "secrets_drive": 128,
		"network_id": 128, "root_size": 32, "runs_as": 128,
	})
	s.Required = []string{"cores", "memory_gib"}
	maxReason := domain.MaxAllowRootReason
	s.Properties["allow_root"] = &huma.Schema{Type: huma.TypeBoolean}
	s.Properties["allow_root_reason"] = &huma.Schema{Type: huma.TypeString, MaxLength: &maxReason}
	maxItems := func(p string, n int) { s.Properties[p].MaxItems = &n }
	maxItems("drives", domain.MaxWakeDrives)
	maxItems("shares", 32)
	maxItems("tags", 32)
	for p, d := range map[string]string{
		"node_url":                "Nexus node that has the agent's drives; Hive calls it directly. Required only by the nexus wake backend; Flow's local runtime ignores it",
		"node_id":                 "Cluster ID of that node, for tool set images",
		"vm_name":                 "Name of the recreated VM (default the agent ID)",
		"state_drive":             "Drive attached writable",
		"secrets_drive":           "Drive with the agent's secrets",
		"secrets_drive_read_only": "Attach the secrets drive read-only (default true)",
		"drives":                  "Further persistent drives (a workspace, a cache), attached after the state and secrets drives in this order; writable unless read_only. No duplicates, none the state or secrets drive",
		"shares":                  "Allowlisted read-only host shares, each <share> or <share>/<folder>. A replacement that attaches another account's login folder updates it here",
		"cores":                   "CPU cores, greater than 0",
		"memory_gib":              "Memory in GiB, greater than 0",
		"root_size":               "Root filesystem size, e.g. 10G",
		"tags":                    "VM tags; must include agent and not do-not-reap (default [agent])",
		"env":                     "Non-secret VM environment variables; Hive adds the runtime's and ADJUTANT_AGENT_NAME",
		"restart_policy":          "none, on-boot or always",
		"max_idle_minutes":        "Nexus reaps the VM after this long idle (0: Nexus policy)",
		"max_duration_minutes":    "Nexus reaps the VM after this long (0: Nexus policy)",
		"stopped_ttl_sec":         "Nexus deletes the VM this long after it stopped (default 600)",
		"allow_root":              "Let Nexus run the VM from a root (USER 0) image; Nexus refuses one without it under vm-root-check=enforce. Needs allow_root_reason",
		"allow_root_reason":       "Why the VM may run as root; one line, sent to Nexus. Only with allow_root",
	} {
		s.Properties[p].Description = d
	}
	return s
}

// wakeDrivesFromProto converts the drives of a PutWakeSpecRequest.
func wakeDrivesFromProto(in []*hivev1.WakeDrive) []domain.WakeDrive {
	if in == nil {
		return nil
	}
	out := make([]domain.WakeDrive, len(in))
	for i, d := range in {
		out[i] = domain.WakeDrive{ID: d.GetId(), ReadOnly: d.GetReadOnly()}
	}
	return out
}

// registerWakeRoutes exposes waking persistent agents (Flow's wake
// controller, #workfort#1383) and the per-agent wake spec.
func registerWakeRoutes(api huma.API, store domain.Store, svc *replace.Service, authz *AuthzService) {
	tags := []string{"Replacements"}

	// load finds the agent and authorizes caps on its team. Without the
	// agent, the caller must hold caps on some team before it learns that.
	load := func(ctx context.Context, id string, caps ...string) (*domain.Agent, error) {
		agent, err := store.GetAgent(ctx, id)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authorizeAnyTeam(ctx, store, authz, caps...); authErr != nil {
					return nil, authErr
				}
			}
			return nil, err
		}
		if err := authz.AuthorizeRESTAny(ctx, agent.TeamID, caps...); err != nil {
			return nil, err
		}
		return agent, nil
	}

	huma.Register(api, huma.Operation{
		OperationID: "wake-agent",
		Method:      http.MethodPost,
		Path:        "/v1/agents/{id}/wake",
		Summary:     "Wake a persistent agent",
		Description: "Starts the agent's stopped VM, or recreates the VM that Nexus reaped from the agent's wake spec, on its last image and with its current profile. " +
			"In local mode Flow's local agent runtime starts the agent instead (--wake-backend flow). " +
			"Returns at once. Every answer has a status: 202 waking, 200 already_running, 409 disabled or locked, 404 or 422 not_wakeable, " +
			"503 capacity_exceeded (with Retry-After) or drive_attached, 502 nexus_unavailable or runtime_unavailable (Flow's agent runtime cannot be reached), 409 held (a Flow or direct Nexus hold), 503 hold_unavailable (Flow could not say whether the agent is held). Needs agent:wake or agent:manage.",
		Tags: tags,
	}, func(ctx context.Context, input *WakeAgentInput) (*WakeAgentOutput, error) {
		agent, err := load(ctx, input.ID, "agent:wake", "agent:manage")
		switch {
		case errors.Is(err, domain.ErrPermissionDenied):
			return wakeOut(http.StatusForbidden, wakeResponse{Status: wakeStatusForbidden, Error: err.Error()}), nil
		case errors.Is(err, domain.ErrNotFound):
			return wakeOut(http.StatusNotFound, wakeResponse{Status: replace.WakeNotWakeable, Error: err.Error()}), nil
		case err != nil:
			return wakeErrorOut(err), nil
		}
		b := &hivev1.WakeAgentRequest{}
		if input.Body != nil {
			b = input.Body.Message()
		}
		req := replace.WakeRequest{Reason: b.GetReason(), Channel: b.GetChannel(), MessageID: b.GetMessageId(), RequestedBy: b.GetRequestedBy()}
		res, err := svc.Wake(ctx, agent.ID, callerName(ctx), req)
		if err != nil {
			return wakeErrorOut(err), nil
		}
		code := http.StatusAccepted
		if res.Status == replace.WakeAlreadyRunning {
			code = http.StatusOK
		}
		recreated := res.Recreated
		return wakeOut(code, wakeResponse{Status: res.Status, AgentID: res.AgentID, NexusVMID: res.NexusVMID, Recreated: &recreated, Resize: resizeToResponse(res.Resize)}), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-wake-spec",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/wake-spec",
		Summary:     "Get how Hive recreates an agent's VM",
		Description: "Returns 404 while the agent has no wake spec.",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*WakeSpecOutput, error) {
		agent, err := load(ctx, input.ID, "agent:read", "agent:wake", "agent:manage")
		if err != nil {
			return nil, mapDomainErr(err)
		}
		w, err := store.GetAgentWakeSpec(ctx, agent.ID)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return &WakeSpecOutput{Body: wakeSpecToResponse(w)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-agent-wake-spec",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/wake-spec",
		Summary:     "Set how Hive recreates an agent's VM",
		Description: "POST /v1/agents/{id}/wake recreates a reaped VM from this spec on node_url, with the agent's tool set, verified or runtime image. " +
			"node_url is required only by the nexus wake backend; in local mode Flow's runtime ignores it, so a spec without it is accepted. " +
			"Env must hold only non-secret values; secrets come from the drives. Needs agent:manage.",
		Tags: tags,
	}, func(ctx context.Context, input *PutWakeSpecInput) (*WakeSpecOutput, error) {
		agent, err := load(ctx, input.ID, "agent:manage")
		if err != nil {
			return nil, mapDomainErr(err)
		}
		b := input.Body.Message()
		w := &domain.AgentWakeSpec{
			AgentID: agent.ID, NodeURL: b.GetNodeUrl(), NodeID: b.GetNodeId(), VMName: b.GetVmName(), StateDrive: b.GetStateDrive(),
			SecretsDrive: b.GetSecretsDrive(), SecretsDriveReadOnly: b.SecretsDriveReadOnly == nil || b.GetSecretsDriveReadOnly(),
			Drives: wakeDrivesFromProto(b.GetDrives()), Shares: b.GetShares(), NetworkID: b.GetNetworkId(),
			Cores: int(b.GetCores()), MemoryGiB: int(b.GetMemoryGib()), RootSize: b.GetRootSize(),
			Tags: b.GetTags(), RunsAs: b.GetRunsAs(), Env: b.GetEnv(), RestartPolicy: b.GetRestartPolicy(),
			MaxIdleMinutes: int(b.GetMaxIdleMinutes()), MaxDurationMinutes: int(b.GetMaxDurationMinutes()),
			StoppedTTLSec: int(b.GetStoppedTtlSec()), AllowRoot: input.Body.allowRoot, AllowRootReason: input.Body.allowRootReason,
			UpdatedBy: callerName(ctx),
		}
		if len(w.Tags) == 0 {
			w.Tags = []string{domain.WakeSpecAgentTag}
		}
		if err := w.Normalize(); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := svc.CheckWakeShares(w); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.PutAgentWakeSpec(ctx, w); err != nil {
			return nil, mapDomainErr(err)
		}
		keys := make([]string, 0, len(w.Env))
		for k := range w.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		log.Info("audit", "actor", callerName(ctx), "action", "agent.wake_spec.set", "agent_id", agent.ID, "node_id", w.NodeID,
			"cores", w.Cores, "memory_gib", w.MemoryGiB, "state_drive", w.StateDrive, "secrets_drive", w.SecretsDrive,
			"drives", w.Drives, "allow_root", w.AllowRoot, "allow_root_reason", w.AllowRootReason,
			"env_keys", keys, "timestamp", time.Now().UTC().Format(time.RFC3339Nano))
		return &WakeSpecOutput{Body: wakeSpecToResponse(w)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-agent-wake-spec",
		Method:        http.MethodDelete,
		Path:          "/v1/agents/{id}/wake-spec",
		Summary:       "Delete an agent's wake spec",
		Description:   "Afterwards a reaped VM of the agent cannot be woken. Needs agent:manage.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *IDPathInput) (*struct{}, error) {
		agent, err := load(ctx, input.ID, "agent:manage")
		if err != nil {
			return nil, mapDomainErr(err)
		}
		if err := store.DeleteAgentWakeSpec(ctx, agent.ID); err != nil {
			return nil, mapDomainErr(err)
		}
		log.Info("audit", "actor", callerName(ctx), "action", "agent.wake_spec.delete", "agent_id", agent.ID,
			"timestamp", time.Now().UTC().Format(time.RFC3339Nano))
		return nil, nil
	})
}
