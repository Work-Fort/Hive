// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between the sqlite and
// postgres stores. Everything that changes an enrollment or its signing takes
// the directory lock, as removing an agent does.

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const workerEnrollmentCols = `id, caller, agent_id, team_id, attempt_id, lease_generation, node_id, node_url, drive_id, common_name, dns_name,
	status, token_hash, token_expires, cert_serial, cert_sha256, cert_not_after, revision, detail, node_retired`

func scanWorkerEnrollment(row interface{ Scan(...any) error }) (*domain.WorkerEnrollment, error) {
	var e domain.WorkerEnrollment
	var generation string
	var tokenExpires, notAfter int64
	if err := row.Scan(&e.ID, &e.Caller, &e.AgentID, &e.TeamID, &e.AttemptID, &generation, &e.NodeID, &e.NodeURL, &e.DriveID, &e.CommonName, &e.DNSName,
		&e.Status, &e.TokenHash, &tokenExpires, &e.CertSerial, &e.CertSHA256, &notAfter, &e.Revision, &e.Detail, &e.NodeRetired); err != nil {
		return nil, err
	}
	var err error
	if e.LeaseGeneration, err = strconv.ParseUint(generation, 10, 64); err != nil {
		return nil, errors.New("unreadable lease generation")
	}
	e.TokenExpires, e.CertNotAfter = fromUnixTS(tokenExpires), fromUnixTS(notAfter)
	return &e, nil
}

func getWorkerEnrollment(ctx context.Context, q policyQuerier, where string, args ...any) (*domain.WorkerEnrollment, error) {
	e, err := scanWorkerEnrollment(q.QueryRowContext(ctx, policySQL("SELECT "+workerEnrollmentCols+" FROM worker_attempt_enrollments WHERE "+where), args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: worker enrollment", domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get worker enrollment: %w", err)
	}
	return e, nil
}

func getWorkerSigning(ctx context.Context, q policyQuerier, where string, args ...any) (*domain.EnrollmentSigning, error) {
	var s domain.EnrollmentSigning
	var lease, maxAfter, before, after, revoked int64
	c := &s.Certificate
	err := q.QueryRowContext(ctx, policySQL(`SELECT operation_id, enrollment_id, csr_fingerprint, state, lease_until, max_not_after,
		certificate_pem, ca_pem, cert_serial, cert_sha256, not_before, not_after, revoked_at FROM worker_attempt_signings WHERE `+where), args...).
		Scan(&s.OperationID, &s.EnrollmentID, &s.CSRFingerprint, &s.State, &lease, &maxAfter,
			&c.CertificatePEM, &c.CAPEM, &c.Serial, &c.SHA256, &before, &after, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: worker signing", domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get worker signing: %w", err)
	}
	s.LeaseUntil, s.MaxNotAfter, s.RevokedAt = fromUnixTS(lease), fromUnixTS(maxAfter), fromUnixTS(revoked)
	c.NotBefore, c.NotAfter = fromUnixTS(before), fromUnixTS(after)
	return &s, nil
}

// findWorkerSigning is getWorkerSigning of an enrollment; nil without one.
func findWorkerSigning(ctx context.Context, q policyQuerier, enrollmentID string) (*domain.EnrollmentSigning, error) {
	s, err := getWorkerSigning(ctx, q, "enrollment_id = ?", enrollmentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	return s, err
}

// changeWorkerEnrollment runs change on the enrollment and saves it.
func (s *Store) changeWorkerEnrollment(ctx context.Context, id string, change func(tx *sql.Tx, e *domain.WorkerEnrollment) error) (e *domain.WorkerEnrollment, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		if e, err = getWorkerEnrollment(ctx, tx, "id = ?", id); err != nil {
			return err
		}
		before := *e
		if err := change(tx, e); err != nil {
			return err
		}
		return saveWorkerEnrollment(ctx, tx, &before, e)
	})
	if err != nil {
		return nil, err
	}
	return e, nil
}

// saveWorkerEnrollment stores what changed since before, and raises the
// revision when a reader can see a difference.
func saveWorkerEnrollment(ctx context.Context, tx *sql.Tx, before, e *domain.WorkerEnrollment) error {
	if e.Status != before.Status || e.Detail != before.Detail || e.CertSerial != before.CertSerial || e.CertSHA256 != before.CertSHA256 || !e.CertNotAfter.Equal(before.CertNotAfter) {
		e.Revision = before.Revision + 1
	}
	if _, err := tx.ExecContext(ctx, policySQL(`UPDATE worker_attempt_enrollments SET status = ?, token_hash = ?, token_expires = ?,
		cert_serial = ?, cert_sha256 = ?, cert_not_after = ?, revision = ?, detail = ?, node_retired = ?, updated_at = ? WHERE id = ?`),
		string(e.Status), e.TokenHash, unixTS(e.TokenExpires), e.CertSerial, e.CertSHA256, unixTS(e.CertNotAfter),
		e.Revision, e.Detail, policyBool(e.NodeRetired), time.Now().Unix(), e.ID); err != nil {
		return fmt.Errorf("save worker enrollment: %w", err)
	}
	return nil
}

// closeWorkerEnrollment closes admission for good.
func closeWorkerEnrollment(e *domain.WorkerEnrollment, detail string) {
	if e.Status == domain.WorkerRetiring || e.Status == domain.WorkerRetired {
		return
	}
	e.Status, e.Detail, e.TokenHash, e.TokenExpires = domain.WorkerRetiring, detail, "", time.Time{}
}

// requireWorkerAgent locks the agent and returns ErrDelegationDenied unless its
// workers may have certificates. Whether it has privileged rights is up to the
// guard of the caller's guarded write.
func requireWorkerAgent(ctx context.Context, tx *sql.Tx, agentID, teamID string) error {
	agent, err := liveAgent(ctx, tx, agentID)
	if err != nil {
		return err
	}
	if agent == nil || agent.teamID != teamID || agent.wakeSpecs > 0 {
		return domain.ErrDelegationDenied
	}
	eligible, err := workerPoolEligible(ctx, tx, agentID)
	if err != nil {
		return err
	}
	if !eligible {
		return domain.ErrDelegationDenied
	}
	_, disabled, err := agentAccessDenied(ctx, tx, "id", agentID)
	if err != nil {
		return err
	}
	if disabled {
		return domain.ErrDelegationDenied
	}
	return nil
}

func workerPoolEligible(ctx context.Context, q policyQuerier, agentID string) (eligible bool, err error) {
	err = q.QueryRowContext(ctx, policySQL("SELECT worker_pool_eligible FROM agents WHERE id = ?"), agentID).Scan(&eligible)
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
	}
	if err != nil {
		return false, fmt.Errorf("read worker pool eligibility: %w", err)
	}
	return eligible, nil
}

// requireNoWorkerCertificate fails while a certificate of a worker of an
// earlier agent with this ID may still be accepted. The CA's revocation doesn't
// reach every service, so only the expiry counts.
func requireNoWorkerCertificate(ctx context.Context, q policyQuerier, agentID string) error {
	var n int
	if err := q.QueryRowContext(ctx, policySQL(`SELECT COUNT(*) FROM worker_attempt_signings s JOIN worker_attempt_enrollments e ON e.id = s.enrollment_id
		WHERE e.agent_id = ? AND s.state <> 'refused' AND s.max_not_after >= ?`), agentID, time.Now().Unix()).Scan(&n); err != nil {
		return fmt.Errorf("check worker certificates: %w", err)
	}
	if n > 0 {
		return fmt.Errorf("%w: a worker certificate of an earlier agent %q may still be accepted", domain.ErrHasDependencies, agentID)
	}
	return nil
}

// WorkerPoolEligible: see domain.WorkerEnrollmentStore.
func (s *Store) WorkerPoolEligible(ctx context.Context, agentID string) (bool, error) {
	return workerPoolEligible(ctx, s.db, agentID)
}

// SetWorkerPoolEligible: see domain.WorkerEnrollmentStore.
func (s *Store) SetWorkerPoolEligible(ctx context.Context, agentID string, eligible bool) error {
	return s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		agent, err := lockProvisioningAgent(ctx, tx, agentID, profileForNoKeyUpdate)
		if err != nil {
			return err
		}
		if agent == nil {
			return fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
		}
		if eligible && agent.wakeSpecs > 0 {
			return domain.ErrDelegationDenied
		}
		if _, err := tx.ExecContext(ctx, policySQL("UPDATE agents SET worker_pool_eligible = ? WHERE id = ?"), policyBool(eligible), agentID); err != nil {
			return fmt.Errorf("set worker pool eligibility: %w", err)
		}
		return nil
	})
}

// BeginWorkerEnrollment: see domain.WorkerEnrollmentStore.
func (s *Store) BeginWorkerEnrollment(ctx context.Context, call domain.ProvisioningCall, e *domain.WorkerEnrollment) (out *domain.WorkerEnrollment, replayed bool, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		found, err := findProvisioningOp(ctx, tx, call)
		if err != nil {
			return err
		}
		if found != nil {
			replayed = true
			out, err = getWorkerEnrollment(ctx, tx, "id = ?", found.ResourceID)
			return err
		}
		if err := requireWorkerAgent(ctx, tx, e.AgentID, e.TeamID); err != nil {
			return err
		}
		open, err := getWorkerEnrollment(ctx, tx, "attempt_id = ? AND status <> 'retired'", e.AttemptID)
		if err == nil {
			return &domain.OperationInProgressError{ID: open.ID}
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		generation := strconv.FormatUint(e.LeaseGeneration, 10)
		_, err = getWorkerEnrollment(ctx, tx, "attempt_id = ? AND lease_generation = ?", e.AttemptID, generation)
		if err == nil {
			return domain.ErrDelegationDenied
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		now := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, policySQL(`INSERT INTO worker_attempt_enrollments (id, caller, agent_id, team_id, attempt_id, lease_generation,
			node_id, node_url, drive_id, common_name, dns_name, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)`),
			e.ID, e.Caller, e.AgentID, e.TeamID, e.AttemptID, generation, e.NodeID, e.NodeURL, e.DriveID, e.CommonName, e.DNSName, now, now); err != nil {
			return fmt.Errorf("insert worker enrollment: %w", err)
		}
		if err := insertProvisioningOp(ctx, tx, &domain.ProvisioningOperation{ProvisioningCall: call, Done: true, ResourceID: e.ID, CreateRevision: 1}, 0); err != nil {
			return err
		}
		out, err = getWorkerEnrollment(ctx, tx, "id = ?", e.ID)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return out, replayed, nil
}

// GetWorkerEnrollment: see domain.WorkerEnrollmentStore.
func (s *Store) GetWorkerEnrollment(ctx context.Context, id string) (*domain.WorkerEnrollment, error) {
	return getWorkerEnrollment(ctx, s.db, "id = ?", id)
}

// ListOpenWorkerEnrollments: see domain.WorkerEnrollmentStore.
func (s *Store) ListOpenWorkerEnrollments(ctx context.Context) ([]*domain.WorkerEnrollment, error) {
	rows, err := s.db.QueryContext(ctx, policySQL("SELECT "+workerEnrollmentCols+" FROM worker_attempt_enrollments WHERE status <> 'retired' ORDER BY created_at, id"))
	if err != nil {
		return nil, fmt.Errorf("list worker enrollments: %w", err)
	}
	defer rows.Close()
	var out []*domain.WorkerEnrollment
	for rows.Next() {
		e, err := scanWorkerEnrollment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan worker enrollment: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// unsignedWorker fails unless e is pending and the CA was never asked for it.
func unsignedWorker(ctx context.Context, tx *sql.Tx, e *domain.WorkerEnrollment) error {
	signing, err := findWorkerSigning(ctx, tx, e.ID)
	if err != nil {
		return err
	}
	if e.Status != domain.WorkerPending || signing != nil {
		return domain.ErrResourceChanged
	}
	return nil
}

// SetWorkerEnrollmentToken: see domain.WorkerEnrollmentStore.
func (s *Store) SetWorkerEnrollmentToken(ctx context.Context, id, hash string, expires time.Time) error {
	_, err := s.changeWorkerEnrollment(ctx, id, func(tx *sql.Tx, e *domain.WorkerEnrollment) error {
		e.TokenHash, e.TokenExpires = hash, expires
		return unsignedWorker(ctx, tx, e)
	})
	return err
}

// NoteWorkerDispatch: see domain.WorkerEnrollmentStore.
func (s *Store) NoteWorkerDispatch(ctx context.Context, id string, status domain.WorkerEnrollmentStatus, detail string) error {
	_, err := s.changeWorkerEnrollment(ctx, id, func(tx *sql.Tx, e *domain.WorkerEnrollment) error {
		if err := unsignedWorker(ctx, tx, e); err != nil {
			return err
		}
		e.Status, e.Detail = status, detail
		if status != domain.WorkerPending {
			e.TokenHash, e.TokenExpires = "", time.Time{}
		}
		return nil
	})
	if errors.Is(err, domain.ErrResourceChanged) {
		return nil
	}
	return err
}

// BeginWorkerSigning: see domain.WorkerEnrollmentStore.
func (s *Store) BeginWorkerSigning(ctx context.Context, c domain.WorkerSigningClaim) (e *domain.WorkerEnrollment, out *domain.EnrollmentSigning, dispatch bool, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		e, err = getWorkerEnrollment(ctx, tx, "id = ?", c.EnrollmentID)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrDelegationDenied
		}
		if err != nil {
			return err
		}
		if c.NodeID == "" || e.NodeID != c.NodeID || e.AgentID != c.AgentID || e.DriveID != c.DriveID {
			return domain.ErrDelegationDenied
		}
		switch e.Status {
		case domain.WorkerPending, domain.WorkerEnrolled, domain.WorkerUnknown:
		default:
			return domain.ErrDelegationDenied
		}
		if err := requireWorkerAgent(ctx, tx, e.AgentID, e.TeamID); err != nil {
			return err
		}
		if out, err = findWorkerSigning(ctx, tx, e.ID); err != nil {
			return err
		}
		if out != nil {
			if out.CSRFingerprint != c.CSRFingerprint {
				return domain.ErrDelegationDenied
			}
			return nil
		}
		if e.Status != domain.WorkerPending || c.TokenHash == "" || e.TokenHash == "" ||
			subtle.ConstantTimeCompare([]byte(c.TokenHash), []byte(e.TokenHash)) != 1 || !c.Now.Before(e.TokenExpires) {
			return domain.ErrDelegationDenied
		}
		before := *e
		e.TokenHash, e.TokenExpires, e.Detail = "", time.Time{}, ""
		if err := saveWorkerEnrollment(ctx, tx, &before, e); err != nil {
			return err
		}
		out = &domain.EnrollmentSigning{
			OperationID: c.OperationID, EnrollmentID: e.ID, CSRFingerprint: c.CSRFingerprint,
			State: domain.SigningDispatched, LeaseUntil: c.Now.Add(c.Lease), MaxNotAfter: c.MaxNotAfter,
		}
		if _, err := tx.ExecContext(ctx, policySQL(`INSERT INTO worker_attempt_signings (operation_id, enrollment_id, csr_fingerprint, state,
			lease_until, max_not_after, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`),
			out.OperationID, out.EnrollmentID, out.CSRFingerprint, out.State, out.LeaseUntil.Unix(), out.MaxNotAfter.Unix(), c.Now.Unix()); err != nil {
			return fmt.Errorf("record worker signing: %w", err)
		}
		dispatch = true
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	return e, out, dispatch, nil
}

// FinishWorkerSigning: see domain.WorkerEnrollmentStore.
func (s *Store) FinishWorkerSigning(ctx context.Context, operationID string, r domain.WorkerSigningResult) (e *domain.WorkerEnrollment, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		sg, err := getWorkerSigning(ctx, tx, "operation_id = ?", operationID)
		if err != nil {
			return err
		}
		if e, err = getWorkerEnrollment(ctx, tx, "id = ?", sg.EnrollmentID); err != nil {
			return err
		}
		if sg.State != domain.SigningDispatched {
			// It took so long that the outcome was recorded as unknown. Only a
			// certificate to revoke is news then.
			if sg.State != domain.SigningUnknown || r.State != domain.SigningIssued {
				return nil
			}
			if r.Withhold == "" {
				r.Withhold = "The certificate was withheld: it came too late."
			}
		}
		if _, err := tx.ExecContext(ctx, policySQL("UPDATE worker_attempt_signings SET state = ?, lease_until = 0 WHERE operation_id = ?"), r.State, operationID); err != nil {
			return fmt.Errorf("finish worker signing: %w", err)
		}
		before := *e
		switch r.State {
		case domain.SigningIssued:
			c := r.Certificate
			if _, err := tx.ExecContext(ctx, policySQL(`UPDATE worker_attempt_signings SET certificate_pem = ?, ca_pem = ?, cert_serial = ?,
				cert_sha256 = ?, not_before = ?, not_after = ? WHERE operation_id = ?`),
				c.CertificatePEM, c.CAPEM, c.Serial, c.SHA256, c.NotBefore.Unix(), c.NotAfter.Unix(), operationID); err != nil {
				return fmt.Errorf("record worker certificate: %w", err)
			}
			if r.Misissued && r.Withhold == "" {
				r.Withhold = "The certificate was withheld: it isn't what Hive asked for."
			}
			if !r.Misissued {
				// Also when it is withheld: a reader may see which one it was.
				e.CertSerial, e.CertSHA256, e.CertNotAfter = c.Serial, c.SHA256, c.NotAfter
			}
			if r.Withhold == "" {
				err := requireWorkerAgent(ctx, tx, e.AgentID, e.TeamID)
				if errors.Is(err, domain.ErrDelegationDenied) {
					r.Withhold = "The certificate was withheld: the agent may not have one any more."
				} else if err != nil {
					return err
				}
			}
			if r.Withhold != "" {
				closeWorkerEnrollment(e, r.Withhold)
			} else if e.Status == domain.WorkerPending {
				e.Status, e.Detail = domain.WorkerEnrolled, ""
			}
		case domain.SigningUnknown:
			if e.Status == domain.WorkerPending {
				e.Status, e.Detail = domain.WorkerUnknown, "The CA did not confirm whether it signed."
			}
		case domain.SigningRefused:
			if e.Status == domain.WorkerPending {
				e.Status, e.Detail = domain.WorkerFailed, "The CA refused to sign."
			}
		}
		return saveWorkerEnrollment(ctx, tx, &before, e)
	})
	if err != nil {
		return nil, err
	}
	return e, nil
}

// GetWorkerSigning: see domain.WorkerEnrollmentStore.
func (s *Store) GetWorkerSigning(ctx context.Context, enrollmentID string) (*domain.EnrollmentSigning, error) {
	return getWorkerSigning(ctx, s.db, "enrollment_id = ?", enrollmentID)
}

// RetireWorkerEnrollment: see domain.WorkerEnrollmentStore.
func (s *Store) RetireWorkerEnrollment(ctx context.Context, call domain.ProvisioningCall, id string) (*domain.WorkerEnrollment, error) {
	return s.changeWorkerEnrollment(ctx, id, func(tx *sql.Tx, e *domain.WorkerEnrollment) error {
		found, err := findProvisioningOp(ctx, tx, call)
		if err != nil || found != nil {
			return err
		}
		closeWorkerEnrollment(e, "")
		return insertProvisioningOp(ctx, tx, &domain.ProvisioningOperation{ProvisioningCall: call, Done: true, ResourceID: id}, 0)
	})
}

// CloseWorkerEnrollment: see domain.WorkerEnrollmentStore.
func (s *Store) CloseWorkerEnrollment(ctx context.Context, id, detail string) error {
	_, err := s.changeWorkerEnrollment(ctx, id, func(_ *sql.Tx, e *domain.WorkerEnrollment) error {
		closeWorkerEnrollment(e, detail)
		return nil
	})
	return err
}

// MarkWorkerSigningRevoked: see domain.WorkerEnrollmentStore.
func (s *Store) MarkWorkerSigningRevoked(ctx context.Context, operationID string, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, policySQL("UPDATE worker_attempt_signings SET revoked_at = ? WHERE operation_id = ? AND revoked_at = 0"), at.Unix(), operationID); err != nil {
		return fmt.Errorf("mark worker certificate revoked: %w", err)
	}
	return nil
}

// MarkWorkerNodeRetired: see domain.WorkerEnrollmentStore.
func (s *Store) MarkWorkerNodeRetired(ctx context.Context, id string) error {
	_, err := s.changeWorkerEnrollment(ctx, id, func(_ *sql.Tx, e *domain.WorkerEnrollment) error {
		if e.Status != domain.WorkerRetiring {
			return domain.ErrResourceChanged
		}
		e.NodeRetired = true
		return nil
	})
	return err
}

// SettleWorkerRetirement: see domain.WorkerEnrollmentStore.
func (s *Store) SettleWorkerRetirement(ctx context.Context, id string, now time.Time) (*domain.WorkerEnrollment, error) {
	return s.changeWorkerEnrollment(ctx, id, func(tx *sql.Tx, e *domain.WorkerEnrollment) error {
		if e.Status != domain.WorkerRetiring || !e.NodeRetired {
			return nil
		}
		sg, err := findWorkerSigning(ctx, tx, id)
		if err != nil {
			return err
		}
		if sg != nil {
			switch sg.State {
			case domain.SigningIssued:
				if sg.RevokedAt.IsZero() && !sg.Certificate.NotAfter.Before(now) {
					return nil
				}
			case domain.SigningDispatched, domain.SigningUnknown:
				if !sg.MaxNotAfter.Before(now) {
					return nil
				}
			}
		}
		e.Status = domain.WorkerRetired
		return nil
	})
}

// WorkerCertificateFenced: see domain.WorkerEnrollmentStore.
func (s *Store) WorkerCertificateFenced(ctx context.Context, sha256 string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, policySQL(`SELECT COUNT(*) FROM worker_attempt_signings s JOIN worker_attempt_enrollments e ON e.id = s.enrollment_id
		WHERE s.cert_sha256 = ? AND e.status <> 'enrolled'`), sha256).Scan(&n); err != nil {
		return false, fmt.Errorf("check worker certificate: %w", err)
	}
	return n > 0, nil
}
