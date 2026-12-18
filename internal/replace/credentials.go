// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"
	"fmt"
	"slices"

	"github.com/charmbracelet/log"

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
		log.Warn("credential preflight: classify credential_ref", "account_kind", prof.AccountKind, "err", err)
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

// PreflightCredential checks, before a profile change is saved or an agent is
// restarted, that the credential of prof is mounted in the agent's running
// VM. It passes when Hive has no Nexus, the agent has no VM or is switched
// off, the VM is not running, or its state cannot be read: the replacement
// checks again before it drains the agent.
func (s *Service) PreflightCredential(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error {
	if s == nil || agent.NexusVMID == "" || !agent.Switch.Enabled {
		return nil
	}
	return s.preflightCredential(ctx, agent, prof)
}

// preflightCredential is PreflightCredential without the switch check.
func (s *Service) preflightCredential(ctx context.Context, agent *domain.Agent, prof *domain.ResolvedProfile) error {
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
	return s.checkCredential(ctx, vm.ID, st, prof)
}
