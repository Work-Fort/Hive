// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// handoffBody reads a workfort.hive.v1 PutHandoffRequest.
type handoffBody struct {
	protoBody[hivev1.PutHandoffRequest, *hivev1.PutHandoffRequest]
	// Content is the trimmed content, set by normalize.
	Content string `json:"-"`
}

// write is the handoff to save for the agent.
func (b *handoffBody) write(agentID string) domain.HandoffWrite {
	return domain.HandoffWrite{AgentID: agentID, Content: b.Content, ContextRef: b.Message().GetContextRef()}
}

func (handoffBody) Schema(huma.Registry) *huma.Schema {
	// content is not marked required: normalize checks it.
	s := protoSchema(&hivev1.PutHandoffRequest{})
	s.Properties["content"].Description = "Required. Markdown handoff; trimmed, must not be empty, at most 32768 bytes"
	s.Properties["context_ref"].Description = "Secret writer proof: the handoff_context_ref of the provisioning that the session booted with. Without it the handoff is kept apart and never returned, or refused (412)"
	return s
}

// hideHandoffInput removes the input from the errors about a handoff to save:
// huma repeats what it refuses, and that can be the body with the proof.
func hideHandoffInput(ctx huma.Context, _ string, v any) (any, error) {
	op := ctx.Operation()
	if m, ok := v.(*huma.ErrorModel); ok && op != nil && op.Method == http.MethodPut && strings.HasSuffix(op.Path, "/handoff") {
		for _, d := range m.Errors {
			d.Value = nil
		}
	}
	return v, nil
}

// normalize trims the content and checks it.
func (b *handoffBody) normalize(prefix *huma.PathBuffer) []error {
	b.Content = strings.TrimSpace(b.Message().GetContent())
	var msg string
	switch {
	case b.Content == "":
		msg = "content must not be empty"
	case len(b.Content) > domain.MaxHandoffBytes:
		msg = fmt.Sprintf("content is %d bytes, the maximum is %d", len(b.Content), domain.MaxHandoffBytes)
	case strings.ContainsRune(b.Content, 0):
		msg = "content must not contain NUL characters"
	default:
		return nil
	}
	return []error{&huma.ErrorDetail{Location: prefix.With("body.content"), Message: msg}}
}

type PutMyHandoffInput struct {
	Body handoffBody
}

// Resolve normalizes and validates the content before the handler runs.
func (i *PutMyHandoffInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.normalize(prefix)
}

type PutAgentHandoffInput struct {
	ID   string `path:"id" doc:"Agent ID"`
	Body handoffBody
}

// Resolve normalizes and validates the content before the handler runs.
func (i *PutAgentHandoffInput) Resolve(_ huma.Context, prefix *huma.PathBuffer) []error {
	return i.Body.normalize(prefix)
}

type handoffOutput = provisioningOutput[hivev1.AgentHandoff, *hivev1.AgentHandoff]

func handoffToResponse(h *domain.AgentHandoff, err error) (*handoffOutput, error) {
	if err != nil {
		return nil, mapDomainErr(err)
	}
	raw, err := wire.Marshal(&hivev1.AgentHandoff{
		AgentId: h.AgentID, Content: h.Content, UpdatedAt: timestamppb.New(h.UpdatedAt), NoteVersion: h.NoteVersion,
	})
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := &handoffOutput{}
	out.Body.raw = raw
	return out, nil
}

// HandoffIfMatch is the note_version in the If-Match header.
type HandoffIfMatch struct {
	IfMatch string `header:"If-Match" doc:"The note_version that the caller read, as one strong entity tag (\"<note_version>\"). A handoff is only deleted by its exact version, else 412"`
	sent    int
}

// Resolve counts the headers: huma reads only the first one.
func (m *HandoffIfMatch) Resolve(ctx huma.Context) []error {
	m.sent = 0
	ctx.EachHeader(func(name, _ string) {
		if strings.EqualFold(name, "If-Match") {
			m.sent++
		}
	})
	return nil
}

// strongTagRe matches one strong entity tag that can hold a note_version:
// printable ASCII without spaces, quotes and backslashes.
var strongTagRe = regexp.MustCompile(`^"([!#-\[\]-~]+)"$`)

// version returns the version to delete, "" without the header.
func (m *HandoffIfMatch) version() (string, error) {
	if m.sent == 0 {
		return "", nil
	}
	tag := strongTagRe.FindStringSubmatch(m.IfMatch)
	if m.sent > 1 || tag == nil {
		return "", domain.ErrHandoffVersionMismatch
	}
	return tag[1], nil
}

type DeleteMyHandoffInput struct {
	HandoffIfMatch
}

type DeleteAgentHandoffInput struct {
	ID string `path:"id" doc:"Agent ID"`
	HandoffIfMatch
}

// registerHandoffRoutes exposes the single-slot agent handoff. It follows the
// authorization rules of /v1/agents/{id}/memory: memory:read to view and
// memory:write to change, on the target agent's team. Reading never clears the
// handoff; the runtime deletes it once the agent has resumed.
//
// Writes check the caller again in their transaction. A change that takes
// access away from the agent removes its handoff in the change's own
// transaction (migration 066), so either order of the two is safe.
func registerHandoffRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	tags := []string{"Handoff"}

	// authorize resolves agentID and checks capability on its team.
	authorize := func(ctx context.Context, agentID, capability string) error {
		agent, err := store.GetAgent(ctx, agentID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, capability, ""); authErr != nil {
					return mapDomainErr(authErr)
				}
			}
			return mapDomainErr(err)
		}
		return mapDomainErr(authz.AuthorizeREST(ctx, capability, agent.TeamID))
	}
	callerID := func(ctx context.Context) (string, error) {
		id, ok := hiveauth.IdentityFromContext(ctx)
		if !ok || id.CanonicalName() == "" {
			return "", huma.Error401Unauthorized("no authenticated identity")
		}
		if id.AgentID() == "" {
			return "", huma.Error404NotFound("the caller is a person, not an agent")
		}
		return id.AgentID(), nil
	}

	put := func(ctx context.Context, agentID string, body *handoffBody) (*handoffOutput, error) {
		if err := authorize(ctx, agentID, "memory:write"); err != nil {
			return nil, err
		}
		var h *domain.AgentHandoff
		err := authz.authorizedWrite(ctx, agentID, func(w domain.GuardedWriter) (err error) {
			h, err = w.PutAgentHandoff(ctx, body.write(agentID))
			return err
		}, "memory:write")
		return handoffToResponse(h, err)
	}
	get := func(ctx context.Context, agentID string) (*handoffOutput, error) {
		if err := authorize(ctx, agentID, "memory:read"); err != nil {
			return nil, err
		}
		return handoffToResponse(store.GetAgentHandoff(ctx, agentID))
	}
	del := func(ctx context.Context, agentID string, match *HandoffIfMatch) (*struct{}, error) {
		if err := authorize(ctx, agentID, "memory:write"); err != nil {
			return nil, err
		}
		version, err := match.version()
		if err != nil {
			return nil, mapDomainErr(err)
		}
		return nil, mapDomainErr(authz.authorizedWrite(ctx, agentID, func(w domain.GuardedWriter) error {
			return w.DeleteAgentHandoff(ctx, agentID, version)
		}, "memory:write"))
	}

	huma.Register(api, huma.Operation{
		OperationID: "put-my-handoff",
		Method:      http.MethodPut,
		Path:        "/v1/agents/me/handoff",
		Summary:     "Save the caller's handoff",
		Description: "Creates or replaces the single handoff the caller leaves for its next session. " +
			"A stale context_ref gets 409, and a missing one 412 when it would replace a verified handoff or when the proof is required. Both are final: discard the handoff.",
		Tags: tags,
	}, func(ctx context.Context, input *PutMyHandoffInput) (*handoffOutput, error) {
		id, err := callerID(ctx)
		if err != nil {
			return nil, err
		}
		return put(ctx, id, &input.Body)
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-agent-handoff",
		Method:      http.MethodPut,
		Path:        "/v1/agents/{id}/handoff",
		Summary:     "Save an agent's handoff",
		Description: "Like PUT /v1/agents/me/handoff.",
		Tags:        tags,
	}, func(ctx context.Context, input *PutAgentHandoffInput) (*handoffOutput, error) {
		return put(ctx, input.ID, &input.Body)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-my-handoff",
		Method:      http.MethodGet,
		Path:        "/v1/agents/me/handoff",
		Summary:     "Get the caller's handoff",
		Description: "Returns 404 when there is none, also when the last one was saved without a valid context_ref or the agent has lost access since. Reading does not clear it.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*handoffOutput, error) {
		id, err := callerID(ctx)
		if err != nil {
			return nil, err
		}
		return get(ctx, id)
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-agent-handoff",
		Method:      http.MethodGet,
		Path:        "/v1/agents/{id}/handoff",
		Summary:     "Get an agent's handoff",
		Description: "Returns 404 when there is none, also when the last one was saved without a valid context_ref or the agent has lost access since. Reading does not clear it.",
		Tags:        tags,
	}, func(ctx context.Context, input *IDPathInput) (*handoffOutput, error) {
		return get(ctx, input.ID)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-my-handoff",
		Method:        http.MethodDelete,
		Path:          "/v1/agents/me/handoff",
		Summary:       "Clear the caller's handoff",
		Description:   "Deletes the handoff whose note_version is in If-Match. Without the header, or with another version, a handoff stays (412). Succeeds when there is none.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *DeleteMyHandoffInput) (*struct{}, error) {
		id, err := callerID(ctx)
		if err != nil {
			return nil, err
		}
		return del(ctx, id, &input.HandoffIfMatch)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-agent-handoff",
		Method:        http.MethodDelete,
		Path:          "/v1/agents/{id}/handoff",
		Summary:       "Clear an agent's handoff",
		Description:   "Deletes the handoff whose note_version is in If-Match. Without the header, or with another version, a handoff stays (412). Succeeds when there is none.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
	}, func(ctx context.Context, input *DeleteAgentHandoffInput) (*struct{}, error) {
		return del(ctx, input.ID, &input.HandoffIfMatch)
	})

	// The setting has no body: it is there or not.
	const requirement = "/v1/settings/handoff-proof-required"
	settings := func(id, method, summary, description string, run func(ctx context.Context) error) {
		huma.Register(api, huma.Operation{
			OperationID: id, Method: method, Path: requirement, Summary: summary, Description: description,
			DefaultStatus: http.StatusNoContent, Tags: tags,
		}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
			if err := authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin"); err != nil {
				return nil, mapDomainErr(err)
			}
			return nil, mapDomainErr(run(ctx))
		})
	}
	set := func(required bool) func(ctx context.Context) error {
		return func(ctx context.Context) error { return store.SetHandoffProofRequired(ctx, required, callerActor(ctx)) }
	}
	settings("require-handoff-proof", http.MethodPut, "Require a context_ref for every handoff",
		"Hive then refuses (412) every handoff without a context_ref. Clients that don't send it yet lose their handoffs. Needs policy:manage or policy:admin.", set(true))
	settings("allow-handoff-without-proof", http.MethodDelete, "Stop requiring a context_ref for every handoff",
		"The default: a handoff without a context_ref is accepted but never returned. Needs policy:manage or policy:admin.", set(false))
	settings("get-handoff-proof-required", http.MethodGet, "See whether every handoff needs a context_ref",
		"204 when it does, 404 when it doesn't. Needs policy:manage or policy:admin.", func(ctx context.Context) error {
			required, err := store.HandoffProofRequired(ctx)
			if err == nil && !required {
				err = fmt.Errorf("%w: a context_ref is not required", domain.ErrNotFound)
			}
			return err
		})
}
