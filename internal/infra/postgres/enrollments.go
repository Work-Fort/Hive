// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between the sqlite and
// postgres stores. Everything that changes an enrollment or its signings takes
// the directory lock, as fencing and deleting an agent do.

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

const enrollmentCols = `id, agent_id, team_id, mode, status, node_id, node_url, drive_id, common_name, dns_name,
	token_hash, token_expires, api_key_id, cert_serial, cert_sha256, cert_not_after, revision, detail, sessions_closed, node_retired`

// openEnrollment holds for an enrollment that isn't over.
const openEnrollment = "status IN ('pending', 'enrolled', 'unknown_outcome', 'revocation_pending')"

func unixTS(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func fromUnixTS(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

func scanEnrollment(row interface{ Scan(...any) error }) (*domain.AgentEnrollment, error) {
	var e domain.AgentEnrollment
	var tokenExpires, notAfter, closed int64
	if err := row.Scan(&e.ID, &e.AgentID, &e.TeamID, &e.Mode, &e.Status, &e.NodeID, &e.NodeURL, &e.DriveID, &e.CommonName, &e.DNSName,
		&e.TokenHash, &tokenExpires, &e.APIKeyID, &e.CertSerial, &e.CertSHA256, &notAfter, &e.Revision, &e.Detail, &closed, &e.NodeRetired); err != nil {
		return nil, err
	}
	e.TokenExpires, e.CertNotAfter, e.SessionsClosed = fromUnixTS(tokenExpires), fromUnixTS(notAfter), fromUnixTS(closed)
	return &e, nil
}

func getEnrollment(ctx context.Context, q policyQuerier, id string) (*domain.AgentEnrollment, error) {
	e, err := scanEnrollment(q.QueryRowContext(ctx, policySQL("SELECT "+enrollmentCols+" FROM agent_enrollments WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: enrollment", domain.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get enrollment: %w", err)
	}
	return e, nil
}

// saveEnrollment stores what changes after e was created.
func saveEnrollment(ctx context.Context, tx *sql.Tx, e *domain.AgentEnrollment) error {
	if _, err := tx.ExecContext(ctx, policySQL(`UPDATE agent_enrollments SET status = ?, token_hash = ?, token_expires = ?, api_key_id = ?,
		cert_serial = ?, cert_sha256 = ?, cert_not_after = ?, revision = ?, detail = ?, sessions_closed = ?, node_retired = ?, updated_at = ? WHERE id = ?`),
		string(e.Status), e.TokenHash, unixTS(e.TokenExpires), e.APIKeyID, e.CertSerial, e.CertSHA256, unixTS(e.CertNotAfter),
		e.Revision, e.Detail, unixTS(e.SessionsClosed), policyBool(e.NodeRetired), time.Now().Unix(), e.ID); err != nil {
		return fmt.Errorf("save enrollment: %w", err)
	}
	return nil
}

const signingCols = `operation_id, enrollment_id, csr_fingerprint, current_serial, state, lease_until, max_not_after,
	certificate_pem, ca_pem, cert_serial, cert_sha256, not_before, not_after, revoked_at`

func listSignings(ctx context.Context, q policyQuerier, where string, args ...any) ([]*domain.EnrollmentSigning, error) {
	rows, err := q.QueryContext(ctx, policySQL("SELECT "+signingCols+" FROM agent_enrollment_signings WHERE "+where+" ORDER BY created_at, operation_id"), args...)
	if err != nil {
		return nil, fmt.Errorf("list signings: %w", err)
	}
	defer rows.Close()
	var out []*domain.EnrollmentSigning
	for rows.Next() {
		var s domain.EnrollmentSigning
		var lease, maxAfter, before, after, revoked int64
		c := &s.Certificate
		if err := rows.Scan(&s.OperationID, &s.EnrollmentID, &s.CSRFingerprint, &s.CurrentSerial, &s.State, &lease, &maxAfter,
			&c.CertificatePEM, &c.CAPEM, &c.Serial, &c.SHA256, &before, &after, &revoked); err != nil {
			return nil, fmt.Errorf("scan signing: %w", err)
		}
		s.LeaseUntil, s.MaxNotAfter, s.RevokedAt = fromUnixTS(lease), fromUnixTS(maxAfter), fromUnixTS(revoked)
		c.NotBefore, c.NotAfter = fromUnixTS(before), fromUnixTS(after)
		out = append(out, &s)
	}
	return out, rows.Err()
}

func setSigningState(ctx context.Context, tx *sql.Tx, operationID, state string) error {
	if _, err := tx.ExecContext(ctx, policySQL("UPDATE agent_enrollment_signings SET state = ?, lease_until = 0 WHERE operation_id = ?"), state, operationID); err != nil {
		return fmt.Errorf("set signing state: %w", err)
	}
	return nil
}

// changeEnrollment runs change on the enrollment and saves it.
func (s *Store) changeEnrollment(ctx context.Context, id string, change func(tx *sql.Tx, e *domain.AgentEnrollment) error) (e *domain.AgentEnrollment, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		if e, err = getEnrollment(ctx, tx, id); err != nil {
			return err
		}
		if err := change(tx, e); err != nil {
			return err
		}
		return saveEnrollment(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	return e, nil
}

// fenceEnrollment stops every signing and renewal of e for good.
func fenceEnrollment(e *domain.AgentEnrollment) {
	switch e.Status {
	case domain.EnrollmentRevoking, domain.EnrollmentRevoked:
		return
	case domain.EnrollmentWaiting, domain.EnrollmentFailed:
		// There is no credential of Hive's that anything could accept.
		e.Status, e.Detail = domain.EnrollmentRevoked, ""
		e.Revision++
		return
	}
	e.Status, e.TokenHash, e.TokenExpires, e.SessionsClosed = domain.EnrollmentRevoking, "", time.Time{}, time.Time{}
	e.Revision++
	e.Detail = "Fenced. The old credential may still be accepted."
}

// fenceAgentEnrollments fences what the agent has. The caller holds the
// directory lock.
func fenceAgentEnrollments(ctx context.Context, tx *sql.Tx, agentID string) error {
	list, err := listEnrollments(ctx, tx, "agent_id = ? AND ("+openEnrollment+" OR status = 'waiting_for_user')", agentID)
	if err != nil {
		return err
	}
	for _, e := range list {
		fenceEnrollment(e)
		if err := saveEnrollment(ctx, tx, e); err != nil {
			return err
		}
	}
	return nil
}

func listEnrollments(ctx context.Context, q policyQuerier, where string, args ...any) ([]*domain.AgentEnrollment, error) {
	rows, err := q.QueryContext(ctx, policySQL("SELECT "+enrollmentCols+" FROM agent_enrollments WHERE "+where+" ORDER BY created_at, id"), args...)
	if err != nil {
		return nil, fmt.Errorf("list enrollments: %w", err)
	}
	defer rows.Close()
	var out []*domain.AgentEnrollment
	for rows.Next() {
		e, err := scanEnrollment(rows)
		if err != nil {
			return nil, fmt.Errorf("scan enrollment: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func reactivationBlocked(ctx context.Context, q policyQuerier, agentID string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM agent_enrollments WHERE agent_id = ? AND status = 'revocation_pending'"), agentID).Scan(&n); err != nil {
		return false, fmt.Errorf("check old credentials: %w", err)
	}
	return n > 0, nil
}

// requireNoOldCredential fails while a removed agent's credential may still be
// accepted for agentID.
func requireNoOldCredential(ctx context.Context, q policyQuerier, agentID string) error {
	blocked, err := reactivationBlocked(ctx, q, agentID)
	if err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("%w: a credential of an earlier agent %q may still be accepted", domain.ErrHasDependencies, agentID)
	}
	return nil
}

// ReactivationBlocked: see domain.EnrollmentStore.
func (s *Store) ReactivationBlocked(ctx context.Context, agentID string) (bool, error) {
	return reactivationBlocked(ctx, s.db, agentID)
}

// CertificateFenced: see domain.EnrollmentStore.
func (s *Store) CertificateFenced(ctx context.Context, sha256 string) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, policySQL(`SELECT COUNT(*) FROM agent_enrollment_signings s JOIN agent_enrollments e ON e.id = s.enrollment_id
		WHERE s.cert_sha256 = ? AND e.status IN ('revocation_pending', 'revoked', 'failed')`), sha256).Scan(&n); err != nil {
		return false, fmt.Errorf("check certificate: %w", err)
	}
	return n > 0, nil
}

// GetAgentEnrollment: see domain.EnrollmentStore.
func (s *Store) GetAgentEnrollment(ctx context.Context, id string) (*domain.AgentEnrollment, error) {
	return getEnrollment(ctx, s.db, id)
}

// ListAgentEnrollments: see domain.EnrollmentStore.
func (s *Store) ListAgentEnrollments(ctx context.Context, agentID string, status domain.EnrollmentStatus) ([]*domain.AgentEnrollment, error) {
	where, args := "1 = 1", []any{}
	if agentID != "" {
		where, args = where+" AND agent_id = ?", append(args, agentID)
	}
	if status != "" {
		where, args = where+" AND status = ?", append(args, string(status))
	}
	return listEnrollments(ctx, s.db, where, args...)
}

// liveAgent returns the locked agent when it may have a credential: it exists,
// is on and isn't being removed. Nil otherwise. The lock lets rows that refer
// to the agent be added: their writers go on to change the agent, for which
// they wait for a guarded write, so that must not wait for them.
func liveAgent(ctx context.Context, tx *sql.Tx, agentID string) (*provisioningAgent, error) {
	agent, err := lockProvisioningAgent(ctx, tx, agentID, profileForNoKeyUpdate)
	if err != nil || agent == nil || agent.fence != "" {
		return nil, err
	}
	var enabled bool
	if err := tx.QueryRowContext(ctx, policySQL("SELECT enabled FROM agents WHERE id = ?"), agentID).Scan(&enabled); err != nil {
		return nil, fmt.Errorf("read agent switch: %w", err)
	}
	if !enabled {
		return nil, nil
	}
	return agent, nil
}

// assigned reports whether the agent's wake spec names e's node and drive.
func assigned(ctx context.Context, tx *sql.Tx, e *domain.AgentEnrollment) (bool, error) {
	var n int
	if err := tx.QueryRowContext(ctx, policySQL("SELECT COUNT(*) FROM agent_wake_specs WHERE agent_id = ? AND node_id = ? AND secrets_drive = ?"),
		e.AgentID, e.NodeID, e.DriveID).Scan(&n); err != nil {
		return false, fmt.Errorf("check agent node: %w", err)
	}
	return n > 0, nil
}

// BeginAgentEnrollment: see domain.EnrollmentStore.
func (s *Store) BeginAgentEnrollment(ctx context.Context, call domain.ProvisioningCall, e *domain.AgentEnrollment) (out *domain.AgentEnrollment, replayed bool, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		found, err := findProvisioningOp(ctx, tx, call)
		if err != nil {
			return err
		}
		if found != nil {
			replayed = true
			out, err = getEnrollment(ctx, tx, found.ResourceID)
			return err
		}
		agent, err := liveAgent(ctx, tx, e.AgentID)
		if err != nil {
			return err
		}
		if agent == nil || agent.teamID != call.TeamID {
			return domain.ErrDelegationDenied
		}
		open, err := listEnrollments(ctx, tx, "agent_id = ? AND "+openEnrollment, e.AgentID)
		if err != nil {
			return err
		}
		if len(open) > 0 {
			return domain.ErrResourceInUse
		}
		if e.Mode == domain.EnrollmentHostCSR {
			// The wake spec was read before this transaction.
			if ok, err := assigned(ctx, tx, e); err != nil {
				return err
			} else if !ok {
				return domain.ErrResourceChanged
			}
		}
		now := time.Now().Unix()
		if _, err := tx.ExecContext(ctx, policySQL(`INSERT INTO agent_enrollments (id, agent_id, team_id, mode, status, node_id, node_url, drive_id,
			common_name, dns_name, detail, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
			e.ID, e.AgentID, e.TeamID, string(e.Mode), string(e.Status), e.NodeID, e.NodeURL, e.DriveID, e.CommonName, e.DNSName, e.Detail, now, now); err != nil {
			return fmt.Errorf("insert enrollment: %w", err)
		}
		op := &domain.ProvisioningOperation{ProvisioningCall: call, Done: true, ResourceID: e.ID, CreateRevision: 1}
		if err := insertProvisioningOp(ctx, tx, op, 0); err != nil {
			return err
		}
		out, err = getEnrollment(ctx, tx, e.ID)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return out, replayed, nil
}

// unsigned fails unless e is pending and the CA was never asked for it.
func unsigned(ctx context.Context, tx *sql.Tx, e *domain.AgentEnrollment) error {
	signings, err := listSignings(ctx, tx, "enrollment_id = ?", e.ID)
	if err != nil {
		return err
	}
	if e.Status != domain.EnrollmentPending || len(signings) > 0 {
		return domain.ErrResourceChanged
	}
	return nil
}

// SetEnrollmentToken: see domain.EnrollmentStore.
func (s *Store) SetEnrollmentToken(ctx context.Context, id, hash string, expires time.Time) error {
	_, err := s.changeEnrollment(ctx, id, func(tx *sql.Tx, e *domain.AgentEnrollment) error {
		e.TokenHash, e.TokenExpires = hash, expires
		return unsigned(ctx, tx, e)
	})
	return err
}

// SetEnrollmentAPIKey: see domain.EnrollmentStore.
func (s *Store) SetEnrollmentAPIKey(ctx context.Context, id, keyID string) error {
	_, err := s.changeEnrollment(ctx, id, func(tx *sql.Tx, e *domain.AgentEnrollment) error {
		e.APIKeyID = keyID
		return unsigned(ctx, tx, e)
	})
	return err
}

// FinishPendingEnrollment: see domain.EnrollmentStore.
func (s *Store) FinishPendingEnrollment(ctx context.Context, id string, status domain.EnrollmentStatus, detail string) error {
	_, err := s.changeEnrollment(ctx, id, func(tx *sql.Tx, e *domain.AgentEnrollment) error {
		if err := unsigned(ctx, tx, e); err != nil {
			return err
		}
		e.Status, e.Detail, e.TokenHash, e.TokenExpires = status, detail, "", time.Time{}
		if status != domain.EnrollmentPending {
			e.Revision++
		}
		return nil
	})
	if errors.Is(err, domain.ErrResourceChanged) {
		return nil
	}
	return err
}

// BeginSigning: see domain.EnrollmentStore.
func (s *Store) BeginSigning(ctx context.Context, c domain.SigningClaim) (e *domain.AgentEnrollment, out *domain.EnrollmentSigning, dispatch bool, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		e, err = getEnrollment(ctx, tx, c.EnrollmentID)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.ErrDelegationDenied
		}
		if err != nil {
			return err
		}
		if e.Mode != domain.EnrollmentHostCSR || c.NodeID == "" || e.NodeID != c.NodeID || e.AgentID != c.AgentID || e.DriveID != c.DriveID {
			return domain.ErrDelegationDenied
		}
		switch e.Status {
		case domain.EnrollmentPending, domain.EnrollmentEnrolled, domain.EnrollmentUnknown:
		default:
			return domain.ErrDelegationDenied
		}
		if agent, err := liveAgent(ctx, tx, e.AgentID); err != nil {
			return err
		} else if agent == nil || agent.teamID != e.TeamID {
			return domain.ErrDelegationDenied
		}
		if ok, err := assigned(ctx, tx, e); err != nil {
			return err
		} else if !ok {
			return domain.ErrDelegationDenied
		}
		signings, err := listSignings(ctx, tx, "enrollment_id = ?", e.ID)
		if err != nil {
			return err
		}
		var again *domain.EnrollmentSigning
		for _, x := range signings {
			if x.CSRFingerprint == c.CSRFingerprint && x.CurrentSerial == c.CurrentSerial {
				again = x
			}
		}
		if again != nil && (again.State == domain.SigningIssued || again.State == domain.SigningUnknown || again.State == domain.SigningDispatched) {
			out = again
			return nil
		}
		// Only a new request gets here.
		if !c.Renewal {
			if len(signings) > 0 || e.Status != domain.EnrollmentPending || c.TokenHash == "" || e.TokenHash == "" ||
				subtle.ConstantTimeCompare([]byte(c.TokenHash), []byte(e.TokenHash)) != 1 || !c.Now.Before(e.TokenExpires) {
				return domain.ErrDelegationDenied
			}
		} else {
			if e.CertSerial == "" || e.CertSerial != c.CurrentSerial {
				return domain.ErrDelegationDenied
			}
			for _, x := range signings {
				if x.State == domain.SigningDispatched && x.LeaseUntil.After(c.Now) {
					return &domain.OperationInProgressError{ID: x.OperationID}
				}
				if x.State == domain.SigningDispatched || x.State == domain.SigningUnknown {
					return nil
				}
			}
			if e.Status != domain.EnrollmentEnrolled {
				return domain.ErrDelegationDenied
			}
		}
		if again != nil { // refused or lapsed: the CA has nothing for it
			if _, err := tx.ExecContext(ctx, policySQL("DELETE FROM agent_enrollment_signings WHERE operation_id = ?"), again.OperationID); err != nil {
				return fmt.Errorf("replace signing: %w", err)
			}
		}
		e.TokenHash, e.TokenExpires = "", time.Time{}
		if err := saveEnrollment(ctx, tx, e); err != nil {
			return err
		}
		out = &domain.EnrollmentSigning{
			OperationID: c.OperationID, EnrollmentID: e.ID, CSRFingerprint: c.CSRFingerprint, CurrentSerial: c.CurrentSerial,
			State: domain.SigningDispatched, LeaseUntil: c.Now.Add(c.Lease), MaxNotAfter: c.MaxNotAfter,
		}
		if _, err := tx.ExecContext(ctx, policySQL(`INSERT INTO agent_enrollment_signings (operation_id, enrollment_id, csr_fingerprint, current_serial,
			state, lease_until, max_not_after, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`),
			out.OperationID, out.EnrollmentID, out.CSRFingerprint, out.CurrentSerial, out.State, out.LeaseUntil.Unix(), out.MaxNotAfter.Unix(), c.Now.Unix()); err != nil {
			return fmt.Errorf("record signing: %w", err)
		}
		dispatch = true
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	return e, out, dispatch, nil
}

// FinishSigning: see domain.EnrollmentStore.
func (s *Store) FinishSigning(ctx context.Context, operationID, state string, cert *domain.IssuedCertificate) (e *domain.AgentEnrollment, err error) {
	err = s.withProvisioningTx(ctx, func(tx *sql.Tx) error {
		found, err := listSignings(ctx, tx, "operation_id = ?", operationID)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return fmt.Errorf("%w: signing", domain.ErrNotFound)
		}
		sg := found[0]
		if e, err = getEnrollment(ctx, tx, sg.EnrollmentID); err != nil {
			return err
		}
		if sg.State != domain.SigningDispatched && sg.State != domain.SigningUnknown || sg.State == state {
			return nil
		}
		if state == domain.SigningIssued {
			if _, err := tx.ExecContext(ctx, policySQL(`UPDATE agent_enrollment_signings SET certificate_pem = ?, ca_pem = ?, cert_serial = ?,
				cert_sha256 = ?, not_before = ?, not_after = ? WHERE operation_id = ?`),
				cert.CertificatePEM, cert.CAPEM, cert.Serial, cert.SHA256, cert.NotBefore.Unix(), cert.NotAfter.Unix(), operationID); err != nil {
				return fmt.Errorf("record certificate: %w", err)
			}
		}
		if err := setSigningState(ctx, tx, operationID, state); err != nil {
			return err
		}
		if state == domain.SigningIssued {
			// Also when fenced: this certificate has to be revoked too.
			e.CertSerial, e.CertSHA256, e.CertNotAfter = cert.Serial, cert.SHA256, cert.NotAfter
		}
		switch e.Status {
		case domain.EnrollmentPending, domain.EnrollmentEnrolled, domain.EnrollmentUnknown:
			e.Revision++
			switch {
			case state == domain.SigningIssued:
				e.Status, e.Detail = domain.EnrollmentEnrolled, ""
			case state == domain.SigningUnknown:
				e.Status, e.Detail = domain.EnrollmentUnknown, "It is not known whether the certificate authority issued a certificate."
			case e.CertSerial != "":
				e.Status, e.Detail = domain.EnrollmentEnrolled, "The certificate authority refused a renewal."
			default:
				e.Status, e.Detail = domain.EnrollmentFailed, "The certificate authority refused the request."
			}
		}
		return saveEnrollment(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	return e, nil
}

// ListEnrollmentSignings: see domain.EnrollmentStore.
func (s *Store) ListEnrollmentSignings(ctx context.Context, enrollmentID string) ([]*domain.EnrollmentSigning, error) {
	return listSignings(ctx, s.db, "enrollment_id = ?", enrollmentID)
}

// ListStaleSignings: see domain.EnrollmentStore.
func (s *Store) ListStaleSignings(ctx context.Context, now time.Time) ([]*domain.EnrollmentSigning, error) {
	return listSignings(ctx, s.db, "state = 'dispatched' AND lease_until <= ?", now.Unix())
}

// settleUnknown moves the unknown signings of e that match to state, and e
// back to what it was before them when none is left.
func settleUnknown(ctx context.Context, tx *sql.Tx, e *domain.AgentEnrollment, state, detail string, match func(*domain.EnrollmentSigning) bool) error {
	signings, err := listSignings(ctx, tx, "enrollment_id = ? AND state IN ('unknown', 'dispatched')", e.ID)
	if err != nil {
		return err
	}
	left := 0
	for _, sg := range signings {
		if !match(sg) {
			left++
			continue
		}
		if err := setSigningState(ctx, tx, sg.OperationID, state); err != nil {
			return err
		}
	}
	if e.Status != domain.EnrollmentUnknown || left > 0 {
		return nil
	}
	e.Status, e.Detail = domain.EnrollmentFailed, detail
	if e.CertSerial != "" {
		e.Status = domain.EnrollmentEnrolled
	}
	e.Revision++
	return nil
}

// LapseSignings: see domain.EnrollmentStore.
func (s *Store) LapseSignings(ctx context.Context, now time.Time) error {
	due, err := listSignings(ctx, s.db, "state = 'unknown' AND max_not_after < ?", now.Unix())
	if err != nil {
		return err
	}
	for _, sg := range due {
		if _, err := s.changeEnrollment(ctx, sg.EnrollmentID, func(tx *sql.Tx, e *domain.AgentEnrollment) error {
			return settleUnknown(ctx, tx, e, domain.SigningLapsed, "Whatever the certificate authority issued has expired.", func(x *domain.EnrollmentSigning) bool {
				return x.State == domain.SigningUnknown && x.MaxNotAfter.Before(now)
			})
		}); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileEnrollment: see domain.EnrollmentStore.
func (s *Store) ReconcileEnrollment(ctx context.Context, id string) (*domain.AgentEnrollment, error) {
	return s.changeEnrollment(ctx, id, func(tx *sql.Tx, e *domain.AgentEnrollment) error {
		return settleUnknown(ctx, tx, e, domain.SigningRefused, "An operator reconciled the unknown certificate.", func(x *domain.EnrollmentSigning) bool {
			return x.State == domain.SigningUnknown
		})
	})
}

// RevokeEnrollment: see domain.EnrollmentStore.
func (s *Store) RevokeEnrollment(ctx context.Context, call domain.ProvisioningCall, id string) (e *domain.AgentEnrollment, err error) {
	return s.changeEnrollment(ctx, id, func(tx *sql.Tx, e *domain.AgentEnrollment) error {
		if e.TeamID != call.TeamID {
			return domain.ErrDelegationDenied
		}
		found, err := findProvisioningOp(ctx, tx, call)
		if err != nil || found != nil {
			return err
		}
		fenceEnrollment(e)
		return insertProvisioningOp(ctx, tx, &domain.ProvisioningOperation{ProvisioningCall: call, Done: true, ResourceID: id}, 0)
	})
}

// MarkSigningRevoked: see domain.EnrollmentStore.
func (s *Store) MarkSigningRevoked(ctx context.Context, operationID string, at time.Time) error {
	if _, err := s.db.ExecContext(ctx, policySQL("UPDATE agent_enrollment_signings SET revoked_at = ? WHERE operation_id = ? AND revoked_at = 0"), at.Unix(), operationID); err != nil {
		return fmt.Errorf("mark certificate revoked: %w", err)
	}
	return nil
}

// MarkNodeRetired: see domain.EnrollmentStore.
func (s *Store) MarkNodeRetired(ctx context.Context, id string) error {
	_, err := s.changeEnrollment(ctx, id, func(_ *sql.Tx, e *domain.AgentEnrollment) error {
		e.NodeRetired = true
		return nil
	})
	return err
}

// ConfirmSessionsClosed: see domain.EnrollmentStore.
func (s *Store) ConfirmSessionsClosed(ctx context.Context, id string, now time.Time) error {
	_, err := s.changeEnrollment(ctx, id, func(tx *sql.Tx, e *domain.AgentEnrollment) error {
		if e.Status != domain.EnrollmentRevoking {
			return fmt.Errorf("%w: the enrollment is not being revoked", domain.ErrResourceChanged)
		}
		waiting, _, err := acceptedCertificates(ctx, tx, id, now)
		if err != nil {
			return err
		}
		if waiting != "" {
			return fmt.Errorf("%w: %s", domain.ErrResourceInUse, waiting)
		}
		e.SessionsClosed = now
		return nil
	})
	return err
}

// acceptedCertificates says why a certificate of the enrollment may still be
// good, or returns "" with the latest expiry (zero: nothing was issued).
func acceptedCertificates(ctx context.Context, tx *sql.Tx, id string, now time.Time) (waiting string, last time.Time, err error) {
	signings, err := listSignings(ctx, tx, "enrollment_id = ?", id)
	if err != nil {
		return "", last, err
	}
	for _, sg := range signings {
		switch sg.State {
		case domain.SigningIssued:
			if sg.RevokedAt.IsZero() && !sg.Certificate.NotAfter.Before(now) {
				waiting = "The certificate authority has not confirmed the revocation."
			}
			if sg.Certificate.NotAfter.After(last) {
				last = sg.Certificate.NotAfter
			}
		case domain.SigningDispatched, domain.SigningUnknown:
			if !sg.MaxNotAfter.Before(now) {
				waiting = "It is not known whether the certificate authority issued another certificate."
			}
			if sg.MaxNotAfter.After(last) {
				last = sg.MaxNotAfter
			}
		}
	}
	return waiting, last, nil
}

// SettleRevocation: see domain.EnrollmentStore.
func (s *Store) SettleRevocation(ctx context.Context, id string, now time.Time, sessionGrace time.Duration) (*domain.AgentEnrollment, error) {
	return s.changeEnrollment(ctx, id, func(tx *sql.Tx, e *domain.AgentEnrollment) error {
		if e.Status != domain.EnrollmentRevoking {
			return nil
		}
		waiting, last, err := acceptedCertificates(ctx, tx, id, now)
		if err != nil {
			return err
		}
		closed := last.IsZero() || !e.SessionsClosed.IsZero() || (sessionGrace > 0 && now.After(last.Add(sessionGrace)))
		switch {
		case waiting != "":
			e.Detail = waiting
		case !closed:
			e.Detail = "A service may still have a session of the old certificate."
		default:
			// The revision counts what the credential can do, and that ended
			// with the fence.
			e.Status, e.Detail = domain.EnrollmentRevoked, ""
		}
		return nil
	})
}
