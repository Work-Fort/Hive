// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
)

// ListRuntimeImages returns Hive's whole runtime → tool set → image map.
// Requires profile:resolve.
func (c *Client) ListRuntimeImages(ctx context.Context) (*hivev1.ListRuntimeImagesResponse, error) {
	out := &hivev1.ListRuntimeImagesResponse{}
	return out, c.do(ctx, http.MethodGet, "/v1/runtime-images", nil, out)
}

// ResolveRuntimeImage returns the image of req.Runtime with req.ToolSet, or
// with the tool set of req.CurrentImage; set exactly one of the two. When no
// image fits, the error matches ErrNotFound. Requires profile:resolve.
func (c *Client) ResolveRuntimeImage(ctx context.Context, req *hivev1.ResolveRuntimeImageRequest) (*hivev1.RuntimeImage, error) {
	q := url.Values{"runtime": {req.GetRuntime()}}
	if req.GetToolSet() != "" {
		q.Set("tool_set", req.GetToolSet())
	}
	if req.GetCurrentImage() != "" {
		q.Set("current_image", req.GetCurrentImage())
	}
	out := &hivev1.RuntimeImage{}
	return out, c.doWithQuery(ctx, http.MethodGet, "/v1/runtime-images/resolve", q, out)
}

// runtimeImagePath is the path of one entry.
func runtimeImagePath(runtime, toolSet string) string {
	return "/v1/runtime-images/" + url.PathEscape(runtime) + "/" + url.PathEscape(toolSet)
}

// PutRuntimeImage sets the image of runtime with toolSet (create or replace)
// and returns the stored entry, with the names in lower case. Requires
// agent:manage on every team.
func (c *Client) PutRuntimeImage(ctx context.Context, runtime, toolSet, image string) (*hivev1.RuntimeImage, error) {
	out := &hivev1.RuntimeImage{}
	body := &hivev1.RuntimeImage{Image: image}
	return out, c.do(ctx, http.MethodPut, runtimeImagePath(runtime, toolSet), body, out)
}

// DeleteRuntimeImage removes the image of runtime with toolSet. Requires
// agent:manage on every team.
func (c *Client) DeleteRuntimeImage(ctx context.Context, runtime, toolSet string) error {
	return c.do(ctx, http.MethodDelete, runtimeImagePath(runtime, toolSet), nil, nil)
}
