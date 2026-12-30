// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

var enrollmentStatuses = map[domain.EnrollmentStatus]hivev1.AgentEnrollmentStatus{
	domain.EnrollmentPending:  hivev1.AgentEnrollmentStatus_AGENT_ENROLLMENT_STATUS_PENDING,
	domain.EnrollmentEnrolled: hivev1.AgentEnrollmentStatus_AGENT_ENROLLMENT_STATUS_ENROLLED,
	domain.EnrollmentUnknown:  hivev1.AgentEnrollmentStatus_AGENT_ENROLLMENT_STATUS_UNKNOWN_OUTCOME,
	domain.EnrollmentFailed:   hivev1.AgentEnrollmentStatus_AGENT_ENROLLMENT_STATUS_FAILED,
	domain.EnrollmentRevoking: hivev1.AgentEnrollmentStatus_AGENT_ENROLLMENT_STATUS_REVOCATION_PENDING,
	domain.EnrollmentRevoked:  hivev1.AgentEnrollmentStatus_AGENT_ENROLLMENT_STATUS_REVOKED,
	domain.EnrollmentWaiting:  hivev1.AgentEnrollmentStatus_AGENT_ENROLLMENT_STATUS_WAITING_FOR_USER,
}

var enrollmentModes = map[domain.EnrollmentMode]hivev1.EnrollmentMode{
	domain.EnrollmentHostCSR:  hivev1.EnrollmentMode_ENROLLMENT_MODE_HOST_CSR_ENROLL,
	domain.EnrollmentLocalKey: hivev1.EnrollmentMode_ENROLLMENT_MODE_LOCAL_API_KEY,
	domain.EnrollmentManual:   hivev1.EnrollmentMode_ENROLLMENT_MODE_MANUAL,
}

// enrollmentMessage has only what is public: never a token, key or certificate.
func enrollmentMessage(e *domain.AgentEnrollment) *hivev1.AgentEnrollment {
	out := &hivev1.AgentEnrollment{
		EnrollmentId: e.ID, AgentId: e.AgentID, Status: enrollmentStatuses[e.Status], Mode: enrollmentModes[e.Mode],
		CertSha256: e.CertSHA256, SecretsDriveId: e.DriveID, Revision: e.Revision, ReactivationBlocked: e.ReactivationBlocked(),
		Detail: e.Detail, CertSerial: e.CertSerial, NodeId: e.NodeID,
	}
	if !e.CertNotAfter.IsZero() {
		out.CertNotAfter = timestamppb.New(e.CertNotAfter)
	}
	return out
}

func registerEnrollmentRoutes(api huma.API, p *provisioner) {
	const refusals = " Refused calls answer a workfort.common.v1.ProvisioningError."
	const delegated = " For a service that acts for a person, as the other provisioning routes." + refusals
	const nodes = " Only for the enrollment certificate of the node that the enrollment is bound to, on the mTLS listener." + refusals
	op := func(id, path, summary, description string) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: http.MethodPost, Path: path, Summary: summary, Description: description,
			DefaultStatus: http.StatusOK, Tags: []string{"Enrollment"}, SkipValidateBody: true,
		}
	}
	const enrollments = "/v1/provisioning/enrollments/{id}/"

	huma.Register(api, op("enroll-agent", "/v1/provisioning/agents/{id}/enrollment", "Give an agent its credential",
		"Idempotent. The answer may still be PENDING; it never has a key, certificate or token."+delegated),
		func(ctx context.Context, in *provisioningIDInput[hivev1.EnrollAgentIdentityRequest, *hivev1.EnrollAgentIdentityRequest]) (*provisioningOutput[hivev1.EnrollAgentIdentityResponse, *hivev1.EnrollAgentIdentityResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetAgentId() != in.ID {
				return nil, refuse(codeInvalid, "agent_id must be the agent of the path.")
			}
			e, err := p.enroll(ctx, req)
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.EnrollAgentIdentityResponse](wire.Marshal(&hivev1.EnrollAgentIdentityResponse{Enrollment: enrollmentMessage(e)}))
		})
	huma.Register(api, op("get-agent-enrollment", enrollments+"status", "Read an enrollment", "Changes nothing that the caller asked for."+delegated),
		func(ctx context.Context, in *provisioningIDInput[hivev1.GetAgentEnrollmentRequest, *hivev1.GetAgentEnrollmentRequest]) (*provisioningOutput[hivev1.GetAgentEnrollmentResponse, *hivev1.GetAgentEnrollmentResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetEnrollmentId() != in.ID {
				return nil, refuse(codeInvalid, "enrollment_id must be the enrollment of the path.")
			}
			e, err := p.enrollmentStatus(ctx, req)
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.GetAgentEnrollmentResponse](wire.Marshal(&hivev1.GetAgentEnrollmentResponse{Enrollment: enrollmentMessage(e)}))
		})
	huma.Register(api, op("revoke-agent-enrollment", enrollments+"revoke", "End an enrollment",
		"Idempotent. Stops signing and renewal at once, also while the node is off. Until the status is REVOKED the old credential may still be accepted, and the agent can't be woken or enrolled."+delegated),
		func(ctx context.Context, in *provisioningIDInput[hivev1.RevokeAgentEnrollmentRequest, *hivev1.RevokeAgentEnrollmentRequest]) (*provisioningOutput[hivev1.RevokeAgentEnrollmentResponse, *hivev1.RevokeAgentEnrollmentResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetEnrollmentId() != in.ID {
				return nil, refuse(codeInvalid, "enrollment_id must be the enrollment of the path.")
			}
			e, err := p.revokeEnrollment(ctx, req)
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.RevokeAgentEnrollmentResponse](wire.Marshal(&hivev1.RevokeAgentEnrollmentResponse{Enrollment: enrollmentMessage(e)}))
		})
	huma.Register(api, op("sign-agent-enrollment-csr", hiveauth.NodeEnrollmentPath+"sign", "Have an agent's first certificate signed",
		"The same request gets the same certificate. UNKNOWN_OUTCOME: the CA may have issued one, and nothing more is signed."+nodes),
		func(ctx context.Context, in *provisioningInput[hivev1.SignAgentEnrollmentCSRRequest, *hivev1.SignAgentEnrollmentCSRRequest]) (*provisioningOutput[hivev1.SignAgentEnrollmentCSRResponse, *hivev1.SignAgentEnrollmentCSRResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			c := domain.SigningClaim{
				EnrollmentID: req.GetEnrollmentId(), NodeID: req.GetNodeId(), AgentID: req.GetAgentId(), DriveID: req.GetDriveId(), CSRFingerprint: req.GetCsrFingerprint(),
			}
			if t := req.GetEnrollmentToken(); t != "" {
				c.TokenHash = hashToken(t)
			}
			status, cert, err := p.signFor(ctx, c, req.GetCsrPem())
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.SignAgentEnrollmentCSRResponse](wire.Marshal(&hivev1.SignAgentEnrollmentCSRResponse{EnrollmentId: c.EnrollmentID, Status: status, Certificate: cert}))
		})
	huma.Register(api, op("renew-agent-certificate", hiveauth.NodeEnrollmentPath+"renew", "Have an agent's next certificate signed",
		"The same request gets the same certificate."+nodes),
		func(ctx context.Context, in *provisioningInput[hivev1.RenewAgentCertificateRequest, *hivev1.RenewAgentCertificateRequest]) (*provisioningOutput[hivev1.RenewAgentCertificateResponse, *hivev1.RenewAgentCertificateResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			c := domain.SigningClaim{
				EnrollmentID: req.GetEnrollmentId(), NodeID: req.GetNodeId(), AgentID: req.GetAgentId(), DriveID: req.GetDriveId(), CSRFingerprint: req.GetCsrFingerprint(),
				Renewal: true, CurrentSerial: req.GetCurrentCertSerial(),
			}
			if c.CurrentSerial == "" {
				return nil, refuse(codeInvalid, "current_cert_serial is required.")
			}
			status, cert, err := p.signFor(ctx, c, req.GetCsrPem())
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.RenewAgentCertificateResponse](wire.Marshal(&hivev1.RenewAgentCertificateResponse{EnrollmentId: c.EnrollmentID, Status: status, Certificate: cert}))
		})
}

// signFor signs for the authenticated node only.
func (p *provisioner) signFor(ctx context.Context, c domain.SigningClaim, csrPEM string) (hivev1.AgentEnrollmentStatus, *hivev1.IssuedAgentCertificate, error) {
	node := hiveauth.NodeFromContext(ctx)
	if node == "" || c.NodeID != node {
		log.Warn("audit", "actor", "node:"+node, "action", "enrollment.sign", "outcome", "denied", "enrollment_id", c.EnrollmentID,
			"claimed_node_id", c.NodeID, "timestamp", time.Now().UTC().Format(time.RFC3339Nano))
		return 0, nil, denied()
	}
	status, sg, err := p.signEnrollment(ctx, c, csrPEM)
	outcome := "error"
	if err == nil {
		outcome = string(status)
	}
	kv := []any{"actor", "node:" + node, "action", "enrollment.sign", "outcome", outcome, "enrollment_id", c.EnrollmentID, "agent_id", c.AgentID,
		"renewal", c.Renewal, "timestamp", time.Now().UTC().Format(time.RFC3339Nano)}
	if err != nil {
		log.Warn("audit", append(kv, "error", err)...)
		return 0, nil, err
	}
	if sg == nil {
		log.Warn("audit", kv...)
		return enrollmentStatuses[status], nil, nil
	}
	cert := sg.Certificate
	log.Info("audit", append(kv, "cert_serial", cert.Serial, "operation_id", sg.OperationID)...)
	// The caller's request has a certificate, whatever a later renewal does.
	return hivev1.AgentEnrollmentStatus_AGENT_ENROLLMENT_STATUS_ENROLLED, &hivev1.IssuedAgentCertificate{
		CertificatePem: cert.CertificatePEM, CaPem: cert.CAPEM, CertSerial: cert.Serial, CertSha256: cert.SHA256,
		NotBefore: timestamppb.New(cert.NotBefore), NotAfter: timestamppb.New(cert.NotAfter), IssuerOperationId: sg.OperationID,
	}, nil
}

// signEnrollment signs for a persistent agent or for a worker attempt,
// whichever the enrollment is of.
func (p *provisioner) signEnrollment(ctx context.Context, c domain.SigningClaim, csrPEM string) (domain.EnrollmentStatus, *domain.EnrollmentSigning, error) {
	w, err := p.store.GetWorkerEnrollment(ctx, c.EnrollmentID)
	if err == nil {
		return p.signWorker(ctx, w, c, csrPEM)
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return "", nil, err
	}
	e, sg, err := p.enrollment.sign(ctx, c, csrPEM)
	if err != nil {
		return "", nil, err
	}
	return e.Status, sg, nil
}

// enrollmentMode returns how agents on the node get their credential now.
func (p *provisioner) enrollmentMode(ctx context.Context, node ProvisioningNode) domain.EnrollmentMode {
	switch {
	case p.local:
		return domain.EnrollmentLocalKey
	case p.enrollment.checkNode(ctx, node.URL, node.ID) == nil:
		return domain.EnrollmentHostCSR
	}
	return domain.EnrollmentManual
}

func (p *provisioner) enroll(ctx context.Context, req *hivev1.EnrollAgentIdentityRequest) (*domain.AgentEnrollment, error) {
	d, call, err := p.execution(ctx, req.GetContext(), req.GetIdempotencyKey(), domain.OpEnrollAgent, req)
	if err != nil {
		return nil, err
	}
	agent, err := p.store.GetAgent(ctx, req.GetAgentId())
	if errors.Is(err, domain.ErrNotFound) || (err == nil && agent.TeamID != d.teamID) {
		return nil, denied()
	}
	if err != nil {
		return nil, err
	}
	// This spares the node a call that is refused, and covers repeated calls.
	// What decides for a new enrollment is the check with the write.
	if err := p.mayManageCredential(d, agent.ID); err != nil {
		return nil, err
	}
	// A caller that goes away must not lose the node's answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), provisioningTimeout)
	defer cancel()
	op, err := p.store.GetProvisioningOperation(ctx, call)
	if err == nil {
		e, err := p.enrollment.dispatch(ctx, op.ResourceID, true)
		if err == nil {
			auditDelegated(d, call, e.ID, true, "agent_id", agent.ID, "status", string(e.Status))
		}
		return e, err
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}

	if err := p.enrollment.resolveStale(ctx, ""); err != nil {
		return nil, err
	}
	e := &domain.AgentEnrollment{ID: NewID("enr"), AgentID: agent.ID, TeamID: d.teamID, Status: domain.EnrollmentPending}
	switch {
	case p.local:
		e.Mode = domain.EnrollmentLocalKey
		if p.enrollment.Local == nil {
			return nil, refuse(codeUnavailable, "Hive has no place for the agent's API key.")
		}
	case p.enrollment.hostCSR():
		e.Mode = domain.EnrollmentHostCSR
		w, err := p.store.GetAgentWakeSpec(ctx, agent.ID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		if w == nil || w.NodeID == "" || w.SecretsDrive == "" || w.SecretsDrive != req.GetSecretsDriveId() {
			return nil, refuse(codeInvalid, "The agent's wake spec must name a node, and secrets_drive_id as its secrets drive.")
		}
		if p.enrollment.Nodes.Reserved(agent.ID) {
			return nil, denied()
		}
		if err := p.enrollment.checkNode(ctx, w.NodeURL, w.NodeID); err != nil {
			return nil, refuse(codeUnavailable, "The agent's node can't enroll agents now.")
		}
		// The CA's name policy covers the common name too, so it is the full
		// DNS name. The agent is still known by its bare ID.
		dns := p.enrollment.Nodes.AgentDNSName(agent.ID)
		e.NodeID, e.NodeURL, e.DriveID, e.CommonName, e.DNSName = w.NodeID, w.NodeURL, w.SecretsDrive, dns, dns
	default:
		e.Mode, e.Status, e.Detail = domain.EnrollmentManual, domain.EnrollmentWaiting, "A person has to place the credential."
	}
	if e.Mode != domain.EnrollmentHostCSR && req.GetSecretsDriveId() != "" {
		return nil, refuse(codeInvalid, "secrets_drive_id must be empty: Hive doesn't enroll agents on nodes.")
	}
	var replayed bool
	err = p.credentialWrite(ctx, d, agent.ID, func(w domain.GuardedWriter) (err error) {
		e, replayed, err = w.BeginAgentEnrollment(ctx, call, e)
		return err
	})
	if err != nil {
		return nil, err
	}
	auditDelegated(d, call, e.ID, replayed, "agent_id", agent.ID, "mode", string(e.Mode), "node_id", e.NodeID)
	return p.enrollment.dispatch(ctx, e.ID, replayed)
}

// mayManageCredential also keeps a team's managers off agents with protected
// rights, as for API keys.
func (p *provisioner) mayManageCredential(d *delegation, agentID string) error {
	if err := p.may(d, "agent:manage"); err != nil {
		return err
	}
	if !p.authz.isDelegated(d.ctx) {
		return nil
	}
	guard, err := p.authz.CurrentGuard(d.ctx)
	if err != nil {
		return err
	}
	return refusePrivilegedAgent(guard, agentID)
}

func refusePrivilegedAgent(guard *policy.Guard, agentID string) error {
	if guard.IsPrivilegedPrincipal(agentID) {
		return denied()
	}
	return nil
}

// credentialWrite runs a write to the agent's credential. Unless the person
// holds policy:admin it runs in a guarded write, so the agent can't get
// protected rights between the check and the write. ctx bounds the write, d
// says who asks. write must use only w.
func (p *provisioner) credentialWrite(ctx context.Context, d *delegation, agentID string, write func(w domain.GuardedWriter) error) error {
	if !p.authz.isDelegated(d.ctx) {
		return write(p.store)
	}
	return p.authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
		if err := refusePrivilegedAgent(guard, agentID); err != nil {
			return err
		}
		return write(tx)
	})
}

func (p *provisioner) enrollmentStatus(ctx context.Context, req *hivev1.GetAgentEnrollmentRequest) (*domain.AgentEnrollment, error) {
	d, err := p.executionContext(ctx, req.GetContext())
	if err != nil {
		return nil, err
	}
	if _, err := p.teamEnrollment(ctx, d, req.GetEnrollmentId()); err != nil {
		return nil, err
	}
	if err := p.may(d, "agent:manage"); err != nil {
		return nil, err
	}
	if err := p.enrollment.resolveStale(ctx, req.GetEnrollmentId()); err != nil {
		return nil, err
	}
	// Time alone may have ended a revocation.
	return p.store.SettleRevocation(ctx, req.GetEnrollmentId(), p.enrollment.Now().Add(-enrollmentSkew), p.enrollment.SessionGrace)
}

// teamEnrollment returns the enrollment when it is of the delegation's team.
func (p *provisioner) teamEnrollment(ctx context.Context, d *delegation, id string) (*domain.AgentEnrollment, error) {
	e, err := p.store.GetAgentEnrollment(ctx, id)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && e.TeamID != d.teamID) {
		return nil, denied()
	}
	return e, err
}

func (p *provisioner) revokeEnrollment(ctx context.Context, req *hivev1.RevokeAgentEnrollmentRequest) (*domain.AgentEnrollment, error) {
	d, call, err := p.execution(ctx, req.GetContext(), req.GetIdempotencyKey(), domain.OpRevokeEnrollment, req)
	if err != nil {
		return nil, err
	}
	e, err := p.teamEnrollment(ctx, d, req.GetEnrollmentId())
	if err != nil {
		return nil, err
	}
	if err := p.may(d, "agent:manage"); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), provisioningTimeout)
	defer cancel()
	err = p.credentialWrite(ctx, d, e.AgentID, func(w domain.GuardedWriter) (err error) {
		e, err = w.RevokeEnrollment(ctx, call, e.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	auditDelegated(d, call, e.ID, false, "agent_id", e.AgentID, "cert_serial", e.CertSerial)
	return p.enrollment.advance(ctx, e.ID)
}

// executionContext accepts a delegated call that changes nothing.
func (d *delegator) executionContext(ctx context.Context, c *commonv1.DelegatedExecutionContext) (*delegation, error) {
	if err := checkExecutionContext(c); err != nil {
		return nil, err
	}
	return d.accept(ctx, c.GetActorIssuer(), c.GetActorSubject(), c.GetTeamId(), "")
}
