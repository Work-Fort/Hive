// SPDX-License-Identifier: Apache-2.0
package nexus

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	nexusv1 "github.com/Work-Fort/Proto/gen/go/workfort/nexus/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
)

// ForVerifiedNode is ForNode for calls that carry an enrollment token: nothing
// is sent before verify accepted the server's certificate, which must also be
// valid for nodeURL under roots. The connections are not shared with other
// clients.
func (c *Client) ForVerifiedNode(nodeURL string, roots *x509.CertPool, verify func(tls.ConnectionState) error) (*Client, error) {
	node, err := c.ForNode(nodeURL)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(node.base, "https://") || roots == nil || verify == nil {
		return nil, errors.New("a verified nexus node needs an https URL, a CA and an identity")
	}
	tr := c.http.Transport.(*http.Transport).Clone()
	tr.TLSClientConfig.RootCAs = roots
	tr.TLSClientConfig.VerifyConnection = verify
	hc := *c.http
	hc.Transport = tr
	node.http = &hc
	return node, nil
}

func credentialPath(driveID string) string {
	return "/v1/drives/" + url.PathEscape(driveID) + "/credential"
}

func (c *Client) credential(ctx context.Context, op, method, path string, body any, driveID, enrollmentID string, out interface {
	GetCredential() *nexusv1.DriveCredential
}) (*nexusv1.DriveCredential, error) {
	var err error
	switch m := out.(type) {
	case *nexusv1.EnrollDriveCredentialResponse:
		// Nexus might echo the token.
		err = c.do(ctx, op, method, path, true, body, m)
	case *nexusv1.GetDriveCredentialStatusResponse:
		err = c.do(ctx, op, method, path, false, body, m)
	case *nexusv1.RetireDriveCredentialResponse:
		err = c.do(ctx, op, method, path, false, body, m)
	}
	if err != nil {
		return nil, err
	}
	cred := out.GetCredential()
	if cred.GetDriveId() != driveID || cred.GetEnrollmentId() != enrollmentID {
		return nil, fmt.Errorf("nexus %s: the response names another credential", op)
	}
	return cred, nil
}

// EnrollDriveCredential has the node make a key on the drive and get its
// certificate. Use it only on a client of ForVerifiedNode.
func (c *Client) EnrollDriveCredential(ctx context.Context, e domain.DriveEnrollment) error {
	body, err := wire.Marshal(&nexusv1.EnrollDriveCredentialRequest{
		IdempotencyKey: e.IdempotencyKey, DriveId: e.DriveID, EnrollmentId: e.EnrollmentID, NodeId: e.NodeID, PrincipalId: e.PrincipalID,
		SubjectCommonName: e.CommonName, DnsSans: e.DNSNames, EnrollmentToken: e.Token,
	})
	if err != nil {
		return errors.New("nexus enroll drive credential: encode request")
	}
	_, err = c.credential(ctx, "enroll drive credential", http.MethodPost, credentialPath(e.DriveID), json.RawMessage(body),
		e.DriveID, e.EnrollmentID, &nexusv1.EnrollDriveCredentialResponse{})
	return err
}

// DriveCredentialStatus returns the state of the credential,
// DriveCredentialNone when the node has none for the enrollment.
func (c *Client) DriveCredentialStatus(ctx context.Context, driveID, enrollmentID string) (domain.DriveCredentialState, error) {
	cred, err := c.credential(ctx, "drive credential status", http.MethodGet, credentialPath(driveID)+"?enrollment_id="+url.QueryEscape(enrollmentID), nil,
		driveID, enrollmentID, &nexusv1.GetDriveCredentialStatusResponse{})
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return domain.DriveCredentialNone, nil
	}
	if err != nil {
		return domain.DriveCredentialNone, err
	}
	switch cred.GetStatus() {
	case nexusv1.DriveCredentialStatus_DRIVE_CREDENTIAL_STATUS_PENDING:
		return domain.DriveCredentialPending, nil
	case nexusv1.DriveCredentialStatus_DRIVE_CREDENTIAL_STATUS_FAILED, nexusv1.DriveCredentialStatus_DRIVE_CREDENTIAL_STATUS_RETIRED,
		nexusv1.DriveCredentialStatus_DRIVE_CREDENTIAL_STATUS_UNKNOWN_OUTCOME:
		return domain.DriveCredentialStopped, nil
	}
	return domain.DriveCredentialOther, nil
}

// RetireDriveCredential has the node stop renewing the credential and remove
// it from the drive.
func (c *Client) RetireDriveCredential(ctx context.Context, r domain.DriveRetirement) error {
	body, err := wire.Marshal(&nexusv1.RetireDriveCredentialRequest{IdempotencyKey: r.IdempotencyKey, DriveId: r.DriveID, EnrollmentId: r.EnrollmentID})
	if err != nil {
		return errors.New("nexus retire drive credential: encode request")
	}
	_, err = c.credential(ctx, "retire drive credential", http.MethodPost, credentialPath(r.DriveID)+"/retire", json.RawMessage(body),
		r.DriveID, r.EnrollmentID, &nexusv1.RetireDriveCredentialResponse{})
	return err
}

// CSRIssuer says whether the node can enroll drive credentials. An older Nexus
// doesn't say it, which counts as unavailable.
func (c *Client) CSRIssuer(ctx context.Context) (domain.NodeCSRIssuer, error) {
	var out nexusv1.NodeStatus
	if err := c.do(ctx, "node status", http.MethodGet, "/v1/node/status", false, nil, &out); err != nil {
		return domain.NodeCSRIssuer{}, err
	}
	i := out.GetCsrIssuer()
	return domain.NodeCSRIssuer{Available: i.GetAvailable(), NodeID: i.GetNodeId(), UnavailableReason: i.GetUnavailableReason()}, nil
}
