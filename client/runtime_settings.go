// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"net/http"
	"net/url"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
)

const (
	runtimeEnvPath     = "/v1/runtime-env"
	keeperSettingsPath = "/v1/settings/keepers"
)

// ListRuntimeEnv returns the non-secret environment variables of every
// runtime. Requires agent:manage on every team.
func (c *Client) ListRuntimeEnv(ctx context.Context) (*hivev1.ListRuntimeEnvResponse, error) {
	out := &hivev1.ListRuntimeEnvResponse{}
	return out, c.do(ctx, http.MethodGet, runtimeEnvPath, nil, out)
}

// PutRuntimeEnv replaces all environment variables of runtime and returns the
// stored entry. An empty env keeps an entry without variables. The variables
// must not be secrets. Requires agent:manage on every team.
func (c *Client) PutRuntimeEnv(ctx context.Context, runtime string, env map[string]string) (*hivev1.RuntimeEnv, error) {
	out := &hivev1.RuntimeEnv{}
	return out, c.do(ctx, http.MethodPut, runtimeEnvPath+"/"+url.PathEscape(runtime), &hivev1.PutRuntimeEnvRequest{Env: env}, out)
}

// DeleteRuntimeEnv removes the entry of runtime. Without one the error
// matches ErrNotFound. Requires agent:manage on every team.
func (c *Client) DeleteRuntimeEnv(ctx context.Context, runtime string) error {
	return c.do(ctx, http.MethodDelete, runtimeEnvPath+"/"+url.PathEscape(runtime), nil, nil)
}

// GetKeeperSettings returns the default keepers of model accounts. Requires
// policy:manage or policy:admin.
func (c *Client) GetKeeperSettings(ctx context.Context) (*hivev1.KeeperSettings, error) {
	out := &hivev1.KeeperSettings{}
	return out, c.do(ctx, http.MethodGet, keeperSettingsPath, nil, out)
}

// PutKeeperSettings changes the default keepers and returns them: a nil field
// of req stays and an empty one is cleared. Requires policy:manage
// or policy:admin.
func (c *Client) PutKeeperSettings(ctx context.Context, req *hivev1.PutKeeperSettingsRequest) (*hivev1.KeeperSettings, error) {
	out := &hivev1.KeeperSettings{}
	return out, c.do(ctx, http.MethodPut, keeperSettingsPath, req, out)
}
