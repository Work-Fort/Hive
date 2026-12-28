// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"time"
)

// WorkerAttempt is what the enrollment of an ephemeral worker is bound to. Flow
// makes an attempt per spawn; attempts that run at the same time can have the
// same agent.
type WorkerAttempt struct {
	AttemptID string
	AgentID   string
	// LeaseGeneration is at least 1.
	LeaseGeneration uint64
	NodeID          string
	DriveID         string
}

// WorkerLease is the lease of an attempt as Flow had it at one moment. It is
// never kept for a later decision.
type WorkerLease struct {
	WorkerAttempt
	Active bool
	// ExpiresAt is zero when Flow named none.
	ExpiresAt time.Time
}

// ErrWorkerLeaseRefused: Flow answered, and the attempt has no lease that
// counts.
var ErrWorkerLeaseRefused = errors.New("the worker attempt has no valid lease")

// Check returns ErrWorkerLeaseRefused unless l is a's lease and still runs.
func (l WorkerLease) Check(a WorkerAttempt, now time.Time) error {
	if a.LeaseGeneration == 0 || l.WorkerAttempt != a || !l.Active || !l.ExpiresAt.After(now) {
		return ErrWorkerLeaseRefused
	}
	return nil
}

// WorkerLeaseVerifier reads leases from the service that grants them.
type WorkerLeaseVerifier interface {
	// WorkerLease returns the attempt's lease as it is now. ErrNotFound: there
	// is no such attempt. After any other error nothing is known.
	WorkerLease(ctx context.Context, attemptID string) (WorkerLease, error)
}

// WorkerEnrollmentStatus is the state of a WorkerEnrollment (workfort.hive.v1
// WorkerAttemptEnrollmentStatus).
type WorkerEnrollmentStatus string

const (
	WorkerPending  WorkerEnrollmentStatus = "pending"
	WorkerEnrolled WorkerEnrollmentStatus = "enrolled"
	// WorkerUnknown: the CA may have issued a certificate. It never becomes
	// WorkerFailed.
	WorkerUnknown WorkerEnrollmentStatus = "unknown_outcome"
	// WorkerFailed: no certificate was or will be issued. The node may have a key.
	WorkerFailed WorkerEnrollmentStatus = "failed"
	// WorkerRetiring: admission is closed for good.
	WorkerRetiring WorkerEnrollmentStatus = "retirement_pending"
	WorkerRetired  WorkerEnrollmentStatus = "retired"
)

// WorkerEnrollment is the one credential of a worker attempt and lease
// generation. It outlives the agent's record, so that it can be cleaned up.
type WorkerEnrollment struct {
	WorkerAttempt
	ID string
	// Caller began the enrollment; nobody else may read or retire it.
	Caller string
	// TeamID was the agent's team at the start.
	TeamID     string
	Status     WorkerEnrollmentStatus
	NodeURL    string
	CommonName string
	DNSName    string
	// TokenHash is the SHA-256 of the unused single-use token; empty without.
	TokenHash    string
	TokenExpires time.Time
	// The checked certificate, also one that was withheld.
	CertSerial   string
	CertSHA256   string
	CertNotAfter time.Time
	// Revision is higher after every change that a reader can see.
	Revision int64
	Detail   string
	// NodeRetired: the node confirmed that the credential is gone.
	NodeRetired bool
}

// WorkerSigningClaim asks for the only certificate of a worker enrollment.
type WorkerSigningClaim struct {
	OperationID    string
	EnrollmentID   string
	NodeID         string
	AgentID        string
	DriveID        string
	CSRFingerprint string
	TokenHash      string
	MaxNotAfter    time.Time
	Now            time.Time
	// Lease is how long the CA may take to answer.
	Lease time.Duration
}

// WorkerSigningResult is what became of a request to the CA.
type WorkerSigningResult struct {
	// State is SigningIssued, SigningUnknown or SigningRefused.
	State       string
	Certificate *IssuedCertificate
	// Withhold says why an issued certificate must not be handed out; empty
	// when nothing speaks against it.
	Withhold string
	// Misissued: the certificate isn't what was asked for. It is only recorded
	// to be revoked.
	Misissued bool
}

// WorkerEnrollmentStore persists the enrollments of worker attempts. Each
// method is one transaction. They share nothing with those of persistent
// agents (EnrollmentStore).
type WorkerEnrollmentStore interface {
	// WorkerPoolEligible reports whether an administrator put the agent in the
	// worker pool.
	WorkerPoolEligible(ctx context.Context, agentID string) (bool, error)
	// SetWorkerPoolEligible changes that. ErrDelegationDenied: an agent with a
	// wake spec can't be in the pool.
	SetWorkerPoolEligible(ctx context.Context, agentID string, eligible bool) error

	// BeginWorkerEnrollment records call and creates e, unless call was
	// recorded before: then it returns that call's enrollment as it is now,
	// with replayed set. OperationInProgressError: the attempt has an open
	// enrollment, whose ID it names. ErrDelegationDenied: the agent may have
	// none, or this generation of the attempt had one.
	BeginWorkerEnrollment(ctx context.Context, call ProvisioningCall, e *WorkerEnrollment) (out *WorkerEnrollment, replayed bool, err error)
	GetWorkerEnrollment(ctx context.Context, id string) (*WorkerEnrollment, error)
	// ListOpenWorkerEnrollments returns all that aren't retired.
	ListOpenWorkerEnrollments(ctx context.Context) ([]*WorkerEnrollment, error)
	// SetWorkerEnrollmentToken replaces the token of a pending enrollment for
	// which the CA was never asked; otherwise ErrResourceChanged.
	SetWorkerEnrollmentToken(ctx context.Context, id, hash string, expires time.Time) error
	// NoteWorkerDispatch records what the node did with the token: status is
	// WorkerPending or WorkerFailed. An enrollment that isn't pending any more,
	// or for which the CA was asked, stays as it is.
	NoteWorkerDispatch(ctx context.Context, id string, status WorkerEnrollmentStatus, detail string) error

	// BeginWorkerSigning checks the claim against the enrollment and the live
	// agent, and uses up the token. dispatch says that the caller must now ask
	// the CA. Otherwise s was recorded before. ErrDelegationDenied: nothing may
	// be signed or handed out.
	BeginWorkerSigning(ctx context.Context, c WorkerSigningClaim) (e *WorkerEnrollment, s *EnrollmentSigning, dispatch bool, err error)
	// FinishWorkerSigning records a signing that was dispatched. The enrollment
	// becomes enrolled only when it is still pending, the agent may still have a
	// certificate and nothing says to withhold it; otherwise it is retiring.
	FinishWorkerSigning(ctx context.Context, operationID string, r WorkerSigningResult) (*WorkerEnrollment, error)
	// GetWorkerSigning returns the enrollment's signing, or ErrNotFound.
	GetWorkerSigning(ctx context.Context, enrollmentID string) (*EnrollmentSigning, error)

	// RetireWorkerEnrollment closes admission and records call.
	RetireWorkerEnrollment(ctx context.Context, call ProvisioningCall, id string) (*WorkerEnrollment, error)
	// CloseWorkerEnrollment closes admission without a call.
	CloseWorkerEnrollment(ctx context.Context, id, detail string) error
	MarkWorkerSigningRevoked(ctx context.Context, operationID string, at time.Time) error
	MarkWorkerNodeRetired(ctx context.Context, id string) error
	// SettleWorkerRetirement makes a retiring enrollment retired once the node
	// confirmed and its certificate, if there may be one, is revoked or expired.
	SettleWorkerRetirement(ctx context.Context, id string, now time.Time) (*WorkerEnrollment, error)
	// WorkerCertificateFenced reports whether Hive issued the certificate for a
	// worker enrollment whose admission is closed.
	WorkerCertificateFenced(ctx context.Context, sha256 string) (bool, error)
}
