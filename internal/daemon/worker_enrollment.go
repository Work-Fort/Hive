// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	// DefaultWorkerCertMaxTTL is the longest lifetime of a worker's certificate.
	DefaultWorkerCertMaxTTL = 4 * time.Hour
	// MaxWorkerCertTTL is the most that DefaultWorkerCertMaxTTL can be raised to.
	MaxWorkerCertTTL = 24 * time.Hour
	// DefaultWorkerCertMinTTL is step-ca's own minimum.
	DefaultWorkerCertMinTTL = 5 * time.Minute
	// workerLeaseTimeout bounds one lookup of a lease.
	workerLeaseTimeout = 3 * time.Second
	// workerSigningTimeout bounds a whole signing: the CA, a lease lookup before
	// and after it, and the database. It is below the server's write timeout and
	// signingLease.
	workerSigningTimeout = signingTimeout + 8*time.Second
)

const (
	withheldLeaseEnded      = "The certificate was withheld: the attempt ended while it was signed."
	withheldLeaseUnreadable = "The certificate was withheld: the lease could not be read after it was signed."
	withheldAgent           = "The certificate was withheld: the agent may not have one any more."
	withheldUnchecked       = "The certificate was withheld: Hive could not check whether the agent may still have one."
	withheldLate            = "The certificate was withheld: the CA's answer was lost at first."
)

// workerLease returns when the attempt's lease ends, as Flow has it now.
// ErrWorkerLeaseRefused: it has none that counts. Any other error means that
// Flow can't say.
func (s *EnrollmentService) workerLease(ctx context.Context, a domain.WorkerAttempt) (time.Time, error) {
	if s.Leases == nil {
		return time.Time{}, refuse(codeUnavailable, "Hive isn't set up to verify the leases of worker attempts.")
	}
	ctx, cancel := context.WithTimeout(ctx, workerLeaseTimeout)
	defer cancel()
	l, err := s.Leases.WorkerLease(ctx, a.AttemptID)
	if errors.Is(err, domain.ErrNotFound) {
		return time.Time{}, domain.ErrWorkerLeaseRefused
	}
	if err != nil {
		log.Warn("read the lease of a worker attempt", "attempt_id", a.AttemptID, "err", err)
		return time.Time{}, refuse(codeUnavailable, "The lease of the attempt can't be read now.")
	}
	return l.ExpiresAt, l.Check(a, s.Now())
}

// workerNotAfter returns the latest expiry of a certificate that is signed now
// for a lease that ends at leaseEnd. It fails when the CA issues none that
// short.
func (s *EnrollmentService) workerNotAfter(leaseEnd time.Time) (time.Time, error) {
	now := s.Now()
	limit := now.Add(s.WorkerCertMaxTTL)
	if leaseEnd.Before(limit) {
		limit = leaseEnd
	}
	limit = limit.Truncate(time.Second)
	if limit.Sub(now) < s.WorkerCertMinTTL {
		return time.Time{}, domain.ErrWorkerLeaseRefused
	}
	return limit, nil
}

// lockEnrollment keeps two calls from replacing each other's token, and a node
// from being asked to enroll after it was asked to retire.
func (s *EnrollmentService) lockEnrollment(id string) (unlock func()) {
	mu, _ := s.dispatching.LoadOrStore(id, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	return mu.(*sync.Mutex).Unlock
}

// dispatchWorker has the node of a pending enrollment make a key and ask for
// the certificate. What the node does is in the enrollment.
func (s *EnrollmentService) dispatchWorker(ctx context.Context, id string, replayed bool) error {
	defer s.lockEnrollment(id)()
	e, err := s.store.GetWorkerEnrollment(ctx, id)
	if err != nil || e.Status != domain.WorkerPending {
		return err
	}
	if sg, err := s.workerSigning(ctx, id); err != nil || sg != nil {
		return err // the node has redeemed its token
	}
	outcome, err := s.deliverToken(ctx, tokenDelivery{
		nodeURL: e.NodeURL, expires: e.TokenExpires, replayed: replayed,
		request: domain.DriveEnrollment{
			IdempotencyKey: "enroll:" + e.ID, DriveID: e.DriveID, EnrollmentID: e.ID, NodeID: e.NodeID, PrincipalID: e.AgentID,
			CommonName: e.CommonName, DNSNames: []string{e.DNSName},
		},
		save: func(hash string, expires time.Time) error {
			return s.store.SetWorkerEnrollmentToken(ctx, e.ID, hash, expires)
		},
	})
	if errors.Is(err, domain.ErrResourceChanged) {
		return nil // retired, or the CA was asked meanwhile
	}
	if err != nil {
		return err
	}
	switch outcome {
	case deliveryDone:
		return s.store.NoteWorkerDispatch(ctx, id, domain.WorkerPending, "")
	case deliveryNodeStopped:
		return s.store.NoteWorkerDispatch(ctx, id, domain.WorkerFailed, "The node gave up before a certificate was signed.")
	case deliveryRefused:
		return s.store.NoteWorkerDispatch(ctx, id, domain.WorkerFailed, "The node refused to enroll.")
	}
	return s.store.NoteWorkerDispatch(ctx, id, domain.WorkerPending, "The node can't be reached. Hive tries again while the lease is active.")
}

// workerSigning returns the enrollment's request to the CA, nil without one.
func (s *EnrollmentService) workerSigning(ctx context.Context, id string) (*domain.EnrollmentSigning, error) {
	sg, err := s.store.GetWorkerSigning(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	return sg, err
}

// askWorkerCA has the CA sign, and checks what it returns.
func (s *EnrollmentService) askWorkerCA(ctx context.Context, e *domain.WorkerEnrollment, sg *domain.EnrollmentSigning, csr *x509.CertificateRequest, csrPEM string) domain.WorkerSigningResult {
	cctx, cancel := context.WithTimeout(ctx, signingTimeout)
	defer cancel()
	cert, err := s.Issuer.SignCSR(cctx, domain.CSRSigning{
		OperationID: sg.OperationID, CSRPEM: csrPEM, CommonName: e.CommonName, DNSNames: []string{e.DNSName}, NotAfter: sg.MaxNotAfter,
	})
	if err != nil {
		log.Warn("sign worker certificate", "enrollment_id", e.ID, "agent_id", e.AgentID, "attempt_id", e.AttemptID, "operation_id", sg.OperationID, "err", err)
		if errors.Is(err, domain.ErrIssuerRefused) {
			return domain.WorkerSigningResult{State: domain.SigningRefused}
		}
		return s.lookUpWorker(cctx, e, sg, csr)
	}
	return s.checkWorkerCertificate(e, sg, csr, cert)
}

// lookUpWorker finds out what the CA did when its answer was lost. Without a CA
// that can say it, the outcome is unknown. csr is nil when it is lost too.
func (s *EnrollmentService) lookUpWorker(ctx context.Context, e *domain.WorkerEnrollment, sg *domain.EnrollmentSigning, csr *x509.CertificateRequest) domain.WorkerSigningResult {
	if l, ok := s.Issuer.(domain.OperationLookup); ok {
		cert, err := l.LookupOperation(ctx, sg.OperationID)
		if err == nil {
			r := s.checkWorkerCertificate(e, sg, csr, cert)
			if csr == nil {
				r.Withhold = withheldLate // its key can't be checked, and nobody waits for it
			}
			return r
		}
		log.Warn("look up a worker certificate operation", "enrollment_id", e.ID, "operation_id", sg.OperationID, "err", err)
	}
	return domain.WorkerSigningResult{State: domain.SigningUnknown}
}

// checkWorkerCertificate accepts only the certificate that was asked for. One
// for the requested key that differs otherwise is recorded to be revoked. One
// for another key may be somebody else's, so Hive doesn't touch it.
func (s *EnrollmentService) checkWorkerCertificate(e *domain.WorkerEnrollment, sg *domain.EnrollmentSigning, csr *x509.CertificateRequest, cert *domain.IssuedCertificate) domain.WorkerSigningResult {
	err := inspectCertificate(cert, certNames{e.CommonName, e.DNSName}, csr, sg.MaxNotAfter)
	if err == nil {
		err = onlyClientAuth(cert.CertificatePEM)
	}
	if err == nil {
		return domain.WorkerSigningResult{State: domain.SigningIssued, Certificate: cert}
	}
	log.Error("ALERT the CA issued a worker certificate that was not asked for",
		"enrollment_id", e.ID, "agent_id", e.AgentID, "attempt_id", e.AttemptID, "operation_id", sg.OperationID, "cert_serial", cert.Serial, "not_after", cert.NotAfter, "err", err)
	if cert.Serial == "" || errors.Is(err, errOtherKey) {
		return domain.WorkerSigningResult{State: domain.SigningUnknown}
	}
	return domain.WorkerSigningResult{State: domain.SigningIssued, Certificate: cert, Misissued: true}
}

// onlyClientAuth requires client authentication as the certificate's only
// extended key usage.
func onlyClientAuth(certPEM string) error {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return errors.New("no certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return errors.New("unreadable certificate")
	}
	if len(leaf.UnknownExtKeyUsage) > 0 || !slices.Equal(leaf.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}) {
		return errors.New("the certificate has other uses than client authentication")
	}
	return nil
}

// wakeWorkers has Run look after the worker enrollments soon.
func (s *EnrollmentService) wakeWorkers() {
	select {
	case s.workerWork <- struct{}{}:
	default:
	}
}

// workWorkers goes on with every worker enrollment that isn't retired.
func (s *EnrollmentService) workWorkers(ctx context.Context) {
	list, err := s.store.ListOpenWorkerEnrollments(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("list worker enrollments", "err", err)
		}
		return
	}
	leases := true
	for _, e := range list {
		if ctx.Err() != nil {
			return
		}
		if err := s.workWorker(ctx, e, &leases); err != nil {
			log.Warn("go on with a worker enrollment", "enrollment_id", e.ID, "err", err)
		}
	}
}

// workWorker does what is due for e: it settles a lost answer of the CA, retires
// what ended by itself, asks the node again, and cleans up. leases is cleared
// when Flow can't be asked, so that the others don't wait for it too.
func (s *EnrollmentService) workWorker(ctx context.Context, e *domain.WorkerEnrollment, leases *bool) error {
	sg, err := s.workerSigning(ctx, e.ID)
	if err != nil {
		return err
	}
	if sg != nil && sg.State == domain.SigningDispatched {
		if sg.LeaseUntil.After(s.Now()) && e.Status != domain.WorkerRetiring {
			return nil // the CA is still signing
		}
		if !sg.LeaseUntil.After(s.Now()) {
			if e, err = s.settleStaleWorker(ctx, e, sg); err != nil {
				return err
			}
		}
	}
	if e.Status != domain.WorkerRetiring {
		ended, err := s.workerEnded(ctx, e, sg, leases)
		if err != nil {
			return err
		}
		if ended == "" {
			if e.Status == domain.WorkerPending && *leases {
				return s.dispatchWorker(ctx, e.ID, true)
			}
			return nil
		}
		if err := s.store.CloseWorkerEnrollment(ctx, e.ID, ended); err != nil {
			return err
		}
	}
	return s.retireWorker(ctx, e.ID)
}

// settleStaleWorker records a request to the CA that a crash cut off.
func (s *EnrollmentService) settleStaleWorker(ctx context.Context, e *domain.WorkerEnrollment, sg *domain.EnrollmentSigning) (*domain.WorkerEnrollment, error) {
	return s.store.FinishWorkerSigning(ctx, sg.OperationID, s.lookUpWorker(ctx, e, sg, nil))
}

// workerEnded says why Hive retires e without a call; empty while it doesn't:
// the certificate expired, or the lease ended before there was one.
func (s *EnrollmentService) workerEnded(ctx context.Context, e *domain.WorkerEnrollment, sg *domain.EnrollmentSigning, leases *bool) (string, error) {
	if e.Status == domain.WorkerEnrolled {
		if s.Now().After(e.CertNotAfter) {
			return "The certificate has expired.", nil
		}
		return "", nil
	}
	if e.Status == domain.WorkerUnknown && sg != nil && s.Now().Add(-enrollmentSkew).After(sg.MaxNotAfter) {
		return "Whatever the CA issued has expired.", nil
	}
	if !*leases {
		return "", nil
	}
	_, err := s.workerLease(ctx, e.WorkerAttempt)
	if errors.Is(err, domain.ErrWorkerLeaseRefused) {
		return "The lease ended before there was a certificate.", nil
	}
	if err != nil {
		*leases = false
	}
	return "", nil
}

// retireWorker cleans up after an enrollment whose admission is closed: the CA
// revokes this one certificate, and the node drops the credential. Neither
// waits for the other, and what fails is tried again later.
func (s *EnrollmentService) retireWorker(ctx context.Context, id string) error {
	defer s.lockEnrollment(id)()
	e, err := s.store.GetWorkerEnrollment(ctx, id)
	if err != nil || e.Status != domain.WorkerRetiring {
		return err
	}
	sg, err := s.workerSigning(ctx, id)
	if err != nil {
		return err
	}
	if sg != nil && sg.State == domain.SigningIssued && sg.RevokedAt.IsZero() && !s.Now().Add(-enrollmentSkew).After(sg.Certificate.NotAfter) {
		if err := s.revokeWorker(ctx, sg); err != nil {
			log.Warn("revoke worker certificate", "enrollment_id", id, "attempt_id", e.AttemptID, "cert_serial", sg.Certificate.Serial, "err", err)
		}
	}
	if !e.NodeRetired {
		if err := s.retireWorkerDrive(ctx, e); err != nil {
			log.Warn("retire worker drive credential", "enrollment_id", id, "attempt_id", e.AttemptID, "node_id", e.NodeID, "err", err)
		}
	}
	e, err = s.store.SettleWorkerRetirement(ctx, id, s.Now().Add(-enrollmentSkew))
	if err != nil {
		return err
	}
	if e.Status == domain.WorkerRetired {
		log.Info("worker enrollment retired", "enrollment_id", id, "agent_id", e.AgentID, "attempt_id", e.AttemptID, "cert_serial", e.CertSerial)
		// Whoever still waits for the lock finds the enrollment retired.
		s.dispatching.Delete(id)
	}
	return nil
}

func (s *EnrollmentService) revokeWorker(ctx context.Context, sg *domain.EnrollmentSigning) error {
	if s.Issuer == nil {
		return errors.New("no CA is configured")
	}
	cctx, cancel := context.WithTimeout(ctx, signingTimeout/2)
	defer cancel()
	if err := s.Issuer.RevokeSerial(cctx, sg.Certificate.Serial); err != nil {
		return err
	}
	return s.store.MarkWorkerSigningRevoked(ctx, sg.OperationID, s.Now())
}

func (s *EnrollmentService) retireWorkerDrive(ctx context.Context, e *domain.WorkerEnrollment) error {
	if !s.hostCSR() {
		return errors.New("not configured")
	}
	node, err := s.Node(e.NodeURL, e.NodeID)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, retireTimeout)
	defer cancel()
	err = node.RetireDriveCredential(cctx, domain.DriveRetirement{IdempotencyKey: "retire:" + e.ID, DriveID: e.DriveID, EnrollmentID: e.ID})
	if err != nil && domain.RemoteStatus(err) != http.StatusNotFound {
		return err
	}
	return s.store.MarkWorkerNodeRetired(ctx, e.ID)
}
