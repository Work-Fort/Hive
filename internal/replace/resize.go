// SPDX-License-Identifier: Apache-2.0
package replace

import (
	"context"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

// vmSize returns the VM's size as Nexus reports it, and its memory in MiB.
func vmSize(vm *nexus.VM) (size domain.VMSize, memoryMiB int) {
	memoryMiB, gib := vm.MemoryMiB, vm.MemoryGiB
	switch {
	case memoryMiB == 0:
		memoryMiB = gib * 1024
	case gib == 0:
		gib = (memoryMiB + 1023) / 1024
	}
	return domain.VMSize{Cores: vm.Cores, MemoryGiB: gib}, memoryMiB
}

// specSize returns the size the stopped VM moves to before it starts, from
// the wake spec's cores and memory_gib. ok is false when the VM keeps its
// size: no spec, a spec without a size, or one the VM has already. A field
// the spec leaves at 0 keeps the VM's current value, since 0 means "no
// limit" to Nexus. exact is false when the VM's memory is no whole number of
// GiB and the spec leaves it unset: a resize would round it.
func specSize(spec *domain.AgentWakeSpec, vm *nexus.VM) (from, to domain.VMSize, ok, exact bool) {
	if spec == nil || (spec.Cores <= 0 && spec.MemoryGiB <= 0) {
		return domain.VMSize{}, domain.VMSize{}, false, true
	}
	from, curMiB := vmSize(vm)
	to = from
	if spec.Cores > 0 {
		to.Cores = spec.Cores
	}
	if spec.MemoryGiB > 0 {
		to.MemoryGiB = spec.MemoryGiB
	}
	ok = to.Cores != from.Cores || (spec.MemoryGiB > 0 && spec.MemoryGiB*1024 != curMiB)
	exact = spec.MemoryGiB > 0 || curMiB%1024 == 0
	return from, to, ok, exact
}

// resizeToSpec resizes the stopped VM to its wake spec's size when that
// differs. It never fails: when Nexus refuses (quota, policy limit, 409), the
// VM starts at its old size and the result's Failed says why. It returns nil
// when nothing was to be resized. scrub cleans Nexus's reason.
func (s *Service) resizeToSpec(ctx context.Context, vms VMs, agentID string, spec *domain.AgentWakeSpec, vm *nexus.VM, scrub func(string) string) *domain.VMResize {
	from, to, ok, exact := specSize(spec, vm)
	if !ok {
		return nil
	}
	if !exact {
		s.log().Warn("resize: the VM keeps its size, its memory is no whole number of GiB and the wake spec sets none",
			"agent_id", agentID, "nexus_vm_id", vm.ID, "memory_mib", vm.MemoryMiB, "cores", from.Cores, "spec_cores", to.Cores)
		return nil
	}
	rz := &domain.VMResize{From: from, To: to}
	if err := vms.ResizeVM(ctx, vm.ID, to.Cores, to.MemoryGiB); err != nil {
		rz.Failed = scrub(err.Error())
		s.log().Warn("resize: Nexus refused; the VM starts at its old size", "agent_id", agentID, "nexus_vm_id", vm.ID,
			"from_cores", from.Cores, "from_memory_gib", from.MemoryGiB, "to_cores", to.Cores, "to_memory_gib", to.MemoryGiB,
			"resize_failed", rz.Failed)
	}
	return rz
}

// resizeAudit returns the audit log fields of a resize, none without one.
func resizeAudit(rz *domain.VMResize) []any {
	if rz == nil {
		return nil
	}
	kv := []any{
		"resize_from_cores", rz.From.Cores, "resize_from_memory_gib", rz.From.MemoryGiB,
		"resize_to_cores", rz.To.Cores, "resize_to_memory_gib", rz.To.MemoryGiB,
	}
	if rz.Failed != "" {
		kv = append(kv, "resize_failed", rz.Failed)
	}
	return kv
}
