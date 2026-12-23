// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// An account's shared login is a folder of the share Config.AuthShare. Hive
// attaches it as <parent>/<credential_ref>, and only ever touches shares of
// that form: shares with other names, such as older fixed ones per account,
// stay.

// authParent is the parent of r's target share. It does not follow a setting
// that changed while r was in progress.
func authParent(r *domain.AgentReplacement) string {
	parent, _, _ := strings.Cut(r.TargetShare, "/")
	return parent
}

// accountShares returns the account folders attached to vm, sorted and never
// nil.
func accountShares(r *domain.AgentReplacement, vm *nexus.VM) []string {
	out := []string{}
	for _, share := range vm.Shares {
		if domain.IsAccountShare(authParent(r), share) {
			out = append(out, share)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// sharesMatch reports whether vm has the account folders from before r.
func sharesMatch(r *domain.AgentReplacement, vm *nexus.VM) bool {
	return r.TargetShare == "" || slices.Equal(accountShares(r, vm), r.PrevShares)
}

// setAccountShares makes want the only account folders of the stopped VM. It
// compares with the VM's real shares, so it can be repeated.
func (s *Service) setAccountShares(ctx context.Context, r *domain.AgentReplacement, want []string) error {
	vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
	if err != nil {
		return err
	}
	have := accountShares(r, vm)
	add, remove := without(want, have), without(have, want)
	if len(add)+len(remove) == 0 {
		return nil
	}
	return s.mut().PatchShares(ctx, r.NexusVMID, add, remove)
}

// without returns the entries of list that are not in drop.
func without(list, drop []string) []string {
	var out []string
	for _, v := range list {
		if !slices.Contains(drop, v) {
			out = append(out, v)
		}
	}
	return out
}

// sharesHint names the shares an operator must check after a failed rollback.
func sharesHint(r *domain.AgentReplacement) string {
	if r.TargetShare == "" {
		return ""
	}
	return fmt.Sprintf(" and login folders %v", r.PrevShares)
}

// updateWakeShares puts the login folder that r attached into the agent's wake
// spec, in place of the previous account's, so that a recreated VM gets it
// too. The agent runs already, so a failure only raises an alert.
func (s *Service) updateWakeShares(ctx context.Context, r *domain.AgentReplacement) {
	if r.TargetShare == "" {
		return
	}
	spec, err := s.Store.GetAgentWakeSpec(ctx, r.AgentID)
	if errors.Is(err, domain.ErrNotFound) {
		return
	}
	if err == nil {
		shares := slices.DeleteFunc(slices.Clone(spec.Shares), func(share string) bool {
			return domain.IsAccountShare(authParent(r), share)
		})
		shares = append(shares, r.TargetShare)
		if slices.Equal(shares, spec.Shares) {
			return
		}
		spec.Shares = shares
		if err = spec.Normalize(); err == nil {
			err = s.Store.SetAgentWakeSpecShares(ctx, r.AgentID, spec.Shares, r.Actor)
		}
	}
	if err != nil {
		if ctx.Err() == nil {
			s.log().Error("ALERT replacement: the wake spec still has the previous login folder", "replacement_id", r.ID,
				"agent_id", r.AgentID, "target_share", r.TargetShare, "err", err)
		}
		return
	}
	s.audit("agent.wake_spec.share", r)
}

// CheckWakeShares refuses a wake spec with the whole parent share, which holds
// the logins of all accounts.
func (s *Service) CheckWakeShares(spec *domain.AgentWakeSpec) error {
	if s == nil || s.AuthShare == "" || !slices.Contains(spec.Shares, s.AuthShare) {
		return nil
	}
	return fmt.Errorf("%w: shares must not include %s itself, which holds the logins of all accounts; use %s/<credential_ref>",
		domain.ErrInvalidWakeSpec, s.AuthShare, s.AuthShare)
}
