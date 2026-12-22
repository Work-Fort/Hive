// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"

	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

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
	return &huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.hive.v1 ListRuntimeImagesResponse (snake_case ProtoJSON); images is left out when empty",
		Properties: map[string]*huma.Schema{
			"images": {Type: huma.TypeArray, Items: runtimeImageBody{}.Schema(r)},
		},
	}
}

// runtimeImageBody encodes a RuntimeImage as ProtoJSON.
type runtimeImageBody struct {
	*hivev1.RuntimeImage
}

func (b runtimeImageBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.RuntimeImage) }

func (runtimeImageBody) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{
		Type:        huma.TypeObject,
		Description: "workfort.hive.v1 RuntimeImage (snake_case ProtoJSON)",
		Properties: map[string]*huma.Schema{
			"runtime":  {Type: huma.TypeString, Description: "Runtime name, with aliases resolved (e.g. adjutant-acp for acp)"},
			"tool_set": {Type: huma.TypeString, Description: "Tool set (the variant in --runtime-images)"},
			"image":    {Type: huma.TypeString, Description: "Image reference, including its tag"},
		},
	}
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

// registerRuntimeImageRoutes exposes Hive's runtime → tool set → image map,
// so that dispatchers (Flow) start workers on the image Hive would pick. Both
// need profile:resolve. svc is nil without Nexus: the map is then empty.
func registerRuntimeImageRoutes(api huma.API, svc *replace.Service, authz *AuthzService) {
	tags := []string{"Runtime images"}

	huma.Register(api, huma.Operation{
		OperationID: "list-runtime-images",
		Method:      http.MethodGet,
		Path:        "/v1/runtime-images",
		Summary:     "List the image of every runtime and tool set",
		Description: "The whole --runtime-images map, ordered by runtime and tool set. Requires profile:resolve.",
		Tags:        tags,
	}, func(ctx context.Context, _ *struct{}) (*RuntimeImagesOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", "profile:resolve"); err != nil {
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
			"as when an agent changes runtime. 404 (a RuntimeImageNotFound body) when no image fits; 400 for a bad request. Requires profile:resolve.",
		Tags:   tags,
		Errors: []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound},
	}, func(ctx context.Context, input *ResolveRuntimeImageInput) (*RuntimeImageOutput, error) {
		if err := authz.AuthorizeRESTAny(ctx, "", "profile:resolve"); err != nil {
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
}
