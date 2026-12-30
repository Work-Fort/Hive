// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	defaultSetupGrantPage = 100
	maxSetupGrantPage     = 500
	// maxSetupGrantTeams is the most team_ids of one bulk revocation.
	maxSetupGrantTeams = 1000

	codeRulesStale = commonv1.ProvisioningErrorCode_PROVISIONING_ERROR_CODE_POLICY_REVISION_STALE
)

type ListSetupGrantsInput struct {
	ServicePrincipal string `query:"service_principal" doc:"Only grants of this calling service"`
	Operation        string `query:"operation" doc:"Only grants for this operation"`
	TeamID           string `query:"team_id" doc:"Only grants on this team"`
	IncludeRevoked   bool   `query:"include_revoked" doc:"Also list revoked grants"`
	Limit            uint32 `query:"limit" doc:"Page size (default 100, at most 500)"`
	PageToken        string `query:"page_token" doc:"next_page_token of the previous page"`
}

type setupGrantReplyOutput[M any, PM interface {
	*M
	proto.Message
}] struct {
	Body protoReply[M, PM]
}

// setupGrantsAPI serves /v1/policy/setup-grants (workfort.common.v1
// delegation_opt_in.proto).
type setupGrantsAPI struct {
	store domain.Store
	authz *AuthzService
}

// admin returns the caller, who must be a policy administrator. policy:manage
// is not enough, and without a policy there is no administrator.
func (a *setupGrantsAPI) admin(ctx context.Context) (hiveauth.Identity, error) {
	id, ok := hiveauth.IdentityFromContext(ctx)
	if !ok || !a.authz.PolicyActive() {
		return id, forbiddenAdmin("setup grants")
	}
	return id, mapDomainErr(a.authz.AuthorizeREST(ctx, "policy:admin", ""))
}

func setupGrantActor(id hiveauth.Identity) domain.SetupGrantActor {
	kind := "agent"
	if id.IsHuman() {
		kind = "user"
	}
	return domain.SetupGrantActor{ID: id.Subject, Username: id.CanonicalName(), Kind: kind}
}

// setupGrantErr maps err to the answer of a setup grant route: 409 and 503 have
// a ProvisioningError as body, all others Hive's usual error.
func setupGrantErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrInvalidSetupGrant):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, domain.ErrSetupRulesStale):
		return refuse(codeRulesStale, "The rules changed. Load them again.")
	case errors.Is(err, domain.ErrIdempotencyConflict), errors.Is(err, domain.ErrSetupHistoryUnavailable):
		return provisioningErr(err)
	}
	return mapDomainErr(err)
}

// readSetupBody returns the request, which a policy administrator may only have
// refused with 400.
func readSetupBody[M any, PM interface {
	*M
	proto.Message
}](b *provisioningBody[M, PM]) (PM, error) {
	if b.invalid || len(b.raw) == 0 {
		return nil, huma.Error400BadRequest("the request body can't be read")
	}
	return b.Message(), nil
}

func checkSetupNames(principal string, operations []string) error {
	if err := domain.CheckSetupName("service_principal", principal); err != nil {
		return err
	}
	return domain.CheckSetupOperations(domain.SetupGrantOperations(), operations)
}

// setupChange is what enabling and disabling have in common.
func setupChange(id hiveauth.Identity, kind, key, principal string, operations []string, base *int64, req proto.Message) (domain.SetupGrantChange, error) {
	var c domain.SetupGrantChange
	if key == "" || utf8.RuneCountInString(key) > domain.MaxIdempotencyKey {
		return c, fmt.Errorf("%w: idempotency_key needs 1 to %d characters", domain.ErrInvalidSetupGrant, domain.MaxIdempotencyKey)
	}
	if err := checkSetupNames(principal, operations); err != nil {
		return c, err
	}
	hash, err := requestHash(req)
	if err != nil {
		return c, err
	}
	return domain.SetupGrantChange{
		Caller: provisioningCaller(id), IdempotencyKey: key, RequestHash: kind + ":" + hash,
		ServicePrincipal: principal, Operations: operations, BaseRevision: base, By: setupGrantActor(id),
	}, nil
}

func setupTime(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func setupActorRef(a domain.SetupGrantActor) *commonv1.ActorRef {
	if a == (domain.SetupGrantActor{}) {
		return nil
	}
	return &commonv1.ActorRef{Id: a.ID, Username: a.Username, Kind: a.Kind}
}

func setupRuleMessage(r domain.SetupGrantRule) *commonv1.SetupGrantRule {
	return &commonv1.SetupGrantRule{
		ServicePrincipal: r.ServicePrincipal, Operation: r.Operation,
		State: commonv1.SetupGrantRuleState(commonv1.SetupGrantRuleState_value["SETUP_GRANT_RULE_STATE_"+string(r.State)]),
		Cutoff: &commonv1.SetupGrantCutoff{
			DirectoryEpoch: r.Cutoff.Epoch, OptInAfterSeq: proto.Uint64(uint64(r.Cutoff.AfterSeq)), CutoffDigest: r.Cutoff.Digest, //nolint:gosec // never negative
		},
		SuspensionReason: commonv1.SetupGrantSuspensionReason(commonv1.SetupGrantSuspensionReason_value["SETUP_GRANT_SUSPENSION_REASON_"+string(r.Suspension)]),
		Revision:         r.Revision, UpdatedBy: setupActorRef(r.UpdatedBy), UpdatedAt: setupTime(r.UpdatedAt),
		ActiveGrantCount: uint32(r.ActiveGrants), //nolint:gosec // a count of teams
	}
}

func setupRuleMessages(rules []domain.SetupGrantRule) []*commonv1.SetupGrantRule {
	out := make([]*commonv1.SetupGrantRule, len(rules))
	for i, r := range rules {
		out[i] = setupRuleMessage(r)
	}
	return out
}

func setupGrantMessage(g domain.SetupGrant) *commonv1.SetupGrant {
	state := commonv1.SetupGrantState_SETUP_GRANT_STATE_ACTIVE
	if g.Revoked {
		state = commonv1.SetupGrantState_SETUP_GRANT_STATE_REVOKED
	}
	return &commonv1.SetupGrant{
		ServicePrincipal: g.ServicePrincipal, Operation: g.Operation, TeamId: g.TeamID, State: state, RuleRevision: g.RuleRevision,
		IssuedAt: setupTime(g.IssuedAt), RevokedAt: setupTime(g.RevokedAt), RevokedBy: setupActorRef(g.RevokedBy),
	}
}

func setupPageToken(k domain.SetupGrantKey) string {
	raw, _ := json.Marshal([]string{k.ServicePrincipal, k.Operation, k.TeamID}) // strings always encode
	return base64.RawURLEncoding.EncodeToString(raw)
}

func parseSetupPageToken(token string) (k domain.SetupGrantKey, err error) {
	if token == "" {
		return k, nil
	}
	var parts []string
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || json.Unmarshal(raw, &parts) != nil || len(parts) != 3 {
		return k, fmt.Errorf("%w: unknown page_token", domain.ErrInvalidSetupGrant)
	}
	return domain.SetupGrantKey{ServicePrincipal: parts[0], Operation: parts[1], TeamID: parts[2]}, nil
}

func auditSetupAdmin(id hiveauth.Identity, action, principal string, operations []string, note string, extra ...any) {
	log.Info("audit", append([]any{
		"actor", id.CanonicalName(), "actor_sub", id.Subject, "action", action, "service_principal", principal,
		"operations", strings.Join(operations, ","), "note", note, "timestamp", time.Now().UTC().Format(time.RFC3339Nano),
	}, extra...)...)
}

func (a *setupGrantsAPI) enable(ctx context.Context, in *provisioningInput[commonv1.EnableSetupGrantsRequest, *commonv1.EnableSetupGrantsRequest]) (*provisioningOutput[commonv1.EnableSetupGrantsResponse, *commonv1.EnableSetupGrantsResponse], error) {
	id, err := a.admin(ctx)
	if err != nil {
		return nil, err
	}
	req, err := readSetupBody(&in.Body)
	if err != nil {
		return nil, err
	}
	if req.BaseRevision == nil {
		return nil, huma.Error400BadRequest("base_revision is required")
	}
	c, err := setupChange(id, "enable", req.GetIdempotencyKey(), req.GetServicePrincipal(), req.GetOperations(), req.BaseRevision, req)
	if err != nil {
		return nil, setupGrantErr(err)
	}
	raw, replayed, err := a.store.EnableSetupGrants(ctx, c, func(rules []domain.SetupGrantRule, revision int64) ([]byte, error) {
		return wire.Marshal(&commonv1.EnableSetupGrantsResponse{Rules: setupRuleMessages(rules), Revision: revision})
	})
	if err != nil {
		return nil, setupGrantErr(err)
	}
	auditSetupAdmin(id, "policy.setup_grant_rule.enable", c.ServicePrincipal, c.Operations, req.GetNote(), "replayed", replayed)
	return answer[commonv1.EnableSetupGrantsResponse](raw, nil)
}

func (a *setupGrantsAPI) disable(ctx context.Context, in *provisioningInput[commonv1.DisableSetupGrantsRequest, *commonv1.DisableSetupGrantsRequest]) (*provisioningOutput[commonv1.DisableSetupGrantsResponse, *commonv1.DisableSetupGrantsResponse], error) {
	id, err := a.admin(ctx)
	if err != nil {
		return nil, err
	}
	req, err := readSetupBody(&in.Body)
	if err != nil {
		return nil, err
	}
	c, err := setupChange(id, "disable", req.GetIdempotencyKey(), req.GetServicePrincipal(), req.GetOperations(), req.BaseRevision, req)
	if err != nil {
		return nil, setupGrantErr(err)
	}
	raw, replayed, err := a.store.DisableSetupGrants(ctx, c, func(rules []domain.SetupGrantRule, revision int64) ([]byte, error) {
		return wire.Marshal(&commonv1.DisableSetupGrantsResponse{Rules: setupRuleMessages(rules), Revision: revision})
	})
	if err != nil {
		return nil, setupGrantErr(err)
	}
	auditSetupAdmin(id, "policy.setup_grant_rule.disable", c.ServicePrincipal, c.Operations, req.GetNote(), "replayed", replayed)
	return answer[commonv1.DisableSetupGrantsResponse](raw, nil)
}

func (a *setupGrantsAPI) rules(ctx context.Context) (*commonv1.ListSetupGrantRulesResponse, error) {
	if _, err := a.admin(ctx); err != nil {
		return nil, err
	}
	rules, revision, err := a.store.ListSetupGrantRules(ctx)
	if err != nil {
		return nil, setupGrantErr(err)
	}
	return &commonv1.ListSetupGrantRulesResponse{
		Rules: setupRuleMessages(rules), Operations: domain.SetupGrantOperations(), Revision: &revision,
	}, nil
}

func (a *setupGrantsAPI) grants(ctx context.Context, in *ListSetupGrantsInput) (*commonv1.ListSetupGrantsResponse, error) {
	if _, err := a.admin(ctx); err != nil {
		return nil, err
	}
	if in.Operation != "" {
		if err := domain.CheckSetupOperations(domain.SetupGrantOperations(), []string{in.Operation}); err != nil {
			return nil, setupGrantErr(err)
		}
	}
	after, err := parseSetupPageToken(in.PageToken)
	if err != nil {
		return nil, setupGrantErr(err)
	}
	limit := defaultSetupGrantPage
	if in.Limit > 0 {
		limit = int(min(in.Limit, maxSetupGrantPage))
	}
	grants, err := a.store.ListSetupGrants(ctx, domain.SetupGrantFilter{
		SetupGrantKey:  domain.SetupGrantKey{ServicePrincipal: in.ServicePrincipal, Operation: in.Operation, TeamID: in.TeamID},
		IncludeRevoked: in.IncludeRevoked, After: after, Limit: limit + 1,
	})
	if err != nil {
		return nil, setupGrantErr(err)
	}
	out := &commonv1.ListSetupGrantsResponse{}
	if len(grants) > limit {
		grants = grants[:limit]
		out.NextPageToken = setupPageToken(grants[limit-1].SetupGrantKey)
	}
	for _, g := range grants {
		out.Grants = append(out.Grants, setupGrantMessage(g))
	}
	return out, nil
}

func (a *setupGrantsAPI) revoke(ctx context.Context, body *provisioningBody[commonv1.RevokeSetupGrantRequest, *commonv1.RevokeSetupGrantRequest]) (*commonv1.RevokeSetupGrantResponse, error) {
	id, err := a.admin(ctx)
	if err != nil {
		return nil, err
	}
	req, err := readSetupBody(body)
	if err != nil {
		return nil, err
	}
	k := domain.SetupGrantKey{ServicePrincipal: req.GetServicePrincipal(), Operation: req.GetOperation(), TeamID: req.GetTeamId()}
	if err := errors.Join(checkSetupNames(k.ServicePrincipal, []string{k.Operation}), domain.CheckSetupName("team_id", k.TeamID)); err != nil {
		return nil, setupGrantErr(err)
	}
	g, changed, err := a.store.RevokeSetupGrant(ctx, k, setupGrantActor(id))
	if err != nil {
		return nil, setupGrantErr(err)
	}
	auditSetupAdmin(id, "policy.setup_grant.revoke", k.ServicePrincipal, []string{k.Operation}, req.GetNote(), "team_id", k.TeamID, "changed", changed)
	return &commonv1.RevokeSetupGrantResponse{Grant: setupGrantMessage(*g)}, nil
}

func (a *setupGrantsAPI) bulkRevoke(ctx context.Context, body *provisioningBody[commonv1.BulkRevokeSetupGrantsRequest, *commonv1.BulkRevokeSetupGrantsRequest]) (*commonv1.BulkRevokeSetupGrantsResponse, error) {
	id, err := a.admin(ctx)
	if err != nil {
		return nil, err
	}
	req, err := readSetupBody(body)
	if err != nil {
		return nil, err
	}
	err = checkSetupNames(req.GetServicePrincipal(), req.GetOperations())
	for _, team := range req.GetTeamIds() {
		err = errors.Join(err, domain.CheckSetupName("team_ids", team))
	}
	if err != nil {
		return nil, setupGrantErr(err)
	}
	if len(req.GetTeamIds()) > maxSetupGrantTeams {
		return nil, huma.Error400BadRequest(fmt.Sprintf("at most %d team_ids; use all_teams or several requests", maxSetupGrantTeams))
	}
	n, err := a.store.BulkRevokeSetupGrants(ctx, req.GetServicePrincipal(), req.GetOperations(), req.GetTeamIds(), req.GetAllTeams(), setupGrantActor(id))
	if err != nil {
		return nil, setupGrantErr(err)
	}
	auditSetupAdmin(id, "policy.setup_grant.bulk_revoke", req.GetServicePrincipal(), req.GetOperations(), req.GetNote(),
		"team_ids", strings.Join(req.GetTeamIds(), ","), "all_teams", req.GetAllTeams(), "revoked", n)
	return &commonv1.BulkRevokeSetupGrantsResponse{RevokedCount: uint32(n)}, nil //nolint:gosec // a count of teams
}

func registerSetupGrantRoutes(api huma.API, store domain.Store, authz *AuthzService) {
	a := &setupGrantsAPI{store: store, authz: authz}
	const who = " Only for policy:admin; policy:manage is not enough."
	op := func(id, method, path, summary, description string) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: "/v1/policy/setup-grants/" + path, Summary: summary, Description: description + who,
			DefaultStatus: http.StatusOK, Tags: []string{"Policy"}, SkipValidateBody: true,
		}
	}
	huma.Register(api, op("list-setup-grant-rules", http.MethodGet, "rules", "List the opt-ins to setup grants for new teams",
		"Also lists every operation that can be opted in to."),
		func(ctx context.Context, _ *struct{}) (*setupGrantReplyOutput[commonv1.ListSetupGrantRulesResponse, *commonv1.ListSetupGrantRulesResponse], error) {
			return setupReply(a.rules(ctx))
		})
	huma.Register(api, op("enable-setup-grants", http.MethodPost, "rules/enable", "Opt in to setup grants for teams created from now on",
		"Idempotent. 409 when base_revision isn't the current revision."), a.enable)
	huma.Register(api, op("disable-setup-grants", http.MethodPost, "rules/disable", "Stop issuing setup grants",
		"Idempotent. Issued grants keep working until they are revoked. base_revision is optional."), a.disable)
	huma.Register(api, op("list-setup-grants", http.MethodGet, "grants", "List issued setup grants",
		"Whatever the state of the rules. Permissions given by policy rules are not listed."),
		func(ctx context.Context, in *ListSetupGrantsInput) (*setupGrantReplyOutput[commonv1.ListSetupGrantsResponse, *commonv1.ListSetupGrantsResponse], error) {
			return setupReply(a.grants(ctx, in))
		})
	huma.Register(api, op("revoke-setup-grant", http.MethodPost, "grants/revoke", "Revoke one setup grant for good",
		"Safe to repeat. 404 when it was never issued."),
		func(ctx context.Context, in *provisioningInput[commonv1.RevokeSetupGrantRequest, *commonv1.RevokeSetupGrantRequest]) (*setupGrantReplyOutput[commonv1.RevokeSetupGrantResponse, *commonv1.RevokeSetupGrantResponse], error) {
			return setupReply(a.revoke(ctx, &in.Body))
		})
	huma.Register(api, op("bulk-revoke-setup-grants", http.MethodPost, "grants/bulk-revoke", "Revoke setup grants for good",
		"Needs operations, and either team_ids or all_teams. Rules stay as they are: disable them first to stop new grants."),
		func(ctx context.Context, in *provisioningInput[commonv1.BulkRevokeSetupGrantsRequest, *commonv1.BulkRevokeSetupGrantsRequest]) (*setupGrantReplyOutput[commonv1.BulkRevokeSetupGrantsResponse, *commonv1.BulkRevokeSetupGrantsResponse], error) {
			return setupReply(a.bulkRevoke(ctx, &in.Body))
		})
}

func setupReply[M any, PM interface {
	*M
	proto.Message
}](m PM, err error) (*setupGrantReplyOutput[M, PM], error) {
	if err != nil {
		return nil, err
	}
	out := &setupGrantReplyOutput[M, PM]{}
	out.Body.Msg = m
	return out, nil
}
