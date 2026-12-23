// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// CredentialSourceFunc returns where the runtime resolves ref for an account of
// kind (domain.CredentialSourceSecret or domain.CredentialSourceAuthShare), or
// "" when that is unknown. It is asked only for kinds that do not tell
// themselves (see domain.CredentialSourceOfKind).
type CredentialSourceFunc func(ctx context.Context, kind, ref string) (string, error)

// credentialSource classifies prof's credential_ref.
func (s *Service) credentialSource(ctx context.Context, prof *domain.ResolvedProfile) (string, error) {
	if prof.CredentialSource != "" {
		return prof.CredentialSource, nil
	}
	if src := domain.CredentialSourceOfKind(prof.AccountKind); src != "" {
		return src, nil
	}
	if s.CredentialSource == nil {
		return "", nil
	}
	return s.CredentialSource(ctx, prof.AccountKind, prof.CredentialRef)
}

// checkCredential returns an error wrapping domain.ErrCredentialNotMounted
// when Adjutant reports that the credential prof needs is not mounted in VM
// vmID. A profile without credential_ref always passes, and so does an older
// Adjutant that does not report its mounted refs.
func (s *Service) checkCredential(ctx context.Context, vmID string, st *nexus.DrainStatus, prof *domain.ResolvedProfile) error {
	if prof == nil || prof.CredentialRef == "" || st == nil {
		return nil
	}
	if st.AuthRefs == nil && st.SecretRefs == nil {
		return nil
	}
	source, err := s.credentialSource(ctx, prof)
	if err != nil {
		// Unclassified: the ref may then be mounted either way.
		s.log().Warn("credential preflight: classify credential_ref", "account_kind", prof.AccountKind, "err", err)
		source = ""
	}
	return CheckMountedCredential(vmID, st, source, prof.CredentialRef)
}

// CheckMountedCredential checks that ref from source is in st. For an unknown
// source ("") ref may be in either list, and it is only checked when Adjutant
// reports both. A list that is nil was not reported and is not checked.
func CheckMountedCredential(vmID string, st *nexus.DrainStatus, source, ref string) error {
	var mounted bool
	switch source {
	case domain.CredentialSourceAuthShare:
		if st.AuthRefs == nil {
			return nil
		}
		mounted = slices.Contains(st.AuthRefs, ref)
	case domain.CredentialSourceSecret:
		if st.SecretRefs == nil {
			return nil
		}
		mounted = slices.Contains(st.SecretRefs, ref)
	default:
		if st.AuthRefs == nil || st.SecretRefs == nil {
			return nil
		}
		mounted = slices.Contains(st.AuthRefs, ref) || slices.Contains(st.SecretRefs, ref)
	}
	if mounted {
		return nil
	}
	return fmt.Errorf("%w: credential_ref %q is not mounted in VM %s (expected %s); an operator must mount it before the agent is restarted with this profile",
		domain.ErrCredentialNotMounted, ref, vmID, domain.CredentialPath(source, ref))
}

// shareToAttach returns the share with the login folder that prof needs when
// it is not mounted in VM vmID but Hive can attach it, and "" when the shares
// can stay. The error says why the agent cannot be restarted with prof.
func (s *Service) shareToAttach(ctx context.Context, vmID string, st *nexus.DrainStatus, prof *domain.ResolvedProfile) (string, error) {
	err := s.checkCredential(ctx, vmID, st, prof)
	if s.AuthShare == "" || !errors.Is(err, domain.ErrCredentialNotMounted) {
		return "", err
	}
	source, serr := s.credentialSource(ctx, prof)
	if serr != nil || source != domain.CredentialSourceAuthShare {
		return "", err
	}
	share, ok := domain.AccountShare(s.AuthShare, prof.CredentialRef)
	if !ok {
		return "", err
	}
	if cerr := s.VMs.CheckPatchShares(ctx, vmID, share); cerr != nil {
		return "", cannotAttach(prof.CredentialRef, vmID, cerr)
	}
	return share, nil
}

// PreflightCredential checks, before a profile change is saved or an agent is
// restarted, that the credential of prof is mounted in the agent's running
// VM, or that Hive can attach it (see Config.AuthShare). It passes when Hive
// has no Nexus, the agent has no VM or is switched off, the VM is not running,
// or its state cannot be read: the replacement checks again before it drains
// the agent.
func (s *Service) PreflightCredential(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error {
	if s == nil || agent.NexusVMID == "" || !agent.Switch.Enabled {
		return nil
	}
	_, err := s.preflightShare(ctx, agent, prof)
	return err
}

// PreflightCredentials is PreflightCredential for several profiles of one
// agent, with the same result per profile, in order. It needs fewer Nexus
// round trips, one after another:
//
//   - The VM and its drain status are read once, not once per profile.
//
//   - A profile whose login folder Hive can attach (an auth share, see
//     Config.AuthShare) passes when Hive may change the VM's shares, whether or
//     not the folder is mounted. When the VM itself says the folder's share is
//     not attached, its share check runs right after the read of the VM, and
//     the drain status (an exec in the VM, the slowest call) is only read when
//     a share check fails or another profile needs it. The share check asks to
//     detach the share, so it never runs while the share is attached.
//
//   - The drain status is only used for what it says is mounted, so it comes
//     from a per-VM cache (see mountedCache) while the VM did not restart or
//     change. Only the auto switch list calls this; PreflightCredential, used
//     before a real profile change or rollout, always reads it fresh.
//
// Each Nexus call gets its own checkTimeout, as in PreflightCredential.
func (s *Service) PreflightCredentials(ctx context.Context, agent *domain.Agent, profs []*domain.ResolvedProfile) []error {
	errs := make([]error, len(profs))
	if s == nil || agent.NexusVMID == "" || !agent.Switch.Enabled {
		return errs
	}
	need := false
	for _, prof := range profs {
		if prof != nil && prof.CredentialRef != "" {
			need = true
		}
	}
	if !need {
		return errs
	}
	start := time.Now()
	vm := s.runningVM(ctx, agent)
	vmTook := time.Since(start)
	if vm == nil {
		return errs
	}
	// Per profile: the share to check first ("" for none) and its result.
	shares := make([]string, len(profs))
	shareErrs := make([]error, len(profs))
	statusFirst := false
	for i, prof := range profs {
		if prof == nil || prof.CredentialRef == "" {
			continue
		}
		if shares[i] = s.unattachedShare(ctx, vm, prof); shares[i] == "" {
			statusFirst = true
		}
	}
	var st *nexus.DrainStatus
	var statusTook, sharesTook time.Duration
	cache := cacheMiss
	readStatus := func() {
		t := time.Now()
		st, cache = s.cachedDrainStatus(ctx, vm)
		statusTook = time.Since(t)
	}
	var wg sync.WaitGroup
	if statusFirst {
		wg.Go(readStatus)
	}
	var mu sync.Mutex
	for i, share := range shares {
		if share == "" {
			continue
		}
		wg.Go(func() {
			cctx, cancel := context.WithTimeout(ctx, checkTimeout)
			defer cancel()
			t := time.Now()
			shareErrs[i] = s.VMs.CheckPatchShares(cctx, vm.ID, share)
			mu.Lock()
			sharesTook = max(sharesTook, time.Since(t))
			mu.Unlock()
		})
	}
	wg.Wait()
	// The profiles the drain status decides: those without a share check
	// first, and those whose share check failed (they pass when mounted).
	var open []int
	for i, prof := range profs {
		if prof != nil && prof.CredentialRef != "" && (shares[i] == "" || shareErrs[i] != nil) {
			open = append(open, i)
		}
	}
	if len(open) > 0 && !statusFirst {
		readStatus()
	}
	if st != nil {
		// The rest run at once: each may be a Nexus round trip (the share
		// check), and they only read.
		for _, i := range open {
			prof := profs[i]
			if shares[i] != "" {
				if errs[i] = s.checkCredential(ctx, vm.ID, st, prof); errors.Is(errs[i], domain.ErrCredentialNotMounted) {
					errs[i] = cannotAttach(prof.CredentialRef, vm.ID, shareErrs[i])
				}
				continue
			}
			wg.Go(func() {
				cctx, cancel := context.WithTimeout(ctx, checkTimeout)
				defer cancel()
				_, errs[i] = s.shareToAttach(cctx, vm.ID, st, prof)
			})
		}
		wg.Wait()
	}
	s.log().Debug("credential preflight", "agent", agent.ID, "profiles", len(profs), "share_checks", countSet(shares),
		"get_vm", vmTook, "share_check", sharesTook, "drain_status", statusTook, "cache", cache, "total", time.Since(start))
	return errs
}

// unattachedShare returns the share with the login folder of prof when Hive
// could attach it and the VM says it is not attached, "" otherwise (also when
// the VM does not report its shares).
func (s *Service) unattachedShare(ctx context.Context, vm *nexus.VM, prof *domain.ResolvedProfile) string {
	if s.AuthShare == "" || vm.Shares == nil {
		return ""
	}
	if src, err := s.credentialSource(ctx, prof); err != nil || src != domain.CredentialSourceAuthShare {
		return ""
	}
	share, ok := domain.AccountShare(s.AuthShare, prof.CredentialRef)
	if !ok || slices.Contains(vm.Shares, share) {
		return ""
	}
	return share
}

func countSet(shares []string) int {
	n := 0
	for _, s := range shares {
		if s != "" {
			n++
		}
	}
	return n
}

// cannotAttach is the error of a credential that is not mounted in VM vmID and
// whose login folder Hive cannot attach, because the share check failed with
// cerr.
func cannotAttach(ref, vmID string, cerr error) error {
	return fmt.Errorf("%w: credential_ref %q is not mounted in VM %s and Hive cannot attach it: %w",
		domain.ErrCredentialNotMounted, ref, vmID, cerr)
}

// runningVM returns the agent's VM, or nil when it is not running, is
// draining, belongs to another agent, or cannot be read.
func (s *Service) runningVM(ctx context.Context, agent *domain.Agent) *nexus.VM {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	if err != nil || vm.State != nexus.StateRunning || vm.Draining {
		return nil
	}
	if CheckVMAgent(vm, agent.ID) != nil {
		return nil
	}
	return vm
}

// cachedDrainStatus is drainStatus from s.mounted for running VM vm, with
// whether it was a cache hit, miss or stale. A stale entry is served while a
// refresh runs in the background.
func (s *Service) cachedDrainStatus(ctx context.Context, vm *nexus.VM) (*nexus.DrainStatus, string) {
	fp := vmFingerprint(vm)
	id := vm.ID
	st, res := s.mounted.get(vm, fp, func() *nexus.DrainStatus {
		return s.drainStatus(context.WithoutCancel(ctx), id)
	})
	if res != cacheMiss {
		return st, res
	}
	epoch := s.mounted.begin()
	st = s.drainStatus(ctx, id)
	s.mounted.put(id, fp, st, epoch)
	return st, cacheMiss
}

// drainStatus reads the drain status of VM vmID, nil when it cannot be read.
func (s *Service) drainStatus(ctx context.Context, vmID string) *nexus.DrainStatus {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	st, err := s.VMs.DrainStatus(ctx, vmID)
	if err != nil {
		return nil
	}
	return st
}

// StagingWarning says what a profile saved without a restart waits for, when
// its credential is not mounted in the agent's running VM; "" otherwise.
func (s *Service) StagingWarning(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) string {
	if s == nil || agent.NexusVMID == "" || !agent.Switch.Enabled {
		return ""
	}
	share, err := s.preflightShare(ctx, agent, prof)
	switch {
	case err != nil:
		return err.Error()
	case share != "":
		return fmt.Sprintf("the login folder of credential_ref %q is not mounted yet; Hive attaches it when the change is applied, which restarts the agent", prof.CredentialRef)
	}
	return ""
}

// preflightShare is shareToAttach for the agent's running VM.
func (s *Service) preflightShare(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) (string, error) {
	var share string
	err := s.withRunningVM(ctx, agent, prof, func(ctx context.Context, vmID string, st *nexus.DrainStatus) (err error) {
		share, err = s.shareToAttach(ctx, vmID, st, prof)
		return err
	})
	return share, err
}

// mountedCredential checks that prof's credential is mounted already, for an
// agent that goes on without a replacement.
func (s *Service) mountedCredential(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error {
	return s.withRunningVM(ctx, agent, prof, func(ctx context.Context, vmID string, st *nexus.DrainStatus) error {
		return s.checkCredential(ctx, vmID, st, prof)
	})
}

// withRunningVM calls check with the status of the agent's VM. It returns nil
// when prof needs no credential or the VM cannot tell what is mounted.
func (s *Service) withRunningVM(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile,
	check func(ctx context.Context, vmID string, st *nexus.DrainStatus) error) error {
	if prof == nil || prof.CredentialRef == "" || agent.NexusVMID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	vm, err := s.VMs.GetVM(ctx, agent.NexusVMID)
	if err != nil || vm.State != nexus.StateRunning || vm.Draining {
		return nil
	}
	if CheckVMAgent(vm, agent.ID) != nil {
		return nil
	}
	st, err := s.VMs.DrainStatus(ctx, vm.ID)
	if err != nil {
		return nil
	}
	return check(ctx, vm.ID, st)
}
