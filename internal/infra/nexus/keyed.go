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

	"github.com/Work-Fort/Hive/internal/domain"
)

var _ domain.RemoteAPIError = (*APIError)(nil)

// HTTPStatus implements domain.RemoteAPIError.
func (e *APIError) HTTPStatus() int { return e.Status }

// Answer implements domain.RemoteAPIError.
func (e *APIError) Answer() domain.RemoteAnswer {
	return domain.RemoteAnswer{Status: e.Status, Detail: e.Detail, Check: e.Check, RetryAfterSec: e.RetryAfter}
}

// Refusal implements domain.RemoteAPIError.
func (e *APIError) Refusal() (code domain.RefusalCode, ok bool) {
	if e.Status < 400 || e.Status >= 500 ||
		e.Status == http.StatusRequestTimeout || e.Status == http.StatusTooManyRequests {
		return domain.RefusalOther, false
	}
	switch e.Provisioning {
	case commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_OUTCOME_UNKNOWN,
		commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_OPERATION_IN_PROGRESS:
		return domain.RefusalOther, false
	case commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_RESOURCE_NAME_TAKEN:
		return domain.RefusalNameTaken, true
	case commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_LIMIT_EXCEEDED:
		return domain.RefusalLimitExceeded, true
	case commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_RESOURCE_IN_USE:
		return domain.RefusalInUse, true
	case commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_RESOURCE_CHANGED:
		return domain.RefusalChanged, true
	case commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_DELEGATION_DENIED:
		return domain.RefusalDenied, true
	}
	return domain.RefusalOther, true
}

// CreateDrive creates a drive once per idempotency key: a repeated call
// returns the first drive with the revision from its creation. A Nexus that
// doesn't know the route answers 404; it is never asked without a key.
func (c *Client) CreateDrive(ctx context.Context, d domain.NewDrive) (domain.CreatedDrive, error) {
	if d.IdempotencyKey == "" {
		return domain.CreatedDrive{}, errors.New("nexus create drive: no idempotency key")
	}
	out := &nexusv1.CreateDriveResponse{}
	if err := c.keyed(ctx, "create drive", "/v1/keyed/drives", &nexusv1.CreateDriveRequest{
		Name: d.Name, Size: d.Size, MountPath: d.MountPath, Tags: d.Tags, IdempotencyKey: d.IdempotencyKey,
	}, out); err != nil {
		return domain.CreatedDrive{}, err
	}
	if out.GetDrive().GetId() == "" || out.GetRevision() <= 0 {
		return domain.CreatedDrive{}, errors.New("nexus create drive: no drive ID or revision in the response")
	}
	return domain.CreatedDrive{ID: out.GetDrive().GetId(), Revision: out.GetRevision()}, nil
}

// ConditionalDeleteDrive removes a drive that was never used or changed since
// the call with the expected key created it. A drive that is gone already
// counts as removed.
func (c *Client) ConditionalDeleteDrive(ctx context.Context, d domain.DriveDeletion) error {
	if d.DriveID == "" || d.IdempotencyKey == "" || d.ExpectedIdempotencyKey == "" || d.ExpectedRevision <= 0 {
		return errors.New("nexus conditional delete of a drive: incomplete request")
	}
	out := &nexusv1.ConditionalDeleteDriveResponse{}
	path := "/v1/keyed/drives/" + url.PathEscape(d.DriveID) + "/conditional-delete"
	if err := c.keyed(ctx, "conditional delete of a drive", path, &nexusv1.ConditionalDeleteDriveRequest{
		IdempotencyKey: d.IdempotencyKey, DriveId: d.DriveID, ExpectedIdempotencyKey: d.ExpectedIdempotencyKey, ExpectedRevision: d.ExpectedRevision,
	}, out); err != nil {
		return err
	}
	if out.GetDriveId() != d.DriveID {
		return errors.New("nexus conditional delete of a drive: the response names another drive")
	}
	return nil
}

func (c *Client) keyed(ctx context.Context, op, path string, in, out proto.Message) error {
	body, err := wire.Marshal(in)
	if err != nil {
		return fmt.Errorf("nexus %s: encode request", op)
	}
	return c.do(ctx, op, http.MethodPost, path, false, json.RawMessage(body), out)
}
