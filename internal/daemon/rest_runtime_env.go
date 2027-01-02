// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"

	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

const (
	runtimeEnvPath     = "/v1/runtime-env"
	keeperSettingsPath = "/v1/settings/keepers"
)

// protoReply is an answer that Hive writes from a generated Proto type.
type protoReply[M any, PM interface {
	*M
	proto.Message
}] struct {
	Msg PM
}

func (b protoReply[M, PM]) MarshalJSON() ([]byte, error) { return wire.Marshal(b.Msg) }

// Schema describes the message as snake_case ProtoJSON.
func (protoReply[M, PM]) Schema(huma.Registry) *huma.Schema { return protoSchema(PM(new(M))) }

type runtimeEnvListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         protoReply[hivev1.ListRuntimeEnvResponse, *hivev1.ListRuntimeEnvResponse]
}

type runtimeEnvOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         protoReply[hivev1.RuntimeEnv, *hivev1.RuntimeEnv]
}

type RuntimeEnvPathInput struct {
	Runtime string `path:"runtime" doc:"Runtime name (case-insensitive, stored in lower case); aliases are not resolved"`
}

// putRuntimeEnvInput has the raw body, because huma's own errors repeat the
// body, and with it the values.
type putRuntimeEnvInput struct {
	RuntimeEnvPathInput
	RawBody []byte `contentType:"application/json"`
}

type keeperSettingsOutput struct {
	Body protoReply[hivev1.KeeperSettings, *hivev1.KeeperSettings]
}

type putKeeperSettingsInput struct {
	RawBody []byte `contentType:"application/json"`
}

// strictBody reads a request body with a generated Proto type and refuses
// unknown fields, so that a misspelled one is not taken for a success. The
// error never repeats the body.
func strictBody(raw []byte, m proto.Message) error {
	if err := (protojson.UnmarshalOptions{}).Unmarshal(raw, m); err != nil {
		return huma.Error422UnprocessableEntity("the body is not a valid " + string(m.ProtoReflect().Descriptor().Name()) + ", or has an unknown field")
	}
	return nil
}

// documentStrictBody replaces the binary request body that huma derives from
// RawBody for the PUT of path with the schema of m.
func documentStrictBody(api huma.API, path string, m proto.Message) {
	s := protoSchema(m)
	s.AdditionalProperties = false
	api.OpenAPI().Paths[path].Put.RequestBody = &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{"application/json": {Schema: s}}}
}

func runtimeEnvToProto(e *domain.RuntimeEnv) *hivev1.RuntimeEnv {
	return &hivev1.RuntimeEnv{Runtime: e.Runtime, Env: e.Env}
}

func keeperSettingsToProto(k domain.KeeperSettings) *hivev1.KeeperSettings {
	return &hivev1.KeeperSettings{DefaultKeeper: k.DefaultKeeper, DefaultLoginKeeper: k.DefaultLoginKeeper}
}

func runtimeEnvErr(err error) error {
	if errors.Is(err, domain.ErrInvalidRuntimeEnv) {
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return mapDomainErr(err)
}

// registerRuntimeEnvRoutes exposes the environment variables that the VMs of
// each runtime get (Proto runtime_env.proto). Unlike the runtime images they
// are for global administrators only, also to read. Errors, logs and audit
// events never hold a value.
func registerRuntimeEnvRoutes(api huma.API, catalog *replace.RuntimeEnvCatalog, authz *AuthzService) {
	tags := []string{"Runtime environment"}
	authorize := func(ctx context.Context) error {
		return authz.AuthorizeREST(ctx, "agent:manage", "")
	}
	const access = " Requires agent:manage on every team."

	huma.Register(api, huma.Operation{
		OperationID: "list-runtime-env",
		Method:      http.MethodGet,
		Path:        runtimeEnvPath,
		Summary:     "List the environment variables of every runtime",
		Description: "Every entry, ordered by runtime. An entry without variables is listed without env." + access,
		Tags:        tags,
		Errors:      []int{http.StatusForbidden},
	}, func(ctx context.Context, _ *struct{}) (*runtimeEnvListOutput, error) {
		if err := authorize(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		list, err := catalog.List(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := &hivev1.ListRuntimeEnvResponse{}
		for _, e := range list {
			resp.Runtimes = append(resp.Runtimes, runtimeEnvToProto(e))
		}
		out := &runtimeEnvListOutput{CacheControl: "private, no-store"}
		out.Body.Msg = resp
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-runtime-env",
		Method:      http.MethodPut,
		Path:        runtimeEnvPath + "/{runtime}",
		Summary:     "Replace the environment variables of a runtime",
		Description: "Creates the entry or replaces all of its variables; it takes effect without a restart of Hive. An empty env keeps an entry " +
			"without variables, so that the runtime doesn't get those of its alias (adjutant-openai and adjutant-native, openai and native). " +
			"422 for an invalid, reserved (ADJUTANT_AGENT_NAME) or secret-like variable name, and for an unknown field: these variables are not for secrets." + access,
		Tags:   tags,
		Errors: []int{http.StatusForbidden, http.StatusUnprocessableEntity},
		// strictBody checks it without repeating it.
		SkipValidateBody: true,
	}, func(ctx context.Context, input *putRuntimeEnvInput) (*runtimeEnvOutput, error) {
		if err := authorize(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		req := &hivev1.PutRuntimeEnvRequest{}
		if err := strictBody(input.RawBody, req); err != nil {
			return nil, err
		}
		e := &domain.RuntimeEnv{Runtime: input.Runtime, Env: req.GetEnv(), UpdatedBy: callerName(ctx)}
		if err := putRuntimeEnv(ctx, catalog, e); err != nil {
			return nil, runtimeEnvErr(err)
		}
		out := &runtimeEnvOutput{CacheControl: "private, no-store"}
		out.Body.Msg = runtimeEnvToProto(e)
		return out, nil
	})
	documentStrictBody(api, runtimeEnvPath+"/{runtime}", &hivev1.PutRuntimeEnvRequest{})

	huma.Register(api, huma.Operation{
		OperationID: "delete-runtime-env",
		Method:      http.MethodDelete,
		Path:        runtimeEnvPath + "/{runtime}",
		Summary:     "Remove the environment variables of a runtime",
		Description: "Removes the entry, so that the runtime gets the variables of its alias again, if that has an entry. " +
			"Takes effect without a restart of Hive. 404 without the entry." + access,
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
		Errors:        []int{http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, input *RuntimeEnvPathInput) (*struct{}, error) {
		if err := authorize(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := deleteRuntimeEnv(ctx, catalog, input.Runtime); err != nil {
			return nil, runtimeEnvErr(err)
		}
		return nil, nil
	})
}

// putRuntimeEnv stores e and records the names of its variables.
func putRuntimeEnv(ctx context.Context, catalog *replace.RuntimeEnvCatalog, e *domain.RuntimeEnv) error {
	if err := catalog.Put(ctx, e); err != nil {
		return err
	}
	auditTeam(ctx, "runtime_env.put", "", "", "runtime", e.Runtime, "names", e.Names())
	return nil
}

func deleteRuntimeEnv(ctx context.Context, catalog *replace.RuntimeEnvCatalog, runtime string) error {
	runtime, err := domain.NormalizeRuntimeEnvName(runtime)
	if err != nil {
		return err
	}
	if err := catalog.Delete(ctx, runtime); err != nil {
		return err
	}
	auditTeam(ctx, "runtime_env.delete", "", "", "runtime", runtime)
	return nil
}

// registerKeeperSettingsRoutes exposes the default keepers of model accounts
// (Proto keeper_settings.proto).
func registerKeeperSettingsRoutes(api huma.API, store domain.KeeperSettingsStore, authz *AuthzService) {
	tags := []string{"Settings"}

	huma.Register(api, huma.Operation{
		OperationID: "get-keeper-settings",
		Method:      http.MethodGet,
		Path:        keeperSettingsPath,
		Summary:     "Get the default keepers of model accounts",
		Description: "default_keeper keeps new openai-chatgpt accounts that name no keeper. default_login_keeper is only suggested by apps for " +
			"claude-acp, agy-acp, github-copilot and grok-acp accounts. An empty one is left out. Requires policy:manage or policy:admin.",
		Tags:   tags,
		Errors: []int{http.StatusForbidden},
	}, func(ctx context.Context, _ *struct{}) (*keeperSettingsOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin"); err != nil {
			return nil, mapDomainErr(err)
		}
		k, err := store.GetKeeperSettings(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &keeperSettingsOutput{}
		out.Body.Msg = keeperSettingsToProto(k)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-keeper-settings",
		Method:      http.MethodPut,
		Path:        keeperSettingsPath,
		Summary:     "Change the default keepers of model accounts",
		Description: "A field that is left out, or null, stays; an empty one is cleared. 422 when one of them isn't the name of a principal " +
			"(1 to 256 printable characters without spaces) or for an unknown field, and then nothing changes. " +
			"Takes effect without a restart; accounts that have a keeper keep it. Requires policy:manage or policy:admin.",
		Tags:   tags,
		Errors: []int{http.StatusForbidden, http.StatusUnprocessableEntity},
		// strictBody checks it without repeating it.
		SkipValidateBody: true,
	}, func(ctx context.Context, input *putKeeperSettingsInput) (*keeperSettingsOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin"); err != nil {
			return nil, mapDomainErr(err)
		}
		req := &hivev1.PutKeeperSettingsRequest{}
		if err := strictBody(input.RawBody, req); err != nil {
			return nil, err
		}
		k, err := updateKeeperSettings(ctx, store, domain.KeeperSettingsUpdate{DefaultKeeper: req.DefaultKeeper, DefaultLoginKeeper: req.DefaultLoginKeeper})
		if err != nil {
			return nil, mapDomainErr(err)
		}
		out := &keeperSettingsOutput{}
		out.Body.Msg = keeperSettingsToProto(k)
		return out, nil
	})
	documentStrictBody(api, keeperSettingsPath, &hivev1.PutKeeperSettingsRequest{})
}

func updateKeeperSettings(ctx context.Context, store domain.KeeperSettingsStore, u domain.KeeperSettingsUpdate) (domain.KeeperSettings, error) {
	k, err := store.UpdateKeeperSettings(ctx, u, callerName(ctx))
	if err == nil && !u.Empty() {
		auditTeam(ctx, "keeper_settings.put", "", "", "default_keeper", k.DefaultKeeper, "default_login_keeper", k.DefaultLoginKeeper)
	}
	return k, err
}
