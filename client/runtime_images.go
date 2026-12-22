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
