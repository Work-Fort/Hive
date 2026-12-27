// SPDX-License-Identifier: Apache-2.0
package nexus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	nexusv1 "github.com/Work-Fort/Proto/gen/go/workfort/nexus/v1"
	"github.com/Work-Fort/Proto/wire"
	"google.golang.org/protobuf/proto"
)

// Refused reports whether Nexus answered that it did not do a keyed call,
// with its reason. Any other error leaves the outcome unknown: the request
// may have taken effect, so it must be repeated with the same key and never
// with a new one.
func Refused(err error) (code commonv1.ProvisioningErrorCode, ok bool) {
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status < 400 || ae.Status >= 500 ||
		ae.Status == http.StatusRequestTimeout || ae.Status == http.StatusTooManyRequests {
		return 0, false
	}
	switch ae.Provisioning {
	case commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_OUTCOME_UNKNOWN,
		commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_OPERATION_IN_PROGRESS:
		return 0, false
	}
	return ae.Provisioning, true
}

// CreateDrive creates a drive once per idempotency key: a repeated call
// returns the first drive with the revision from its creation. A Nexus that
// doesn't know the route answers 404; it is never asked without a key.
func (c *Client) CreateDrive(ctx context.Context, req *nexusv1.CreateDriveRequest) (*nexusv1.CreateDriveResponse, error) {
	if req.GetIdempotencyKey() == "" {
		return nil, errors.New("nexus create drive: no idempotency key")
	}
	out := &nexusv1.CreateDriveResponse{}
	if err := c.keyed(ctx, "create drive", "/v1/keyed/drives", req, out); err != nil {
		return nil, err
	}
	if out.GetDrive().GetId() == "" || out.GetRevision() <= 0 {
		return nil, errors.New("nexus create drive: no drive ID or revision in the response")
	}
	return out, nil
}

// ConditionalDeleteDrive removes a drive that was never used or changed since
// the call with the expected key created it.
func (c *Client) ConditionalDeleteDrive(ctx context.Context, req *nexusv1.ConditionalDeleteDriveRequest) (*nexusv1.ConditionalDeleteDriveResponse, error) {
	if req.GetDriveId() == "" || req.GetIdempotencyKey() == "" || req.GetExpectedIdempotencyKey() == "" || req.GetExpectedRevision() <= 0 {
		return nil, errors.New("nexus conditional delete of a drive: incomplete request")
	}
	out := &nexusv1.ConditionalDeleteDriveResponse{}
	path := "/v1/keyed/drives/" + url.PathEscape(req.GetDriveId()) + "/conditional-delete"
	if err := c.keyed(ctx, "conditional delete of a drive", path, req, out); err != nil {
		return nil, err
	}
	if out.GetDriveId() != req.GetDriveId() {
		return nil, errors.New("nexus conditional delete of a drive: the response names another drive")
	}
	return out, nil
}

func (c *Client) keyed(ctx context.Context, op, path string, in, out proto.Message) error {
	body, err := wire.Marshal(in)
	if err != nil {
		return fmt.Errorf("nexus %s: encode request", op)
	}
	return c.do(ctx, op, http.MethodPost, path, false, json.RawMessage(body), out)
}
