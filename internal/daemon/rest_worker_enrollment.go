// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

// CapWorkerEnroll lets a service enroll worker attempts.
const CapWorkerEnroll = "agent:worker-enroll"

var workerEnrollmentStatuses = map[domain.WorkerEnrollmentStatus]hivev1.WorkerAttemptEnrollmentStatus{
	domain.WorkerPending:  hivev1.WorkerAttemptEnrollmentStatus_WORKER_ATTEMPT_ENROLLMENT_STATUS_PENDING,
	domain.WorkerEnrolled: hivev1.WorkerAttemptEnrollmentStatus_WORKER_ATTEMPT_ENROLLMENT_STATUS_ENROLLED,
	domain.WorkerUnknown:  hivev1.WorkerAttemptEnrollmentStatus_WORKER_ATTEMPT_ENROLLMENT_STATUS_UNKNOWN_OUTCOME,
	domain.WorkerFailed:   hivev1.WorkerAttemptEnrollmentStatus_WORKER_ATTEMPT_ENROLLMENT_STATUS_FAILED,
	domain.WorkerRetiring: hivev1.WorkerAttemptEnrollmentStatus_WORKER_ATTEMPT_ENROLLMENT_STATUS_RETIREMENT_PENDING,
	domain.WorkerRetired:  hivev1.WorkerAttemptEnrollmentStatus_WORKER_ATTEMPT_ENROLLMENT_STATUS_RETIRED,
}

// workerEnrollmentMessage has only what is public: never a token, key or
// certificate.
func workerEnrollmentMessage(e *domain.WorkerEnrollment) *hivev1.WorkerAttemptEnrollment {
	out := &hivev1.WorkerAttemptEnrollment{
		EnrollmentId: e.ID, Status: workerEnrollmentStatuses[e.Status], AgentId: e.AgentID, AttemptId: e.AttemptID, LeaseGeneration: e.LeaseGeneration,
		NodeId: e.NodeID, DriveId: e.DriveID, CommonName: e.CommonName, DnsName: e.DNSName, CertSha256: e.CertSHA256, CertSerial: e.CertSerial,
		Revision: e.Revision, Detail: e.Detail,
	}
	if !e.CertNotAfter.IsZero() {
		out.CertNotAfter = timestamppb.New(e.CertNotAfter)
	}
	return out
}

func registerWorkerEnrollmentRoutes(api huma.API, p *provisioner) {
	const refusals = " Refused calls answer a workfort.common.v1.ProvisioningError."
	const callers = " The caller acts for itself and needs agent:worker-enroll for the agent's team from a policy rule that names it." + refusals
	op := func(id, method, path, summary, description string) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: path, Summary: summary, Description: description,
			DefaultStatus: http.StatusOK, Tags: []string{"Enrollment"}, SkipValidateBody: true,
		}
	}
	const enrollment = "/v1/worker-enrollments/{id}/"
	const eligibility = "/v1/agents/{id}/worker-pool-eligibility"

	huma.Register(api, op("begin-worker-attempt-enrollment", http.MethodPost, "/v1/worker-enrollments", "Enroll one worker attempt",
		"Gives the attempt a key of its own on its node and one short-lived certificate, which ends with the attempt's lease at the latest and is never renewed. Idempotent; the answer is often still PENDING."+callers),
		func(ctx context.Context, in *provisioningInput[hivev1.BeginWorkerAttemptEnrollmentRequest, *hivev1.BeginWorkerAttemptEnrollmentRequest]) (*provisioningOutput[hivev1.BeginWorkerAttemptEnrollmentResponse, *hivev1.BeginWorkerAttemptEnrollmentResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			e, err := p.beginWorker(ctx, req)
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.BeginWorkerAttemptEnrollmentResponse](wire.Marshal(&hivev1.BeginWorkerAttemptEnrollmentResponse{Enrollment: workerEnrollmentMessage(e)}))
		})
	huma.Register(api, op("get-worker-attempt-enrollment", http.MethodPost, enrollment+"status", "Read a worker attempt's enrollment",
		"Only for the caller that began it. Needs neither an active lease nor an eligible agent."+callers),
		func(ctx context.Context, in *provisioningIDInput[hivev1.GetWorkerAttemptEnrollmentRequest, *hivev1.GetWorkerAttemptEnrollmentRequest]) (*provisioningOutput[hivev1.GetWorkerAttemptEnrollmentResponse, *hivev1.GetWorkerAttemptEnrollmentResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetEnrollmentId() != in.ID {
				return nil, refuse(codeInvalid, "enrollment_id must be the enrollment of the path.")
			}
			_, e, err := p.callersWorker(ctx, in.ID)
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.GetWorkerAttemptEnrollmentResponse](wire.Marshal(&hivev1.GetWorkerAttemptEnrollmentResponse{Enrollment: workerEnrollmentMessage(e)}))
		})
	huma.Register(api, op("retire-worker-attempt-enrollment", http.MethodPost, enrollment+"retire", "End a worker attempt's enrollment",
		"Idempotent. Nothing is signed or handed out from then on. The CA revokes this one certificate and the node removes the credential in the background: keep the drive until the status is RETIRED."+callers),
		func(ctx context.Context, in *provisioningIDInput[hivev1.RetireWorkerAttemptEnrollmentRequest, *hivev1.RetireWorkerAttemptEnrollmentRequest]) (*provisioningOutput[hivev1.RetireWorkerAttemptEnrollmentResponse, *hivev1.RetireWorkerAttemptEnrollmentResponse], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetEnrollmentId() != in.ID {
				return nil, refuse(codeInvalid, "enrollment_id must be the enrollment of the path.")
			}
			e, err := p.retireWorker(ctx, req)
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.RetireWorkerAttemptEnrollmentResponse](wire.Marshal(&hivev1.RetireWorkerAttemptEnrollmentResponse{Enrollment: workerEnrollmentMessage(e)}))
		})
	huma.Register(api, op("get-worker-pool-eligibility", http.MethodGet, eligibility, "Read whether an agent is in the worker pool",
		"Requires agent:read for the agent's team."+refusals),
		func(ctx context.Context, in *struct {
			ID string `path:"id" doc:"Agent ID"`
		}) (*provisioningOutput[hivev1.WorkerPoolEligibility, *hivev1.WorkerPoolEligibility], error) {
			agent, err := p.store.GetAgent(ctx, in.ID)
			if errors.Is(err, domain.ErrNotFound) {
				return nil, denied()
			}
			if err != nil {
				return nil, provisioningErr(err)
			}
			if err := p.authz.AuthorizeREST(ctx, "agent:read", agent.TeamID); err != nil {
				return nil, provisioningErr(err)
			}
			eligible, err := p.store.WorkerPoolEligible(ctx, agent.ID)
			if err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.WorkerPoolEligibility](wire.Marshal(&hivev1.WorkerPoolEligibility{AgentId: agent.ID, WorkerPoolEligible: eligible}))
		})
	huma.Register(api, op("set-worker-pool-eligibility", http.MethodPut, eligibility, "Put an agent in the worker pool, or take it out",
		"Requires policy:manage or policy:admin. An agent with a wake spec or super-admin rights can't be in the pool. Taking an agent out stops new certificates; existing ones stay until they are retired or expire."+refusals),
		func(ctx context.Context, in *provisioningIDInput[hivev1.SetWorkerPoolEligibilityRequest, *hivev1.SetWorkerPoolEligibilityRequest]) (*provisioningOutput[hivev1.WorkerPoolEligibility, *hivev1.WorkerPoolEligibility], error) {
			req, err := in.Body.read()
			if err != nil {
				return nil, err
			}
			if req.GetAgentId() != in.ID {
				return nil, refuse(codeInvalid, "agent_id must be the agent of the path.")
			}
			if err := p.setWorkerPoolEligible(ctx, in.ID, req.GetWorkerPoolEligible()); err != nil {
				return nil, provisioningErr(err)
			}
			return answer[hivev1.WorkerPoolEligibility](wire.Marshal(&hivev1.WorkerPoolEligibility{AgentId: in.ID, WorkerPoolEligible: req.GetWorkerPoolEligible()}))
		})
}

func (p *provisioner) setWorkerPoolEligible(ctx context.Context, agentID string, eligible bool) error {
	if err := p.authz.AuthorizeRESTAny(ctx, "", "policy:manage", "policy:admin"); err != nil {
		return err
	}
	err := p.authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) error {
		if eligible {
			if guard.IsPrivilegedPrincipal(agentID) {
				return refuse(codeDenied, "An agent with super-admin rights can't be in the worker pool.")
			}
		}
		err := tx.SetWorkerPoolEligible(ctx, agentID, eligible)
		if errors.Is(err, domain.ErrDelegationDenied) {
			return refuse(codeDenied, "An agent with a wake spec can't be in the worker pool.")
		}
		return err
	})
	if errors.Is(err, domain.ErrNotFound) {
		err = denied()
	}
	id, _ := hiveauth.IdentityFromContext(ctx)
	auditWorker(provisioningCaller(id), "agent.worker_pool", err, "agent_id", agentID, "worker_pool_eligible", eligible)
	return err
}

func auditWorker(actor, action string, err error, kv ...any) {
	kv = append([]any{"actor", actor, "action", action, "timestamp", time.Now().UTC().Format(time.RFC3339Nano)}, kv...)
	if err != nil {
		log.Warn("audit", append(kv, "outcome", "refused", "error", err)...)
		return
	}
	log.Info("audit", append(kv, "outcome", "ok")...)
}

// workerCall is the record of a call of the authenticated caller. It names no
// team: a replay must find it also when the agent is gone.
func workerCall(ctx context.Context, operation, key string, req proto.Message) (domain.ProvisioningCall, error) {
	var call domain.ProvisioningCall
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return call, denied()
	}
	hash, err := requestHash(req)
	if err != nil {
		return call, err
	}
	call.Caller, call.Operation, call.IdempotencyKey = provisioningCaller(id), operation, key
	call.OperationID, call.RequestHash = NewID("op"), hash
	return call, nil
}

// checkWorkerFields refuses a request with an empty or oversized field.
func checkWorkerFields(key string, fields map[string]string) error {
	if len([]rune(key)) > domain.MaxIdempotencyKey {
		return refuse(codeInvalid, "idempotency_key is longer than %d characters.", domain.MaxIdempotencyKey)
	}
	fields["idempotency_key"] = key
	for name, v := range fields {
		if v == "" {
			return refuse(codeInvalid, "%s is required.", name)
		}
		if len(v) > maxContextField {
			return refuse(codeInvalid, "%s is too long.", name)
		}
	}
	return nil
}

// callersWorker returns the enrollment if the caller began it and still has the
// right for the team recorded with it.
func (p *provisioner) callersWorker(ctx context.Context, id string) (caller string, e *domain.WorkerEnrollment, err error) {
	who, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return "", nil, denied()
	}
	caller = provisioningCaller(who)
	e, err = p.store.GetWorkerEnrollment(ctx, id)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && e.Caller != caller) {
		return caller, nil, denied()
	}
	if err != nil {
		return caller, nil, err
	}
	return caller, e, p.authz.AuthorizeExplicit(ctx, CapWorkerEnroll, e.TeamID)
}

func (p *provisioner) beginWorker(ctx context.Context, req *hivev1.BeginWorkerAttemptEnrollmentRequest) (_ *domain.WorkerEnrollment, err error) {
	if err := checkWorkerFields(req.GetIdempotencyKey(), map[string]string{
		"agent_id": req.GetAgentId(), "attempt_id": req.GetAttemptId(), "node_id": req.GetNodeId(), "secrets_drive_id": req.GetSecretsDriveId(),
	}); err != nil {
		return nil, err
	}
	if req.GetLeaseGeneration() == 0 {
		return nil, refuse(codeInvalid, "lease_generation must be at least 1.")
	}
	call, err := workerCall(ctx, domain.OpEnrollWorker, req.GetIdempotencyKey(), req)
	if err != nil {
		return nil, err
	}
	defer func() {
		auditWorker(call.Caller, "worker_enrollment.begin", err, "agent_id", req.GetAgentId(), "attempt_id", req.GetAttemptId(),
			"lease_generation", req.GetLeaseGeneration(), "node_id", req.GetNodeId())
	}()
	op, err := p.store.GetProvisioningOperation(ctx, call)
	if err == nil {
		_, e, err := p.callersWorker(ctx, op.ResourceID)
		return e, err
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}

	agent, err := p.store.GetAgent(ctx, req.GetAgentId())
	if errors.Is(err, domain.ErrNotFound) {
		return nil, denied()
	}
	if err != nil {
		return nil, err
	}
	who, err := p.authz.explicitCaller(ctx, CapWorkerEnroll)
	if err != nil {
		return nil, err
	}
	// This spares Flow and the node a call that is refused. What decides is the
	// check with the write.
	if err := p.authz.AuthorizeExplicit(ctx, CapWorkerEnroll, agent.TeamID); err != nil {
		return nil, err
	}
	s := p.enrollment
	if !s.hostCSR() {
		return nil, refuse(codeUnavailable, "Hive isn't set up to enroll worker attempts.")
	}
	if s.Nodes.Reserved(agent.ID) {
		return nil, denied()
	}
	dns := s.Nodes.AgentDNSName(agent.ID)
	e := &domain.WorkerEnrollment{
		WorkerAttempt: domain.WorkerAttempt{
			AttemptID: req.GetAttemptId(), AgentID: agent.ID, LeaseGeneration: req.GetLeaseGeneration(), NodeID: req.GetNodeId(), DriveID: req.GetSecretsDriveId(),
		},
		ID: NewID("wen"), Caller: call.Caller, TeamID: agent.TeamID, CommonName: dns, DNSName: dns,
	}
	leaseEnd, err := s.workerLease(ctx, e.WorkerAttempt)
	if err != nil {
		return nil, err
	}
	if _, err := s.workerNotAfter(leaseEnd); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(p.limits.Nodes, func(n ProvisioningNode) bool { return n.ID == e.NodeID })
	if i < 0 {
		log.Warn("a worker can't be enrolled: --provisioning-nodes has no <url>=<node id> for its node", "node_id", e.NodeID)
		return nil, refuse(codeUnavailable, "The node can't enroll workers now.")
	}
	e.NodeURL = p.limits.Nodes[i].URL
	if err := s.checkNode(ctx, e.NodeURL, e.NodeID); err != nil {
		return nil, refuse(codeUnavailable, "The node can't enroll workers now.")
	}

	// A caller that goes away must not lose the node's answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), provisioningTimeout)
	defer cancel()
	var replayed bool
	err = p.authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) (err error) {
		if err := explicitGrant(ctx, tx, guard.Policy(), who, CapWorkerEnroll, e.TeamID); err != nil {
			return err
		}
		if err := refusePrivilegedAgent(guard, e.AgentID); err != nil {
			return err
		}
		e, replayed, err = tx.BeginWorkerEnrollment(ctx, call, e)
		return err
	})
	var open *domain.OperationInProgressError
	if errors.As(err, &open) {
		if other, gerr := p.store.GetWorkerEnrollment(ctx, open.ID); gerr == nil && other.Status == domain.WorkerUnknown {
			return nil, refuseOperation(codeUnknown, open.ID, "The attempt has an enrollment whose outcome is unknown.")
		}
		return nil, refuseOperation(codeInProgress, open.ID, "The attempt has another open enrollment.")
	}
	if err != nil {
		return nil, err
	}
	if !replayed {
		// It is admitted, so whatever fails now is not an error of this call:
		// Hive tries again by itself.
		if err := s.dispatchWorker(ctx, e.ID, false); err != nil {
			log.Warn("have a node enroll a worker", "enrollment_id", e.ID, "err", err)
		}
		if now, err := p.store.GetWorkerEnrollment(ctx, e.ID); err == nil {
			e = now
		}
	}
	return e, nil
}

func (p *provisioner) retireWorker(ctx context.Context, req *hivev1.RetireWorkerAttemptEnrollmentRequest) (*domain.WorkerEnrollment, error) {
	if err := checkWorkerFields(req.GetIdempotencyKey(), map[string]string{"attempt_id": req.GetAttemptId()}); err != nil {
		return nil, err
	}
	call, err := workerCall(ctx, domain.OpRetireWorker, req.GetIdempotencyKey(), req)
	if err != nil {
		return nil, err
	}
	caller, e, err := p.callersWorker(ctx, req.GetEnrollmentId())
	if err == nil && e.AttemptID != req.GetAttemptId() {
		err = denied()
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), provisioningTimeout)
		defer cancel()
		e, err = p.store.RetireWorkerEnrollment(ctx, call, e.ID)
	}
	auditWorker(caller, "worker_enrollment.retire", err, "enrollment_id", req.GetEnrollmentId(), "attempt_id", req.GetAttemptId())
	if err != nil {
		return nil, err
	}
	p.enrollment.wakeWorkers()
	return e, nil
}

// signWorker answers a node's request for the certificate of a worker attempt.
// The signing is nil unless the certificate may be handed out now; the status
// then says why there is none.
func (p *provisioner) signWorker(ctx context.Context, e *domain.WorkerEnrollment, c domain.SigningClaim, csrPEM string) (domain.EnrollmentStatus, *domain.EnrollmentSigning, error) {
	s := p.enrollment
	// There is no renewal: longer work needs a new attempt.
	if c.Renewal || e.NodeID != c.NodeID || e.AgentID != c.AgentID || e.DriveID != c.DriveID || s.Issuer == nil || s.Nodes.Reserved(e.AgentID) {
		return "", nil, denied()
	}
	switch e.Status {
	case domain.WorkerPending, domain.WorkerEnrolled, domain.WorkerUnknown:
	default:
		return "", nil, denied()
	}
	csr, err := parseCSR(csrPEM, c.CSRFingerprint, certNames{e.CommonName, e.DNSName})
	if err != nil {
		return "", nil, err
	}
	// A node that goes away must not leave the outcome unknown.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerSigningTimeout)
	defer cancel()
	leaseEnd, err := s.workerLease(ctx, e.WorkerAttempt)
	if err != nil {
		return "", nil, err
	}
	notAfter, err := s.workerNotAfter(leaseEnd)
	if err != nil && e.Status == domain.WorkerPending {
		return "", nil, err
	}
	claim := domain.WorkerSigningClaim{
		OperationID: NewID("ca"), EnrollmentID: e.ID, NodeID: c.NodeID, AgentID: c.AgentID, DriveID: c.DriveID, CSRFingerprint: c.CSRFingerprint,
		TokenHash: c.TokenHash, MaxNotAfter: notAfter, Now: s.Now(), Lease: signingLease,
	}
	var sg *domain.EnrollmentSigning
	var dispatch bool
	err = p.authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) (err error) {
		if err := refusePrivilegedAgent(guard, e.AgentID); err != nil {
			return err
		}
		e, sg, dispatch, err = tx.BeginWorkerSigning(ctx, claim)
		return err
	})
	if err != nil {
		return "", nil, err
	}
	switch {
	case dispatch:
		if e, err = p.askForWorker(ctx, e, sg, csr, csrPEM); err != nil {
			// The CA was asked, so this is never "unavailable".
			log.Error("ALERT the outcome of a worker signing could not be recorded", "enrollment_id", sg.EnrollmentID, "operation_id", sg.OperationID, "err", err)
			return domain.EnrollmentUnknown, nil, nil
		}
	case sg.State == domain.SigningDispatched && sg.LeaseUntil.After(claim.Now):
		return "", nil, &domain.OperationInProgressError{ID: sg.OperationID}
	case sg.State == domain.SigningDispatched:
		if e, err = s.settleStaleWorker(ctx, e, sg); err != nil {
			log.Warn("settle a worker signing", "enrollment_id", sg.EnrollmentID, "err", err)
			return domain.EnrollmentUnknown, nil, nil
		}
	}
	switch e.Status {
	case domain.WorkerEnrolled:
		if sg, err = s.store.GetWorkerSigning(ctx, e.ID); err != nil {
			log.Warn("read a worker signing", "enrollment_id", e.ID, "err", err)
			return domain.EnrollmentUnknown, nil, nil // the same request gets it later
		}
		return domain.EnrollmentEnrolled, sg, nil
	case domain.WorkerUnknown:
		return domain.EnrollmentUnknown, nil, nil
	}
	s.wakeWorkers()
	return "", nil, denied() // refused by the CA, retired meanwhile or withheld
}

// askForWorker has the CA sign and checks again before anything is handed out:
// the lease with Flow, and the agent and the enrollment with the write.
func (p *provisioner) askForWorker(ctx context.Context, e *domain.WorkerEnrollment, sg *domain.EnrollmentSigning, csr *x509.CertificateRequest, csrPEM string) (*domain.WorkerEnrollment, error) {
	s := p.enrollment
	r := s.askWorkerCA(ctx, e, sg, csr, csrPEM)
	if r.State == domain.SigningIssued && r.Withhold == "" {
		if _, err := s.workerLease(ctx, e.WorkerAttempt); errors.Is(err, domain.ErrWorkerLeaseRefused) {
			r.Withhold = withheldLeaseEnded
		} else if err != nil {
			r.Withhold = withheldLeaseUnreadable
		}
	}
	// What the CA did has to be recorded even when the time is up.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if r.State == domain.SigningIssued && r.Withhold == "" {
		var out *domain.WorkerEnrollment
		err := p.authz.guardedWrite(ctx, func(tx domain.GuardedTx, guard *policy.Guard) (err error) {
			checked := r
			if guard.IsPrivilegedPrincipal(e.AgentID) {
				checked.Withhold = withheldAgent
			}
			out, err = tx.FinishWorkerSigning(ctx, sg.OperationID, checked)
			return err
		})
		if err == nil {
			return out, nil
		}
		log.Warn("record a worker certificate", "enrollment_id", e.ID, "err", err)
		r.Withhold = withheldUnchecked
		var again context.CancelFunc
		ctx, again = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer again()
	}
	out, err := s.store.FinishWorkerSigning(ctx, sg.OperationID, r)
	if err != nil && r.Certificate != nil {
		log.Error("ALERT a worker certificate was issued but not recorded; revoke it", "enrollment_id", e.ID, "cert_serial", r.Certificate.Serial, "not_after", r.Certificate.NotAfter)
	}
	return out, err
}
