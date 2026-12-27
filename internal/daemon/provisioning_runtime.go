// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/log"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	nexusv1 "github.com/Work-Fort/Proto/gen/go/workfort/nexus/v1"
	"github.com/Work-Fort/Proto/wire"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

const (
	// provisioningTimeout bounds the work of one call. It is below the
	// server's write timeout, so that the caller gets the answer.
	provisioningTimeout = 25 * time.Second
	// provisioningLease keeps a second call off a running operation. It
	// outlasts provisioningTimeout, and ends by itself when Hive dies.
	provisioningLease = time.Minute
)

// NexusDrives is the keyed drive API of a Nexus node (*nexus.Client).
type NexusDrives interface {
	CreateDrive(ctx context.Context, req *nexusv1.CreateDriveRequest) (*nexusv1.CreateDriveResponse, error)
	ConditionalDeleteDrive(ctx context.Context, req *nexusv1.ConditionalDeleteDriveRequest) (*nexusv1.ConditionalDeleteDriveResponse, error)
}

// ProvisioningNode is a Nexus node that provisioned agents may use.
type ProvisioningNode struct{ URL, ID string }

// ProvisioningLimits is what a provisioned agent's runtime may ask for. It is
// configuration and not in the database on purpose: no API call can widen it.
// Root images, other networks and extra VM tags are never allowed.
type ProvisioningLimits struct {
	// Nodes are the approved nodes; the first is the default.
	Nodes []ProvisioningNode
	// Shares and RunsAs list what a wake spec may name, besides the login
	// share of the team's default account.
	Shares []string
	RunsAs []string
	// Largest VM and drive; zero means the default.
	MaxCores     int
	MaxMemoryGiB int
	MaxDriveGiB  int
}

// Size of a provisioned VM when the request names none.
const (
	defaultProvisionedCores     = 2
	defaultProvisionedMemoryGiB = 4
)

func (l ProvisioningLimits) withDefaults() ProvisioningLimits {
	for _, f := range []struct {
		v   *int
		def int
	}{{&l.MaxCores, 8}, {&l.MaxMemoryGiB, 32}, {&l.MaxDriveGiB, 200}} {
		if *f.v <= 0 {
			*f.v = f.def
		}
	}
	return l
}

var (
	driveRoleRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	driveSizeRe = regexp.MustCompile(`^([0-9]{1,9})([MGT])(i?B)?$`)
	mountPathRe = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)
)

// sizeGiB reads a size such as 10G, rounded up.
func sizeGiB(v string) (int, bool) {
	m := driveSizeRe.FindStringSubmatch(v)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n == 0 {
		return 0, false
	}
	switch m[2] {
	case "M":
		n = int(math.Ceil(float64(n) / 1024))
	case "T":
		n *= 1024
	}
	return n, true
}

// childKey is the key of the drive with role that belongs to key.
func childKey(key, role string) string {
	child := key + ":drive:" + role
	if len([]rune(child)) <= domain.MaxIdempotencyKey {
		return child
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:]) + ":drive:" + role
}

// teamDefault is the runtime default of a team: its profile. Nil for none.
func (p *provisioner) teamDefault(ctx context.Context, teamID string) (*domain.ResolvedProfile, error) {
	tp, err := p.store.GetTeamProfile(ctx, teamID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	prof, err := p.profiles.computeLayers(ctx, nil, &tp.ProfileSpec)
	if err != nil {
		// As for provisioning an agent: a broken profile counts as none.
		log.Warn("team default profile doesn't resolve", "team_id", teamID, "err", err)
		return nil, nil
	}
	return prof, nil
}

// loginShare is the share with the login of the team's default account.
func (p *provisioner) loginShare(prof *domain.ResolvedProfile) string {
	if prof == nil || p.replacements == nil || prof.CredentialSource != domain.CredentialSourceAuthShare {
		return ""
	}
	share, _ := domain.AccountShare(p.replacements.AuthShare, prof.CredentialRef)
	return share
}

// runtimeSpec returns the wake spec and drives that req asks for, completed
// from the defaults and held to the limits, before anything is created.
func (p *provisioner) runtimeSpec(ctx context.Context, d *delegation, req *hivev1.ProvisionAgentRuntimeRequest) (*domain.AgentWakeSpec, []domain.ProvisionedDrive, error) {
	b := req.GetWakeSpec()
	if b.GetStateDrive() != "" || b.GetSecretsDrive() != "" || len(b.GetDrives()) > 0 {
		return nil, nil, refuse(codeInvalid, "wake_spec must not name drives; Hive creates them.")
	}
	w := &domain.AgentWakeSpec{
		AgentID: req.GetAgentId(), NodeURL: b.GetNodeUrl(), NodeID: b.GetNodeId(), VMName: b.GetVmName(),
		SecretsDriveReadOnly: b.SecretsDriveReadOnly == nil || b.GetSecretsDriveReadOnly(),
		Shares:               b.GetShares(), NetworkID: b.GetNetworkId(), Cores: int(b.GetCores()), MemoryGiB: int(b.GetMemoryGib()),
		RootSize: b.GetRootSize(), Tags: b.GetTags(), RunsAs: b.GetRunsAs(), Env: b.GetEnv(), RestartPolicy: b.GetRestartPolicy(),
		MaxIdleMinutes: int(b.GetMaxIdleMinutes()), MaxDurationMinutes: int(b.GetMaxDurationMinutes()), StoppedTTLSec: int(b.GetStoppedTtlSec()),
		AllowRoot: b.GetAllowRoot(), AllowRootReason: b.GetAllowRootReason(), UpdatedBy: callerName(d.ctx),
	}
	if w.Cores == 0 {
		w.Cores = defaultProvisionedCores
	}
	if w.MemoryGiB == 0 {
		w.MemoryGiB = defaultProvisionedMemoryGiB
	}
	if len(w.Tags) == 0 {
		w.Tags = []string{domain.WakeSpecAgentTag}
	}
	prof, err := p.teamDefault(ctx, d.teamID)
	if err != nil {
		return nil, nil, err
	}
	login := p.loginShare(prof)
	if len(w.Shares) == 0 && login != "" {
		w.Shares = []string{login}
	}
	if err := w.Normalize(); err != nil {
		return nil, nil, err
	}
	if w.AllowRoot || w.NetworkID != "" || !slices.Equal(w.Tags, []string{domain.WakeSpecAgentTag}) ||
		(w.VMName != "" && w.VMName != w.AgentID) || (w.RunsAs != "" && !slices.Contains(p.limits.RunsAs, w.RunsAs)) {
		return nil, nil, denied()
	}
	for _, s := range w.Shares {
		if s != login && !slices.Contains(p.limits.Shares, s) {
			return nil, nil, denied()
		}
	}
	if err := p.approveNode(w); err != nil {
		return nil, nil, err
	}
	if err := p.replacements.CheckWakeShares(w); err != nil {
		return nil, nil, denied()
	}
	if w.Cores > p.limits.MaxCores || w.MemoryGiB > p.limits.MaxMemoryGiB {
		return nil, nil, refuse(codeLimit, "The VM may have at most %d cores and %d GiB of memory.", p.limits.MaxCores, p.limits.MaxMemoryGiB)
	}
	if w.RootSize != "" {
		if err := p.checkSize(w.RootSize); err != nil {
			return nil, nil, err
		}
	}
	drives, err := p.driveSpecs(req, w.NodeURL)
	return w, drives, err
}

// approveNode fills in the default node and refuses one that isn't approved.
func (p *provisioner) approveNode(w *domain.AgentWakeSpec) error {
	if w.NodeURL == "" && w.NodeID == "" {
		if len(p.limits.Nodes) > 0 {
			w.NodeURL, w.NodeID = p.limits.Nodes[0].URL, p.limits.Nodes[0].ID
		}
		return nil
	}
	for _, n := range p.limits.Nodes {
		if (w.NodeURL == "" || w.NodeURL == n.URL) && (w.NodeID == "" || w.NodeID == n.ID) {
			w.NodeURL, w.NodeID = n.URL, n.ID
			return nil
		}
	}
	return denied()
}

func (p *provisioner) checkSize(size string) error {
	n, ok := sizeGiB(size)
	if !ok {
		return refuse(codeInvalid, "A size must be a number with M, G or T, such as 10G.")
	}
	if n > p.limits.MaxDriveGiB {
		return refuse(codeLimit, "A drive may have at most %d GiB.", p.limits.MaxDriveGiB)
	}
	return nil
}

func (p *provisioner) driveSpecs(req *hivev1.ProvisionAgentRuntimeRequest, nodeURL string) ([]domain.ProvisionedDrive, error) {
	var out []domain.ProvisionedDrive
	further := 0
	for _, s := range req.GetDrives() {
		if !driveRoleRe.MatchString(s.GetRole()) || slices.ContainsFunc(out, func(d domain.ProvisionedDrive) bool { return d.Role == s.GetRole() }) {
			return nil, refuse(codeInvalid, "Each drive needs a lowercase role of its own.")
		}
		if !mountPathRe.MatchString(s.GetMountPath()) || strings.Contains(s.GetMountPath()+"/", "/../") || strings.Contains(s.GetMountPath()+"/", "/./") {
			return nil, refuse(codeInvalid, "The mount_path of drive %s must be an absolute path.", s.GetRole())
		}
		if err := p.checkSize(s.GetSize()); err != nil {
			return nil, err
		}
		if s.GetRole() != "state" && s.GetRole() != "secrets" {
			further++
		}
		out = append(out, domain.ProvisionedDrive{
			Role: s.GetRole(), ChildKey: childKey(req.GetIdempotencyKey(), s.GetRole()), NodeURL: nodeURL,
			Name: req.GetAgentId() + "-" + s.GetRole(), Size: s.GetSize(), MountPath: s.GetMountPath(),
		})
	}
	if further > domain.MaxWakeDrives {
		return nil, refuse(codeLimit, "An agent may have at most %d drives besides state and secrets.", domain.MaxWakeDrives)
	}
	if len(out) > 0 && (p.drives == nil || nodeURL == "") {
		return nil, refuse(codeUnavailable, "Hive has no Nexus node to create drives on.")
	}
	return out, nil
}

func (p *provisioner) runtime(ctx context.Context, req *hivev1.ProvisionAgentRuntimeRequest) ([]byte, error) {
	d, call, err := p.execution(ctx, req.GetContext(), req.GetIdempotencyKey(), domain.OpProvisionRuntime, req)
	if err != nil {
		return nil, err
	}
	agent, err := p.store.GetAgent(ctx, req.GetAgentId())
	if errors.Is(err, domain.ErrNotFound) || (err == nil && agent.TeamID != d.teamID) {
		return nil, denied()
	}
	if err != nil {
		return nil, err
	}
	if err := p.may(d, "agent:manage"); err != nil {
		return nil, err
	}
	if raw, done, err := p.replay(ctx, call); done || err != nil {
		if err == nil {
			auditDelegated(d, call, agent.ID, true)
		}
		return raw, err
	}
	w, specs, err := p.runtimeSpec(ctx, d, req)
	if err != nil {
		return nil, err
	}

	// A caller that goes away must not lose the drives that Nexus creates.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), provisioningTimeout)
	defer cancel()
	op, drives, err := p.store.ReserveAgentRuntime(ctx, call, agent.ID, specs, provisioningLease)
	if err != nil {
		return nil, err
	}
	if op.Done {
		return op.Response, nil
	}
	forget, finished := false, false
	defer func() {
		if !finished {
			p.release(op.OperationID, forget)
		}
	}()
	out := &hivev1.ProvisionAgentRuntimeResponse{Revision: op.CreateRevision}
	for i := range drives {
		if forget, err = p.createDrive(ctx, op.OperationID, &drives[i]); err != nil {
			forget = forget && i == 0
			return nil, err
		}
		out.Drives = append(out.Drives, &hivev1.AgentDrive{Role: drives[i].Role, DriveId: drives[i].DriveID, CreateRevision: drives[i].CreateRevision})
		switch drives[i].Role {
		case "state":
			w.StateDrive = drives[i].DriveID
		case "secrets":
			w.SecretsDrive = drives[i].DriveID
		default:
			w.Drives = append(w.Drives, domain.WakeDrive{ID: drives[i].DriveID})
		}
	}
	// Drives stay where they were reserved, also when the default changed.
	if len(drives) > 0 {
		w.NodeURL = drives[0].NodeURL
	}
	if err := w.Normalize(); err != nil {
		return nil, err
	}
	op, err = p.store.FinishAgentRuntime(ctx, op.OperationID, w, func() ([]byte, error) {
		if out.WakeSpec, err = asRecord(wakeSpecToResponse(w), &hivev1.WakeSpec{}); err != nil {
			return nil, err
		}
		return wire.Marshal(out)
	})
	if err != nil {
		return nil, err
	}
	finished = true
	auditDelegated(d, call, agent.ID, false, "drives", len(drives), "node_id", w.NodeID, "cores", w.Cores, "memory_gib", w.MemoryGiB, "shares", w.Shares)
	return op.Response, nil
}

// createDrive creates a reserved drive with its key, or finds the one that an
// earlier call created. refused is set when Nexus created nothing.
func (p *provisioner) createDrive(ctx context.Context, opID string, d *domain.ProvisionedDrive) (refused bool, err error) {
	if d.State != domain.DriveReserved {
		return false, nil
	}
	client, err := p.drives(d.NodeURL)
	if err != nil {
		log.Error("provision drive: node can't be used", "err", err)
		return true, refuse(codeUnavailable, "The Nexus node can't be used.")
	}
	res, err := client.CreateDrive(ctx, &nexusv1.CreateDriveRequest{
		Name: d.Name, Size: d.Size, MountPath: d.MountPath, Tags: []string{domain.WakeSpecAgentTag}, IdempotencyKey: d.ChildKey,
	})
	if err != nil {
		log.Warn("provision drive", "agent_id", d.AgentID, "role", d.Role, "operation_id", opID, "err", err)
		code, ok := nexus.Refused(err)
		switch {
		case !ok:
			return false, refuseOperation(codeUnknown, opID, "Nexus's answer is not known. Repeat the call with the same key.")
		case code == codeNameTaken || code == codeLimit || code == codeUnavailable:
			return true, refuse(code, "Nexus refused drive %s.", d.Role)
		}
		return true, refuse(codeUnavailable, "Nexus refused drive %s.", d.Role)
	}
	d.DriveID, d.CreateRevision, d.State = res.GetDrive().GetId(), res.GetRevision(), domain.DriveCreated
	if err := p.store.RecordProvisionedDrive(ctx, *d); err != nil {
		log.Error("record provisioned drive", "agent_id", d.AgentID, "role", d.Role, "err", err)
		return false, refuseOperation(codeUnknown, opID, "The drive was not recorded. Repeat the call with the same key.")
	}
	return false, nil
}

// release ends this call's hold on an unfinished operation, so that the next
// call with the same key goes on with it.
func (p *provisioner) release(opID string, forget bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.store.ReleaseProvisioning(ctx, opID, forget); err != nil {
		log.Warn("release provisioning operation (its lease ends by itself)", "operation_id", opID, "err", err)
	}
}

// cleanupDrives removes the drives of a fenced agent that nobody used, and
// returns the others. An unknown outcome is an error: the call is repeated.
func (p *provisioner) cleanupDrives(ctx context.Context, opID, key string, drives []domain.ProvisionedDrive) ([]*commonv1.RetainedResource, error) {
	var retained []*commonv1.RetainedResource
	for _, d := range drives {
		if d.State == domain.DriveReserved {
			// It isn't known whether Nexus created it, and asking would
			// create it.
			d.State, d.RetainedReason = domain.DriveRetained, commonv1.RetentionReason_RETENTION_REASON_OUTCOME_UNKNOWN.String()
			if err := p.store.RecordProvisionedDrive(ctx, d); err != nil {
				return nil, err
			}
		}
		if d.State == domain.DriveCreated {
			reason, err := p.deleteDrive(ctx, opID, childKey(key, d.Role), d)
			if err != nil {
				return nil, err
			}
			d.State = domain.DriveRemoved
			if reason != commonv1.RetentionReason_RETENTION_REASON_UNSPECIFIED {
				d.State, d.RetainedReason = domain.DriveRetained, reason.String()
			}
			if err := p.store.RecordProvisionedDrive(ctx, d); err != nil {
				return nil, err
			}
		}
		if d.State == domain.DriveRetained {
			retained = append(retained, &commonv1.RetainedResource{
				Service: "nexus", Kind: "drive", Id: d.DriveID, Name: d.Name, CreateRevision: d.CreateRevision,
				Reason: commonv1.RetentionReason(commonv1.RetentionReason_value[d.RetainedReason]),
				Detail: "The " + d.Role + " drive of agent " + d.AgentID + " was kept.",
			})
		}
	}
	return retained, nil
}

// deleteDrive returns why Nexus kept the drive, or UNSPECIFIED when it is
// gone.
func (p *provisioner) deleteDrive(ctx context.Context, opID, key string, d domain.ProvisionedDrive) (commonv1.RetentionReason, error) {
	unknown := refuseOperation(codeUnknown, opID, "It is not known whether the drives were removed. Repeat the call with the same key.")
	if p.drives == nil {
		return 0, unknown
	}
	client, err := p.drives(d.NodeURL)
	if err != nil {
		return 0, unknown
	}
	_, err = client.ConditionalDeleteDrive(ctx, &nexusv1.ConditionalDeleteDriveRequest{
		IdempotencyKey: key, DriveId: d.DriveID, ExpectedIdempotencyKey: d.ChildKey, ExpectedRevision: d.CreateRevision,
	})
	if err == nil {
		return commonv1.RetentionReason_RETENTION_REASON_UNSPECIFIED, nil
	}
	log.Warn("remove provisioned drive", "agent_id", d.AgentID, "role", d.Role, "operation_id", opID, "err", err)
	code, ok := nexus.Refused(err)
	if !ok {
		return 0, unknown
	}
	var ae *nexus.APIError
	switch {
	case code == codeInUse:
		return commonv1.RetentionReason_RETENTION_REASON_IN_USE, nil
	case code == codeChanged:
		return commonv1.RetentionReason_RETENTION_REASON_CHANGED, nil
	case code == codeDenied:
		return commonv1.RetentionReason_RETENTION_REASON_NOT_AUTHORIZED, nil
	case errors.As(err, &ae) && (ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed):
		// An older Nexus: never fall back to an unconditional delete.
		return commonv1.RetentionReason_RETENTION_REASON_CLEANUP_UNSUPPORTED, nil
	case errors.As(err, &ae) && (ae.Status == http.StatusForbidden || ae.Status == http.StatusUnauthorized):
		return commonv1.RetentionReason_RETENTION_REASON_NOT_AUTHORIZED, nil
	}
	return commonv1.RetentionReason_RETENTION_REASON_OUTCOME_UNKNOWN, nil
}
