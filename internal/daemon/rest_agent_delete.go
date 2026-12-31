// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/replace"
)

// What one call may take in total stays below the server's write timeout, so
// that the caller gets the answer.
const (
	deleteRevokeTimeout = 7 * time.Second
	deleteLocateTimeout = 5 * time.Second
	// deleteVMWait is how long a call waits for Nexus to stop and delete the
	// VM. The request itself goes on for deleteVMTimeout.
	deleteVMWait        = 9 * time.Second
	deleteVMTimeout     = 2 * time.Minute
	deleteRetireTimeout = 5 * time.Second
)

// codeNexusUnreachable is the code of a deletion that only force can finish
// while Nexus stays away.
const codeNexusUnreachable = "nexus_unreachable"

// nexusError is a deletion that Nexus stopped.
type nexusError struct {
	huma.ErrorModel
	Code string `json:"code,omitempty" enum:"nexus_unreachable" doc:"nexus_unreachable: Nexus did not answer; force deletes the agent anyway"`
}

type DeleteAgentInput struct {
	ID    string `path:"id" doc:"Agent ID"`
	Force bool   `query:"force" doc:"Delete the agent also when Nexus is unreachable. Its VM may then still exist on that host. Needs agent:manage on all teams"`
}

// agentDeleter deletes agents with their VM and credentials.
type agentDeleter struct {
	store      domain.Store
	authz      *AuthzService
	enrollment *EnrollmentService
	// vms reaches Nexus; nil without Nexus.
	vms *replace.Service
}

func registerAgentDeleteRoute(api huma.API, store domain.Store, authz *AuthzService, deleter *agentDeleter) {
	huma.Register(api, huma.Operation{
		OperationID: "delete-agent",
		Method:      http.MethodDelete,
		Path:        "/v1/agents/{id}",
		Summary:     "Delete an agent",
		Description: "Deletes the agent's Nexus VM, retires its credentials and then removes its record. Its drives stay. " +
			"A deletion that fails on the way keeps the agent fenced: nothing wakes or replaces it, and the same call goes on with it. " +
			"502 with the code nexus_unreachable: Nexus did not answer.",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Agents"},
	}, func(ctx context.Context, input *DeleteAgentInput) (*struct{}, error) {
		existing, err := store.GetAgent(ctx, input.ID)
		if err != nil {
			if authz.PolicyActive() && errors.Is(err, domain.ErrNotFound) {
				if authErr := authz.AuthorizeREST(ctx, "agent:manage", ""); authErr != nil {
					return nil, mapDomainErr(authErr)
				}
			}
			return nil, mapDomainErr(err)
		}
		if err := refuseSelf(ctx, store, existing, "delete"); err != nil {
			return nil, mapDomainErr(err)
		}
		if err := authz.AuthorizeREST(ctx, "agent:manage", existing.TeamID); err != nil {
			return nil, mapDomainErr(err)
		}
		if input.Force {
			if err := authz.AuthorizeREST(ctx, "agent:manage", ""); err != nil {
				return nil, mapDomainErr(err)
			}
		}
		return nil, mapDomainErr(deleter.delete(ctx, existing, input.Force))
	})
}

// delete deletes the agent for a caller who may. Everything after the fence can
// be repeated.
func (d *agentDeleter) delete(ctx context.Context, agent *domain.Agent, force bool) error {
	actor, name := callerActor(ctx), callerName(ctx)
	var fence *domain.AgentDeleteFence
	err := d.authz.delegatedWrite(ctx, checkAgentDelete(agent.ID), func(w domain.GuardedWriter) (err error) {
		fence, err = w.BeginAgentDelete(ctx, agent.ID, name)
		return err
	})
	if err != nil {
		return err
	}
	// A caller that goes away must not stop the deletion half-way.
	ctx = context.WithoutCancel(ctx)
	if err := d.enrollment.revokeForDelete(ctx, agent.ID); err != nil {
		return err
	}
	skipped := ""
	if fence.NexusVMID != "" {
		if err := d.tearDown(ctx, fence); err != nil {
			if !force || !nexusUnreachable(err) && !errors.Is(err, replace.ErrOtherAgentsVM) {
				return d.refusal(fence, err)
			}
			skipped = err.Error()
			// The node of the credentials may still answer.
			rctx, cancel := context.WithTimeout(ctx, deleteRetireTimeout)
			defer cancel()
			if err := d.enrollment.retireForDelete(rctx, fence.EnrollmentIDs); err != nil {
				log.Warn("forced agent deletion: the drive credentials were not retired", "agent_id", agent.ID, "err", err)
			}
		}
	}
	err = d.authz.delegatedWrite(ctx, checkAgentDelete(agent.ID), func(w domain.GuardedWriter) error {
		return w.DeleteAgent(ctx, agent.ID, actor)
	})
	if err != nil {
		return err
	}
	kv := []any{"agent_id", agent.ID, "nexus_vm_id", fence.NexusVMID, "node_url", fence.NodeURL, "force", force}
	if skipped != "" {
		kv = append(kv, "nexus_skipped", skipped)
	}
	auditTeam(ctx, "agent.delete", agent.TeamID, agent.ID, kv...)
	return nil
}

// nodeFailure is an error of a Nexus node, not of Hive.
type nodeFailure struct{ error }

func (e nodeFailure) Unwrap() error { return e.error }

// errVMStopping: Nexus works on the deletion, but takes longer than one call.
var errVMStopping = errors.New("Nexus is still deleting the agent's VM; delete the agent again in a moment")

// nexusUnreachable reports whether err means that nobody can say what became of
// the VM or credential: the node gave no answer, or a server error.
func nexusUnreachable(err error) bool {
	if _, ok := errors.AsType[nodeFailure](err); !ok || errors.Is(err, replace.ErrOtherAgentsVM) {
		return false
	}
	status := domain.RemoteStatus(err)
	return status == 0 || status >= http.StatusInternalServerError
}

// tearDown deletes the fenced VM and retires the fenced credentials, in this
// order. It deletes no drive.
func (d *agentDeleter) tearDown(ctx context.Context, f *domain.AgentDeleteFence) error {
	lctx, cancel := context.WithTimeout(ctx, deleteLocateTimeout)
	defer cancel()
	vm, err := d.vms.LocateAgentVM(lctx, f.NodeURL, f.NexusVMID, f.AgentID)
	if err != nil {
		return nodeFailure{err}
	}
	if vm != nil {
		done := make(chan error, 1)
		go func() {
			dctx, cancel := context.WithTimeout(ctx, deleteVMTimeout)
			defer cancel()
			done <- vm.Delete(dctx)
		}()
		wait := time.NewTimer(deleteVMWait)
		defer wait.Stop()
		select {
		case err := <-done:
			if err != nil {
				return nodeFailure{err}
			}
		case <-wait.C:
			return errVMStopping
		}
	}
	rctx, cancel := context.WithTimeout(ctx, deleteRetireTimeout)
	defer cancel()
	return d.enrollment.retireForDelete(rctx, f.EnrollmentIDs)
}

// refusal is the answer to a deletion that tearDown stopped.
func (d *agentDeleter) refusal(f *domain.AgentDeleteFence, err error) error {
	log.Warn("agent deletion stopped; the agent stays fenced until it is deleted again", "agent_id", f.AgentID, "nexus_vm_id", f.NexusVMID, "node_url", f.NodeURL, "err", err)
	if errors.Is(err, errVMStopping) || errors.Is(err, replace.ErrOtherAgentsVM) {
		return huma.Error409Conflict(err.Error())
	}
	if _, ok := errors.AsType[nodeFailure](err); !ok {
		return err
	}
	if domain.RemoteStatus(err) == http.StatusConflict {
		return huma.Error409Conflict("Nexus can't delete the agent's VM now; delete the agent again later: " + err.Error())
	}
	out := &nexusError{ErrorModel: huma.ErrorModel{Status: http.StatusBadGateway, Title: http.StatusText(http.StatusBadGateway)}}
	if nexusUnreachable(err) {
		out.Code, out.Detail = codeNexusUnreachable, "Nexus is unreachable; the agent was not deleted. Try again later: "+err.Error()
	} else {
		out.Detail = "Nexus refused; the agent was not deleted: " + err.Error()
	}
	return out
}

// revokeForDelete revokes the fenced credentials of the agent without its node.
// What the CA can't do now goes on in Run; Hive itself refuses them already.
func (s *EnrollmentService) revokeForDelete(ctx context.Context, agentID string) error {
	list, err := s.store.ListAgentEnrollments(ctx, agentID, domain.EnrollmentRevoking)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, deleteRevokeTimeout)
	defer cancel()
	for _, e := range list {
		if _, err := s.revoke(cctx, e.ID, false); err != nil {
			if cctx.Err() == nil {
				return err
			}
			log.Warn("revoke the credentials of a deleted agent (it goes on in the background)", "agent_id", agentID, "enrollment_id", e.ID, "err", err)
			return nil
		}
	}
	return nil
}

// retireForDelete has the nodes drop the credentials of the enrollments. Those
// that did are skipped the next time. Errors of a node are a nodeFailure.
func (s *EnrollmentService) retireForDelete(ctx context.Context, ids []string) error {
	for _, id := range ids {
		e, err := s.store.GetAgentEnrollment(ctx, id)
		if err != nil {
			return err
		}
		if e.NodeRetired {
			continue
		}
		if err := s.retireOnNode(ctx, e); err != nil {
			return nodeFailure{err}
		}
		if err := s.store.MarkNodeRetired(context.WithoutCancel(ctx), id); err != nil {
			return err
		}
	}
	return nil
}
