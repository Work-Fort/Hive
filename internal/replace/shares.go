// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Work-Fort/Hive/internal/domain"
)

// An account's shared login is a folder of the share Config.AuthShare. Every
// replacement makes the folder that the agent's profile needs, as
// <parent>/<credential_ref>, the VM's only login share, or removes them all
// when the profile needs none. Shares with other names, such as older fixed
// ones per account, stay.

// errLoginShares wraps login shares that are not what they must be, or for
// which that cannot be told. The VM must not be started with them.
var errLoginShares = errors.New("the VM's login folders are not verified")

// probeFolder names a folder that is not attached, to ask Nexus whether Hive
// may change shares (see VMs.CheckPatchShares) when only folders are removed.
const probeFolder = "hive-share-check"

// sharePlan is what a replacement does to the login shares of a VM.
type sharePlan struct {
	parent string   // "": Hive does not change shares
	want   string   // the only login share the VM must have; "": none
	have   []string // the login shares it has
}

// done reports whether the VM has exactly the wanted login shares.
func (p sharePlan) done() bool { return p.parent == "" || slices.Equal(p.have, list(p.want)) }

// record makes r carry out the plan.
func (p sharePlan) record(r *domain.AgentReplacement) {
	if p.parent != "" {
		r.TargetShare, r.PrevShares = p.want, p.have
	}
}

// list returns the login shares of a VM that needs share; never nil.
func list(share string) []string {
	if share == "" {
		return []string{}
	}
	return []string{share}
}

// planShares compares the login shares of vm with what prof needs. st is what
// the running agent reports, nil when it cannot. An error means that either is
// unknown, which is never the same as needing none; want is then empty.
func (s *Service) planShares(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile, vm *domain.VM, st *domain.DrainStatus) (sharePlan, error) {
	p := sharePlan{parent: s.AuthShare}
	if p.parent == "" {
		return p, nil
	}
	var err error
	if p.have, err = domain.LoginShares(p.parent, vm.Shares); err != nil {
		return p, err
	}
	p.want, err = s.desiredShare(ctx, p.parent, agent, prof, vm, st)
	return p, err
}

// desiredShare returns the login share that prof needs, "" when it needs none.
func (s *Service) desiredShare(ctx context.Context, parent string, agent *domain.Agent, prof *domain.ResolvedProfile, vm *domain.VM, st *domain.DrainStatus) (string, error) {
	if prof == nil && s.Compute != nil {
		var err error
		if prof, err = s.Compute(ctx, agent); err != nil {
			return "", fmt.Errorf("the agent's profile does not resolve, so its login folder is unknown: %w", err)
		}
	}
	if prof == nil || prof.CredentialRef == "" {
		return "", nil
	}
	ref := prof.CredentialRef
	source, err := s.credentialSource(ctx, prof)
	if err != nil {
		return "", fmt.Errorf("classify credential_ref %q: %w", ref, err)
	}
	inAuth := st != nil && slices.Contains(st.AuthRefs, ref)
	inSecrets := st != nil && slices.Contains(st.SecretRefs, ref)
	if source == "" && inAuth != inSecrets {
		// The agent knows where it finds it.
		source = domain.CredentialSourceSecret
		if inAuth {
			source = domain.CredentialSourceAuthShare
		}
	}
	switch source {
	case domain.CredentialSourceSecret:
		return "", nil
	case domain.CredentialSourceAuthShare:
	default:
		return "", fmt.Errorf("it is unknown whether credential_ref %q of account kind %q is a login folder or a secret; an operator must sync the credential inventory", ref, prof.AccountKind)
	}
	// Mounted by a fixed share of its own, which stays. Nexus refuses a second
	// share at the same path.
	if inAuth && !slices.Contains(vm.Shares, parent) && !slices.Contains(vm.Shares, parent+"/"+ref) {
		return "", nil
	}
	share, ok := domain.AccountShare(parent, ref)
	if !ok {
		return "", fmt.Errorf("credential_ref %q cannot name a folder of the share %s", ref, parent)
	}
	return share, nil
}

// checkPlan checks, while nothing has changed yet, that Nexus lets Hive carry
// out p.
func (s *Service) checkPlan(ctx context.Context, vm *domain.VM, p sharePlan) error {
	if p.done() {
		return nil
	}
	if p.want != "" && !slices.Contains(p.have, p.want) {
		if err := s.VMs.CheckPatchShares(ctx, vm.ID, p.want); err != nil {
			_, ref, _ := strings.Cut(p.want, "/")
			return cannotAttach(ref, vm.ID, err)
		}
		return nil
	}
	probe := p.parent + "/" + probeFolder
	if slices.Contains(p.have, probe) {
		return nil
	}
	if err := s.VMs.CheckPatchShares(ctx, vm.ID, probe); err != nil {
		return fmt.Errorf("VM %s has login folders of other accounts and Hive cannot remove them: %w", vm.ID, err)
	}
	return nil
}

// reconciles reports whether r sets the VM's login shares.
func reconciles(r *domain.AgentReplacement) bool { return r.TargetShare != "" || r.PrevShares != nil }

// wantShares returns the login shares the VM must have after r.
func wantShares(r *domain.AgentReplacement) []string { return list(r.TargetShare) }

// sharesChange reports whether r changes the VM's login shares.
func sharesChange(r *domain.AgentReplacement) bool {
	return reconciles(r) && !slices.Equal(r.PrevShares, wantShares(r))
}

// authParent is the parent of r's login shares. It does not follow a setting
// that changed while r was in progress, unless r knows of no login share.
func (s *Service) authParent(r *domain.AgentReplacement) string {
	for _, share := range append(wantShares(r), r.PrevShares...) {
		parent, _, _ := strings.Cut(share, "/")
		return parent
	}
	return s.AuthShare
}

// loginShares returns the login shares of vm (see domain.LoginShares).
func (s *Service) loginShares(r *domain.AgentReplacement, vm *domain.VM) ([]string, error) {
	have, err := domain.LoginShares(s.authParent(r), vm.Shares)
	if err != nil {
		err = fmt.Errorf("%w: %w", errLoginShares, err)
	}
	return have, err
}

// sharesExact returns an error unless vm has exactly the login shares r wants.
func (s *Service) sharesExact(r *domain.AgentReplacement, vm *domain.VM) error {
	if !reconciles(r) {
		return nil
	}
	return s.haveExactly(r, vm, wantShares(r))
}

func (s *Service) haveExactly(r *domain.AgentReplacement, vm *domain.VM, want []string) error {
	have, err := s.loginShares(r, vm)
	if err != nil {
		return err
	}
	if !slices.Equal(have, want) {
		return fmt.Errorf("%w: VM %s has %v, want %v", errLoginShares, vm.ID, have, want)
	}
	return nil
}

// verifyShares is sharesExact for the VM as Nexus reports it now.
func (s *Service) verifyShares(ctx context.Context, r *domain.AgentReplacement) error {
	if !reconciles(r) {
		return nil
	}
	vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
	if err != nil {
		return err
	}
	return s.sharesExact(r, vm)
}

// sharesUnchanged reports whether vm has the login shares from before r.
func (s *Service) sharesUnchanged(r *domain.AgentReplacement, vm *domain.VM) bool {
	return !reconciles(r) || s.haveExactly(r, vm, r.PrevShares) == nil
}

// setLoginShares makes want, sorted, the only login shares of the stopped VM
// and reads them back. It compares with the VM's real shares, so it can be
// repeated.
func (s *Service) setLoginShares(ctx context.Context, r *domain.AgentReplacement, want []string) error {
	if !reconciles(r) {
		return nil
	}
	vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
	if err != nil {
		return err
	}
	have, err := s.loginShares(r, vm)
	if err != nil {
		return err
	}
	add, remove := without(want, have), without(have, want)
	if len(add)+len(remove) == 0 {
		return nil
	}
	if err := s.mut().PatchShares(ctx, r.NexusVMID, add, remove); err != nil {
		return err
	}
	if vm, err = s.VMs.GetVM(ctx, r.NexusVMID); err != nil {
		return err
	}
	return s.haveExactly(r, vm, want)
}

// restoreShares makes the login folder of the agent's current profile, which a
// rollback has restored already, the only login share of the stopped VM. It
// never restores r.PrevShares as such: they may hold the parent or folders of
// other accounts, with which the VM must not start again.
func (s *Service) restoreShares(ctx context.Context, r *domain.AgentReplacement) error {
	if !reconciles(r) {
		return nil
	}
	vm, err := s.VMs.GetVM(ctx, r.NexusVMID)
	if err != nil {
		return err
	}
	share, err := s.rollbackShare(ctx, r, vm)
	if err != nil {
		return fmt.Errorf("%w: %w", errLoginShares, err)
	}
	return s.setLoginShares(ctx, r, list(share))
}

// rollbackShare returns the only login share that vm may have after r was
// rolled back, "" for none.
func (s *Service) rollbackShare(ctx context.Context, r *domain.AgentReplacement, vm *domain.VM) (string, error) {
	agent, err := s.Store.GetAgent(ctx, r.AgentID)
	if err != nil {
		return "", err
	}
	prof, err := s.Resolve(ctx, agent)
	if err != nil {
		return "", err
	}
	parent := s.authParent(r)
	share, err := s.desiredShare(ctx, parent, agent, prof, vm, nil)
	if err != nil {
		if prof != nil && targetRevision(prof) == r.TargetRevision {
			// The check before the drain settled it for this very revision,
			// with the report of the agent that ran then.
			return r.TargetShare, nil
		}
		return "", err
	}
	if share != r.TargetShare && !slices.Contains(r.PrevShares, share) && !slices.Contains(r.PrevShares, parent) {
		// The agent ran without this folder before, such as with an older
		// fixed share at the same path, where Nexus refuses a second one.
		return "", nil
	}
	return share, nil
}

// sharesRestored reports whether vm has exactly the login shares that a
// rollback of r leaves. Call it once the profile is restored.
func (s *Service) sharesRestored(ctx context.Context, r *domain.AgentReplacement, vm *domain.VM) bool {
	if !reconciles(r) {
		return true
	}
	share, err := s.rollbackShare(ctx, r, vm)
	return err == nil && s.haveExactly(r, vm, list(share)) == nil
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
	if !sharesChange(r) {
		return ""
	}
	return fmt.Sprintf(" and login folders %v", r.PrevShares)
}

// updateWakeShares makes the login folder that r set the only one in the agent's
// wake spec, so that a recreated VM gets the same. The VM is right already, so
// a failure only raises an alert.
func (s *Service) updateWakeShares(ctx context.Context, r *domain.AgentReplacement) {
	if !reconciles(r) {
		return
	}
	spec, err := s.Store.GetAgentWakeSpec(ctx, r.AgentID)
	if errors.Is(err, domain.ErrNotFound) {
		return
	}
	if err == nil {
		var have []string
		have, err = domain.LoginShares(s.authParent(r), spec.Shares)
		if err == nil && slices.Equal(have, wantShares(r)) {
			return
		}
		if err == nil {
			spec.Shares = append(without(spec.Shares, have), wantShares(r)...)
			err = spec.Normalize()
		}
		if err == nil {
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
