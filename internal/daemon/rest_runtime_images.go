// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

// runtimeImagesBody encodes a ListRuntimeImagesResponse as ProtoJSON.
type runtimeImagesBody struct {
	*hivev1.ListRuntimeImagesResponse
}

func (b runtimeImagesBody) MarshalJSON() ([]byte, error) {
	return wire.Marshal(b.ListRuntimeImagesResponse)
}

func (runtimeImagesBody) Schema(r huma.Registry) *huma.Schema {
	return tagProto(&huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.hive.v1 ListRuntimeImagesResponse (snake_case ProtoJSON); images is left out when empty",
		Properties: map[string]*huma.Schema{
			"images": {Type: huma.TypeArray, Items: runtimeImageBody{}.Schema(r)},
		},
	}, &hivev1.ListRuntimeImagesResponse{})
}

// runtimeImageBody encodes a RuntimeImage as ProtoJSON.
type runtimeImageBody struct {
	*hivev1.RuntimeImage
}

func (b runtimeImageBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.RuntimeImage) }

func (runtimeImageBody) Schema(huma.Registry) *huma.Schema {
	return tagProto(&huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.hive.v1 RuntimeImage (snake_case ProtoJSON)",
		Properties: map[string]*huma.Schema{
			"runtime":  {Type: huma.TypeString, Description: "Runtime name, with aliases resolved (e.g. adjutant-acp for acp)"},
			"tool_set": {Type: huma.TypeString, Description: "Tool set (the variant)"},
			"image":    {Type: huma.TypeString, Description: "Image reference, including its tag"},
		},
	}, &hivev1.RuntimeImage{})
}

// runtimeImageNotFound is the 404 of GET /v1/runtime-images/resolve: a
// workfort.hive.v1 RuntimeImageNotFound, which is a problem body plus what
// was looked up.
type runtimeImageNotFound struct {
	*hivev1.RuntimeImageNotFound
}

func (e runtimeImageNotFound) Error() string  { return e.Detail }
func (e runtimeImageNotFound) GetStatus() int { return http.StatusNotFound }
func (e runtimeImageNotFound) MarshalJSON() ([]byte, error) {
	return wire.Marshal(e.RuntimeImageNotFound)
}

type RuntimeImagesOutput struct {
	Body runtimeImagesBody
}

type ResolveRuntimeImageInput struct {
	Runtime      string `query:"runtime" doc:"Runtime to run; aliases such as acp or native are accepted. Required."`
	ToolSet      string `query:"tool_set" doc:"Tool set (variant) the image must have. Set this or current_image."`
	CurrentImage string `query:"current_image" doc:"Image in use now: Hive answers with the image of its tool set for runtime. Set this or tool_set."`
}

type RuntimeImageOutput struct {
	Body runtimeImageBody
}

func runtimeImageToProto(i replace.RuntimeImage) *hivev1.RuntimeImage {
	return &hivev1.RuntimeImage{Runtime: i.Runtime, ToolSet: i.ToolSet, Image: i.Image}
}

type RuntimeImagePathInput struct {
	Runtime string `path:"runtime" doc:"Runtime name (case-insensitive, stored in lower case)"`
	ToolSet string `path:"tool_set" doc:"Tool set (variant) name (case-insensitive, stored in lower case)"`
}

type PutRuntimeImageInput struct {
	RuntimeImagePathInput
	Body putRuntimeImageBody
}

// putRuntimeImageBody decodes a workfort.hive.v1 RuntimeImage. Only image is
// needed; runtime and tool_set, when set, must match the path.
type putRuntimeImageBody struct {
	*hivev1.RuntimeImage
}

func (b *putRuntimeImageBody) UnmarshalJSON(data []byte) error {
	b.RuntimeImage = &hivev1.RuntimeImage{}
	return wire.Unmarshal(data, b.RuntimeImage)
}

func (putRuntimeImageBody) Schema(r huma.Registry) *huma.Schema {
	s := runtimeImageBody{}.Schema(r)
	s.Required = []string{"image"}
	return s
}

// runtimeImageCapabilities may read the map: dispatchers (profile:resolve)
// and the people and agents who manage agents.
var runtimeImageCapabilities = []string{"profile:resolve", "agent:read", "agent:manage"}

// registerRuntimeImageRoutes exposes Hive's runtime → tool set → image map,
// so that dispatchers (Flow) start workers on the image Hive would pick, and
// lets agent:manage holders (org-wide) change it. Reading needs
// profile:resolve, agent:read or agent:manage. svc is nil without Nexus:
// lookups then read catalog directly.
func registerRuntimeImageRoutes(api huma.API, svc *replace.Service, catalog *replace.RuntimeImageCatalog, authz *AuthzService) {
	tags := []string{"Runtime images"}
	if svc == nil {
		svc = replace.New(replace.Config{Catalog: catalog})
	}

	huma.Register(api, huma.Operation{
		OperationID: "list-runtime-images",
		Method:      http.MethodGet,
		Path:        "/v1/runtime-images",
		Summary:     "List the image of every runtime and tool set",
		Description: "The whole runtime → tool set → image map, ordered by runtime and tool set. Requires profile:resolve, agent:read or agent:manage.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*RuntimeImagesOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", runtimeImageCapabilities...); err != nil {
			return nil, mapDomainErr(err)
		}
		images, err := svc.ListRuntimeImages(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		resp := &hivev1.ListRuntimeImagesResponse{Images: make([]*hivev1.RuntimeImage, len(images))}
		for i, img := range images {
			resp.Images[i] = runtimeImageToProto(img)
		}
		return &RuntimeImagesOutput{Body: runtimeImagesBody{resp}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "resolve-runtime-image",
		Method:      http.MethodGet,
		Path:        "/v1/runtime-images/resolve",
		Summary:     "Find the image of a runtime with a tool set",
		Description: "Set runtime and exactly one of tool_set and current_image. With current_image, Hive finds its tool set " +
			"(an exact match first, then the repository without tag or digest) and answers with that tool set's image for runtime, " +
			"as when an agent changes runtime. 404 (a RuntimeImageNotFound body) when no image fits; 400 for a bad request. " +
			"Requires profile:resolve, agent:read or agent:manage.",
		Tags:   tags,
		Errors: []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound},
	}, func(ctx context.Context, input *ResolveRuntimeImageInput) (*RuntimeImageOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", runtimeImageCapabilities...); err != nil {
			return nil, mapDomainErr(err)
		}
		img, err := svc.ResolveRuntimeImage(ctx, input.Runtime, input.ToolSet, input.CurrentImage)
		var nf *replace.NoRuntimeImageError
		switch {
		case errors.As(err, &nf):
			return nil, runtimeImageNotFound{&hivev1.RuntimeImageNotFound{
				Title: http.StatusText(http.StatusNotFound), Status: http.StatusNotFound,
				Detail: nf.Detail, Runtime: nf.Runtime, ToolSet: nf.ToolSet,
			}}
		case errors.Is(err, replace.ErrRuntimeImageRequest):
			return nil, huma.Error400BadRequest(err.Error())
		case err != nil:
			return nil, mapDomainErr(err)
		}
		return &RuntimeImageOutput{Body: runtimeImageBody{runtimeImageToProto(img)}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "put-runtime-image",
		Method:      http.MethodPut,
		Path:        "/v1/runtime-images/{runtime}/{tool_set}",
		Summary:     "Set the image of a runtime with a tool set",
		Description: "Creates or replaces one entry; it takes effect without a restart. Names are case-insensitive. " +
			"409 when another runtime or tool set has the image (every image belongs to one only); 422 for an empty name or an image with whitespace. " +
			"Requires agent:manage on every team.",
		Tags:   tags,
		Errors: []int{http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity},
	}, func(ctx context.Context, input *PutRuntimeImageInput) (*RuntimeImageOutput, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		body := input.Body.RuntimeImage
		if body == nil {
			body = &hivev1.RuntimeImage{}
		}
		if (body.GetRuntime() != "" && !strings.EqualFold(body.GetRuntime(), input.Runtime)) ||
			(body.GetToolSet() != "" && !strings.EqualFold(body.GetToolSet(), input.ToolSet)) {
			return nil, huma.Error422UnprocessableEntity("runtime and tool_set in the body must match the path")
		}
		img := &domain.RuntimeImage{Runtime: input.Runtime, ToolSet: input.ToolSet, Image: body.GetImage(), UpdatedBy: callerName(ctx)}
		if err := catalog.Put(ctx, img); err != nil {
			return nil, runtimeImageErr(err)
		}
		auditTeam(ctx, "runtime_image.put", "", "", "runtime", img.Runtime, "tool_set", img.ToolSet, "image", img.Image)
		return &RuntimeImageOutput{Body: runtimeImageBody{&hivev1.RuntimeImage{Runtime: img.Runtime, ToolSet: img.ToolSet, Image: img.Image}}}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-runtime-image",
		Method:        http.MethodDelete,
		Path:          "/v1/runtime-images/{runtime}/{tool_set}",
		Summary:       "Remove the image of a runtime with a tool set",
		Description:   "Takes effect without a restart. 404 without the entry. Requires agent:manage on every team.",
		DefaultStatus: http.StatusNoContent,
		Tags:          tags,
		Errors:        []int{http.StatusForbidden, http.StatusNotFound},
	}, func(ctx context.Context, input *RuntimeImagePathInput) (*struct{}, error) {
		if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := catalog.Delete(ctx, input.Runtime, input.ToolSet); err != nil {
			return nil, runtimeImageErr(err)
		}
		auditTeam(ctx, "runtime_image.delete", "", "", "runtime", strings.ToLower(input.Runtime), "tool_set", strings.ToLower(input.ToolSet))
		return nil, nil
	})
}

func runtimeImageErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrInvalidRuntimeImage):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, domain.ErrAlreadyExists):
		return huma.Error409Conflict(err.Error())
	}
	return mapDomainErr(err)
}
