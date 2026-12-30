// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/charmbracelet/log"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

// setupOperations maps the operation of a route (domain.Op*) to its setup
// operation. An operation that isn't here, such as creating a team or enrolling
// an agent, is never allowed by a setup grant. The preview, which has no
// domain.Op*, uses domain.SetupOpPreview.
var setupOperations = map[string]string{
	domain.OpProvisionProject: domain.SetupOpProjectCreate,
	domain.OpProvisionRole:    domain.SetupOpRoleCreate,
	domain.OpProvisionAgent:   domain.SetupOpAgentCreate,
	domain.OpProvisionRuntime: domain.SetupOpAgentRuntime,
	domain.OpCleanupAgent:     domain.SetupOpAgentCleanup,
	domain.OpCleanupProject:   domain.SetupOpProjectCleanup,
}

// authorizeCaller checks that the caller may delegate on the team. It returns
// nil when a policy rule allows it. Otherwise it returns the setup grant that the
// call needs, if the caller has one for the operation on any team or a rule that
// may issue one, and refuses all others at once.
func (d *delegator) authorizeCaller(ctx context.Context, id hiveauth.Identity, teamID, setupOperation string) (*domain.SetupGrantKey, error) {
	denied := d.authz.AuthorizeExplicit(ctx, CapProvisioningDelegate, teamID)
	if denied == nil || !errors.Is(denied, domain.ErrPermissionDenied) {
		return nil, denied
	}
	// Setup grants are for services. A key with scopes needs the same one as
	// for a policy rule.
	name := id.AgentID()
	if setupOperation == "" || name == "" || !d.authz.PolicyActive() || !hasScopeOrUnscoped(id.Scopes, CapProvisioningDelegate) {
		return nil, denied
	}
	ok, err := d.store.HasSetupGrantPath(ctx, name, setupOperation)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, denied
	}
	return &domain.SetupGrantKey{ServicePrincipal: name, Operation: setupOperation, TeamID: teamID}, nil
}

// useSetupGrant lets the call go on when a policy rule or a setup grant allows
// it, and issues the grant if an opt-in covers the team. Call it after checking
// the person's rights, so that a refused person leaves no grant, and before
// anything that has an effect or answers a replay.
func (d *delegator) useSetupGrant(ctx context.Context, p *delegation) error {
	if p.setupGrant == nil {
		return nil
	}
	k := *p.setupGrant
	out, err := d.store.IssueSetupGrant(ctx, k)
	switch {
	case out.Issued:
		auditSetupGrant("policy.setup_grant.issue", k, "caller", p.caller, "actor", p.person.Username, "actor_sub", p.person.Subject)
	case out.Suspended != "":
		log.Warn("setup grant rule suspended: the team creation history changed", "service_principal", k.ServicePrincipal, "operation", k.Operation, "reason", out.Suspended)
		auditSetupGrant("policy.setup_grant_rule.suspend", k, "caller", p.caller, "reason", string(out.Suspended))
	}
	return err
}

func auditSetupGrant(action string, k domain.SetupGrantKey, extra ...any) {
	log.Info("audit", append([]any{
		"action", action, "service_principal", k.ServicePrincipal, "operation", k.Operation, "team_id", k.TeamID,
		"timestamp", time.Now().UTC().Format(time.RFC3339Nano),
	}, extra...)...)
}
