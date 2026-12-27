// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"time"
)

// EnrollmentStatus is the state of an AgentEnrollment (workfort.hive.v1
// AgentEnrollmentStatus).
type EnrollmentStatus string

const (
	EnrollmentPending  EnrollmentStatus = "pending"
	EnrollmentEnrolled EnrollmentStatus = "enrolled"
	// EnrollmentUnknown: the CA may have issued a certificate that Hive
	// doesn't know. Nothing is signed until that is reconciled, or until the
	// certificate would have expired.
	EnrollmentUnknown EnrollmentStatus = "unknown_outcome"
	EnrollmentFailed  EnrollmentStatus = "failed"
	// EnrollmentRevoking is fenced for good: nothing is signed or renewed. An
	// old certificate or its sessions may still be accepted somewhere.
	EnrollmentRevoking EnrollmentStatus = "revocation_pending"
	EnrollmentRevoked  EnrollmentStatus = "revoked"
	EnrollmentWaiting  EnrollmentStatus = "waiting_for_user"
)

// EnrollmentMode is how agents get their credential.
type EnrollmentMode string

const (
	EnrollmentHostCSR  EnrollmentMode = "host_csr"
	EnrollmentLocalKey EnrollmentMode = "local_api_key"
	EnrollmentManual   EnrollmentMode = "manual"
)

// AgentEnrollment is the credential of one agent. It outlives the agent's
// record: an agent with the same ID must not meet the old one's certificate.
type AgentEnrollment struct {
	ID      string
	AgentID string
	TeamID  string
	Mode    EnrollmentMode
	Status  EnrollmentStatus
	// NodeID, NodeURL, DriveID, CommonName and DNSName are set with
	// EnrollmentHostCSR. A certificate has exactly these two names.
	NodeID     string
	NodeURL    string
	DriveID    string
	CommonName string
	DNSName    string
	// TokenHash is the SHA-256 of the unused single-use token; empty without.
	TokenHash    string
	TokenExpires time.Time
	// APIKeyID is set with EnrollmentLocalKey.
	APIKeyID string
	// The certificate that was issued last.
	CertSerial   string
	CertSHA256   string
	CertNotAfter time.Time
	// Revision counts certificates, fences and failures.
	Revision int64
	Detail   string
	// SessionsClosed is when an operator confirmed that no service accepts
	// the old certificates or has a session of them left. Zero: not yet.
	SessionsClosed time.Time
	// NodeRetired: the node confirmed that it dropped the credential.
	NodeRetired bool
}

// ReactivationBlocked reports whether an old credential may still be accepted.
func (e *AgentEnrollment) ReactivationBlocked() bool { return e.Status == EnrollmentRevoking }

// States of an EnrollmentSigning.
const (
	// SigningDispatched: the CA may have been asked.
	SigningDispatched = "dispatched"
	SigningIssued     = "issued"
	SigningUnknown    = "unknown"
	// SigningRefused: the CA issued nothing, or an operator settled it.
	SigningRefused = "refused"
	// SigningLapsed: whatever the CA issued has expired.
	SigningLapsed = "lapsed"
)

// EnrollmentSigning is one request to the CA. It is stored before the CA is
// asked.
type EnrollmentSigning struct {
	OperationID    string
	EnrollmentID   string
	CSRFingerprint string
	// CurrentSerial is the certificate that a renewal replaces; empty for the
	// first one.
	CurrentSerial string
	State         string
	LeaseUntil    time.Time
	// MaxNotAfter is the latest time a certificate could expire.
	MaxNotAfter time.Time
	Certificate IssuedCertificate
	RevokedAt   time.Time
}

// SigningClaim asks for one certificate of an enrollment.
type SigningClaim struct {
	OperationID    string
	EnrollmentID   string
	NodeID         string
	AgentID        string
	DriveID        string
	CSRFingerprint string
	// TokenHash is empty without a token. Renewals have none.
	TokenHash     string
	Renewal       bool
	CurrentSerial string
	MaxNotAfter   time.Time
	Now           time.Time
	Lease         time.Duration
}

// IssuedCertificate is a certificate of the CA. All of it is public.
type IssuedCertificate struct {
	// CertificatePEM has the certificate and its intermediates.
	CertificatePEM string
	// CAPEM has the CA certificates to trust.
	CAPEM string
	// Serial and SHA256 are lowercase hex.
	Serial    string
	SHA256    string
	NotBefore time.Time
	NotAfter  time.Time
}

// CSRSigning is a request to a CSRIssuer.
type CSRSigning struct {
	// OperationID names the request at a CA that can look it up.
	OperationID string
	CSRPEM      string
	// CommonName and DNSNames are the only names the certificate may have.
	CommonName string
	DNSNames   []string
	// NotAfter is the latest expiry.
	NotAfter time.Time
}

// ErrIssuerRefused: the CA certainly issued nothing. After any other error of
// SignCSR it may have.
var ErrIssuerRefused = errors.New("the certificate authority refused the request")

// CSRIssuer has certificates signed by a CA. Hive never has the CA's key.
type CSRIssuer interface {
	// Check reports whether the CA can be used now.
	Check(ctx context.Context) error
	// SignCSR fills in only CertificatePEM and CAPEM.
	SignCSR(ctx context.Context, req CSRSigning) (*IssuedCertificate, error)
	// RevokeSerial revokes a certificate; one that is revoked already is no
	// error.
	RevokeSerial(ctx context.Context, serial string) error
}

// OperationLookup is an optional part of a CSRIssuer whose CA can say what an
// operation issued. Any error means that it can't.
type OperationLookup interface {
	LookupOperation(ctx context.Context, operationID string) (*IssuedCertificate, error)
}

// EnrollmentStore persists enrollments. Each method is one transaction.
type EnrollmentStore interface {
	// BeginAgentEnrollment records call and creates e, unless call was
	// recorded before: then it returns that call's enrollment as it is now,
	// with replayed set. ErrResourceInUse: the agent has another enrollment
	// that isn't over.
	BeginAgentEnrollment(ctx context.Context, call ProvisioningCall, e *AgentEnrollment) (out *AgentEnrollment, replayed bool, err error)
	GetAgentEnrollment(ctx context.Context, id string) (*AgentEnrollment, error)
	// ListAgentEnrollments filters by agent and status; empty is all.
	ListAgentEnrollments(ctx context.Context, agentID string, status EnrollmentStatus) ([]*AgentEnrollment, error)
	// SetEnrollmentToken replaces the token of a pending enrollment for which
	// nothing was signed yet; otherwise ErrResourceChanged.
	SetEnrollmentToken(ctx context.Context, id, hash string, expires time.Time) error
	// SetEnrollmentAPIKey names the key of a pending local enrollment.
	SetEnrollmentAPIKey(ctx context.Context, id, keyID string) error
	// FinishPendingEnrollment moves a pending enrollment, for which nothing
	// was signed, to status. Any other enrollment stays as it is.
	FinishPendingEnrollment(ctx context.Context, id string, status EnrollmentStatus, detail string) error

	// BeginSigning checks the claim against the enrollment and the live
	// agent, and claims the token. dispatch says that the caller must now ask
	// the CA. Otherwise the signing was recorded before, or is nil while the
	// outcome of another one is unknown. ErrDelegationDenied: nothing may be
	// signed.
	BeginSigning(ctx context.Context, c SigningClaim) (e *AgentEnrollment, s *EnrollmentSigning, dispatch bool, err error)
	// FinishSigning records what became of a signing that was dispatched or
	// unknown: SigningIssued with cert, SigningUnknown or SigningRefused. A
	// fenced enrollment stays fenced.
	FinishSigning(ctx context.Context, operationID, state string, cert *IssuedCertificate) (*AgentEnrollment, error)
	ListEnrollmentSignings(ctx context.Context, enrollmentID string) ([]*EnrollmentSigning, error)
	// ListStaleSignings returns dispatched signings whose lease ended.
	ListStaleSignings(ctx context.Context, now time.Time) ([]*EnrollmentSigning, error)
	// LapseSignings ends the wait for signings whose certificate would have
	// expired before now.
	LapseSignings(ctx context.Context, now time.Time) error
	// ReconcileEnrollment records an operator's word that no unknown
	// certificate of the enrollment is valid.
	ReconcileEnrollment(ctx context.Context, id string) (*AgentEnrollment, error)

	// RevokeEnrollment fences the enrollment and records call.
	RevokeEnrollment(ctx context.Context, call ProvisioningCall, id string) (*AgentEnrollment, error)
	MarkSigningRevoked(ctx context.Context, operationID string, at time.Time) error
	MarkNodeRetired(ctx context.Context, id string) error
	// ConfirmSessionsClosed records an operator's word (see
	// AgentEnrollment.SessionsClosed). ErrResourceInUse while a certificate
	// is neither revoked nor expired.
	ConfirmSessionsClosed(ctx context.Context, id string, now time.Time) error
	// SettleRevocation makes a fenced enrollment revoked once nothing accepts
	// its certificates: each is revoked or expired, and their sessions are
	// closed. Sessions count as closed when an operator confirmed it, or
	// sessionGrace (zero: never) after the last expiry.
	SettleRevocation(ctx context.Context, id string, now time.Time, sessionGrace time.Duration) (*AgentEnrollment, error)

	// ReactivationBlocked reports whether an old credential of the agent may
	// still be accepted.
	ReactivationBlocked(ctx context.Context, agentID string) (bool, error)
	// CertificateFenced reports whether Hive issued the certificate for an
	// enrollment that ended.
	CertificateFenced(ctx context.Context, sha256 string) (bool, error)
}
