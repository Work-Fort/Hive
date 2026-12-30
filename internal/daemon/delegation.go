// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// CapProvisioningDelegate lets a service provision for a person.
const CapProvisioningDelegate = "provisioning:delegate"

// maxContextField is the longest value of a delegation context.
const maxContextField = 512

const (
	codeConflict    = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_IDEMPOTENCY_CONFLICT
	codeNameTaken   = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_RESOURCE_NAME_TAKEN
	codeInProgress  = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_OPERATION_IN_PROGRESS
	codeUnknown     = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_OUTCOME_UNKNOWN
	codeInvalid     = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_INVALID_CONTEXT
	codeDenied      = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_DELEGATION_DENIED
	codeChanged     = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_RESOURCE_CHANGED
	codeInUse       = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_RESOURCE_IN_USE
	codeAudience    = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_AUDIENCE_UNSUPPORTED
	codeUnavailable = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_UNAVAILABLE
	codeLimit       = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_LIMIT_EXCEEDED
)

var provisioningStatus = map[commonv1.ProvisioningErrorCode]int{
	codeInvalid: http.StatusBadRequest, codeDenied: http.StatusForbidden, codeUnavailable: http.StatusServiceUnavailable,
	codeAudience: http.StatusUnprocessableEntity, codeLimit: http.StatusUnprocessableEntity,
}

// provisioningError is a refused provisioning call. Huma writes it as a
// workfort.common.v1.ProvisioningError.
type provisioningError struct {
	msg *commonv1.ProvisioningError
	// status replaces the HTTP status of the code unless it is 0.
	status int
}

func (e *provisioningError) Error() string { return e.msg.GetMessage() }

// GetStatus is 409 unless provisioningStatus says otherwise.
func (e *provisioningError) GetStatus() int {
	if e.status != 0 {
		return e.status
	}
	if s, ok := provisioningStatus[e.msg.GetCode()]; ok {
		return s
	}
	return http.StatusConflict
}

func (e *provisioningError) ContentType(string) string { return "application/json" }

func (e *provisioningError) MarshalJSON() ([]byte, error) { return wire.Marshal(e.msg) }

func refuse(code commonv1.ProvisioningErrorCode, format string, args ...any) *provisioningError {
	return &provisioningError{msg: &commonv1.ProvisioningError{Code: code, Message: fmt.Sprintf(format, args...)}}
}

func refuseOperation(code commonv1.ProvisioningErrorCode, opID, message string) *provisioningError {
	return &provisioningError{msg: &commonv1.ProvisioningError{Code: code, Message: message, OperationId: opID}}
}

func denied() *provisioningError { return refuse(codeDenied, "The call is not allowed.") }

// provisioningErr maps err to the answer of a provisioning route. Messages
// don't say why a call is denied or who has a name.
func provisioningErr(err error) error {
	var pe *provisioningError
	var running *domain.OperationInProgressError
	var status huma.StatusError
	switch {
	case errors.As(err, &pe):
		return pe
	case errors.As(err, &running):
		return refuseOperation(codeInProgress, running.ID, "Another operation on this resource is still running.")
	case errors.Is(err, domain.ErrPermissionDenied), errors.Is(err, domain.ErrDelegationDenied), errors.Is(err, domain.ErrWorkerLeaseRefused):
		return denied()
	case errors.Is(err, domain.ErrIdempotencyConflict):
		return refuse(codeConflict, "The idempotency key was used for another request.")
	case errors.Is(err, domain.ErrAlreadyExists):
		return refuse(codeNameTaken, "The name is taken.")
	case errors.Is(err, domain.ErrResourceChanged):
		return refuse(codeChanged, "Another key created the resource, or it changed since.")
	case errors.Is(err, domain.ErrResourceInUse), errors.Is(err, domain.ErrHasDependencies):
		return refuse(codeInUse, "The resource is or was used.")
	case errors.Is(err, domain.ErrNotFound):
		return refuse(codeInvalid, "The request names something that doesn't exist.")
	case errors.Is(err, domain.ErrInvalidTeam), errors.Is(err, domain.ErrInvalidProject), errors.Is(err, domain.ErrInvalidRole),
		errors.Is(err, domain.ErrInvalidWakeSpec), errors.Is(err, domain.ErrCycleDetected), errors.Is(err, domain.ErrDepthExceeded):
		return refuse(codeInvalid, "%v", err)
	case errors.As(err, &status):
		switch code := status.GetStatus(); {
		case code == http.StatusForbidden:
			return denied()
		case code == http.StatusBadRequest || code == http.StatusUnprocessableEntity:
			return refuse(codeInvalid, "%v", status)
		}
	}
	log.Error("provisioning failed", "err", err)
	return refuse(codeUnavailable, "Hive can't do this now.")
}

// provisioningBody is a request body of a provisioning route. A body that
// can't be read is refused by the handler, with a ProvisioningError.
type provisioningBody[M any, PM interface {
	*M
	proto.Message
}] struct {
	protoBody[M, PM]
	raw     []byte
	invalid bool
}

func (b *provisioningBody[M, PM]) UnmarshalJSON(data []byte) error {
	b.raw = append([]byte(nil), data...)
	b.invalid = b.protoBody.UnmarshalJSON(data) != nil
	return nil
}

func (b *provisioningBody[M, PM]) read() (PM, error) {
	if b.invalid {
		return nil, refuse(codeInvalid, "The request body can't be read.")
	}
	return b.Message(), nil
}

// provisioningAnswer is an answer in its wire form, possibly a stored one.
type provisioningAnswer[M any, PM interface {
	*M
	proto.Message
}] struct{ raw json.RawMessage }

func (a provisioningAnswer[M, PM]) MarshalJSON() ([]byte, error) { return a.raw, nil }

// Schema describes the message as snake_case ProtoJSON.
func (provisioningAnswer[M, PM]) Schema(huma.Registry) *huma.Schema { return protoSchema(PM(new(M))) }

// delegator checks the contexts of delegated calls (workfort.common.v1
// delegation.proto).
type delegator struct {
	store  domain.Store
	authz  *AuthzService
	issuer string
}

// delegation is an accepted call: who really calls, and the person it is for.
type delegation struct {
	caller string
	issuer string
	person domain.OIDCPrincipal
	teamID string
	// setupGrant is set when the caller has no provisioning:delegate for the team.
	// The call is then only allowed once useSetupGrant succeeds.
	setupGrant *domain.SetupGrantKey
	// ctx authenticates as the person, so that the ordinary checks answer for
	// their rights now and never for the caller's.
	ctx context.Context
}

// provisioningCaller names the authenticated caller for replay keys and the
// audit log.
func provisioningCaller(id hiveauth.Identity) string {
	if id.IsHuman() {
		return "user:" + id.Subject
	}
	return "agent:" + id.CanonicalName()
}

// accept makes the checks that all delegated calls share. It doesn't say
// which one failed. setupOperation is the setup operation of the route, or ""
// when setup grants never allow it; with one, the caller must call useSetupGrant
// after checking the person's rights.
func (d *delegator) accept(ctx context.Context, issuer, subject, teamID, setupOperation string) (*delegation, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok {
		return nil, denied()
	}
	setupGrant, err := d.authorizeCaller(ctx, id, teamID, setupOperation)
	if err != nil {
		return nil, provisioningErr(err)
	}
	if d.issuer == "" || issuer != d.issuer {
		return nil, denied()
	}
	if _, err := d.store.GetTeam(ctx, teamID); errors.Is(err, domain.ErrNotFound) {
		return nil, denied()
	} else if err != nil {
		return nil, provisioningErr(err)
	}
	// Groups as of the person's last sign-in; somebody Hive never saw has no
	// rights.
	known, err := d.store.ListOIDCPrincipals(ctx)
	if err != nil {
		return nil, provisioningErr(err)
	}
	for _, p := range known {
		if p.Subject != subject {
			continue
		}
		out := &delegation{caller: provisioningCaller(id), issuer: issuer, person: p, teamID: teamID, setupGrant: setupGrant}
		out.ctx = hiveauth.ContextWithIdentity(ctx, hiveauth.Identity{
			Subject: p.Subject, Username: p.Username, Name: p.DisplayName, Groups: p.Groups, AuthMethod: "oidc",
		})
		return out, nil
	}
	return nil, denied()
}

// may checks that the person holds every capability on the team now. Somebody
// who isn't a member of the team needs them for all teams: a grant for one
// team doesn't outlast leaving it.
func (d *delegator) may(p *delegation, capabilities ...string) error {
	member, err := d.authz.isTeamMember(p.ctx, p.teamID)
	if err != nil {
		return err
	}
	scope := p.teamID
	if !member {
		scope = ""
	}
	for _, c := range capabilities {
		if err := d.authz.AuthorizeREST(p.ctx, c, scope); err != nil {
			return err
		}
	}
	return nil
}

func checkIdempotencyKey(key string) error {
	switch {
	case key == "":
		return refuse(codeInvalid, "idempotency_key is required.")
	case utf8.RuneCountInString(key) > domain.MaxIdempotencyKey:
		return refuse(codeLimit, "idempotency_key is longer than %d characters.", domain.MaxIdempotencyKey)
	}
	return nil
}

func checkContextFields(fields map[string]string) error {
	for name, v := range fields {
		if v == "" {
			return refuse(codeInvalid, "context.%s is required.", name)
		}
		if len(v) > maxContextField {
			return refuse(codeLimit, "context.%s is too long.", name)
		}
	}
	return nil
}

func checkExecutionContext(c *commonv1.DelegatedExecutionContext) error {
	return checkContextFields(map[string]string{
		"actor_issuer": c.GetActorIssuer(), "actor_subject": c.GetActorSubject(), "team_id": c.GetTeamId(),
		"plan_id": c.GetPlanId(), "run_id": c.GetRunId(), "step_id": c.GetStepId(),
	})
}

// execution accepts one call that changes something, and returns its record
// for the replay lookup.
func (d *delegator) execution(ctx context.Context, c *commonv1.DelegatedExecutionContext, key, operation string, req proto.Message) (*delegation, domain.ProvisioningCall, error) {
	var call domain.ProvisioningCall
	if err := checkExecutionContext(c); err != nil {
		return nil, call, err
	}
	if err := checkIdempotencyKey(key); err != nil {
		return nil, call, err
	}
	p, err := d.accept(ctx, c.GetActorIssuer(), c.GetActorSubject(), c.GetTeamId(), setupOperations[operation])
	if err != nil {
		return nil, call, err
	}
	hash, err := requestHash(req)
	if err != nil {
		return nil, call, provisioningErr(err)
	}
	call = domain.ProvisioningCall{
		ProvisioningKey: domain.ProvisioningKey{
			Caller: p.caller, ActorIssuer: p.issuer, ActorSubject: p.person.Subject, TeamID: p.teamID,
			Operation: operation, IdempotencyKey: key,
		},
		OperationID: NewID("op"), RequestHash: hash,
		PlanID: c.GetPlanId(), RunID: c.GetRunId(), StepID: c.GetStepId(),
	}
	return p, call, nil
}

// requestHash is a digest of the request as Hive understands it: field order,
// number format and unknown fields make no difference.
func requestHash(req proto.Message) (string, error) {
	req = proto.Clone(req)
	req.ProtoReflect().SetUnknown(nil)
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return "", errors.New("hash provisioning request")
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// auditDelegated records what happened with both identities. The person is
// the creator, not the calling service.
func auditDelegated(p *delegation, call domain.ProvisioningCall, resourceID string, replayed bool, extra ...any) {
	log.Info("audit", append([]any{
		"actor", p.person.Username, "actor_sub", p.person.Subject, "actor_issuer", p.issuer, "caller", p.caller,
		"action", "provisioning." + call.Operation, "team_id", p.teamID, "resource_id", resourceID, "replayed", replayed,
		"plan_id", call.PlanID, "run_id", call.RunID, "step_id", call.StepID,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano),
	}, extra...)...)
}
