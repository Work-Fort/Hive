// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Setup grants for newly created teams (workfort.common.v1
// delegation_opt_in.proto). An administrator opts in once for a calling service
// and an operation; Hive then issues the permission for teams created later.

// The operations that can be opted in to. Each belongs to one route; none
// implies another.
const (
	SetupOpPreview        = "provisioning:delegate_preview"
	SetupOpProjectCreate  = "provisioning:delegate_project_create"
	SetupOpRoleCreate     = "provisioning:delegate_role_create"
	SetupOpAgentCreate    = "provisioning:delegate_agent_create"
	SetupOpAgentRuntime   = "provisioning:delegate_agent_runtime"
	SetupOpAgentCleanup   = "provisioning:delegate_agent_cleanup"
	SetupOpProjectCleanup = "provisioning:delegate_project_cleanup"
)

// SetupGrantOperations returns all of them, in the order of the contract.
func SetupGrantOperations() []string {
	return []string{
		SetupOpPreview, SetupOpProjectCreate, SetupOpRoleCreate, SetupOpAgentCreate,
		SetupOpAgentRuntime, SetupOpAgentCleanup, SetupOpProjectCleanup,
	}
}

var (
	// ErrInvalidSetupGrant: a name is empty, a pattern or unknown.
	ErrInvalidSetupGrant = errors.New("invalid setup grant request")
	// ErrSetupRulesStale: the rules changed since the revision that the
	// administrator saw.
	ErrSetupRulesStale = errors.New("the setup grant rules changed")
	// ErrSetupHistoryUnavailable: the team creation history can't be read now.
	ErrSetupHistoryUnavailable = errors.New("the team creation history can't be read")
)

// maxSetupName is the longest service principal or team ID.
const maxSetupName = 256

// CheckSetupName accepts one exact name: no pattern, group or typed principal.
func CheckSetupName(field, name string) error {
	switch {
	case name == "":
		return fmt.Errorf("%w: %s is required", ErrInvalidSetupGrant, field)
	case len(name) > maxSetupName:
		return fmt.Errorf("%w: %s is too long", ErrInvalidSetupGrant, field)
	case strings.ContainsAny(name, `*?[]\:`) || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
		return fmt.Errorf("%w: %s must be one exact name", ErrInvalidSetupGrant, field)
	}
	return nil
}

// CheckSetupOperations accepts one or more of known, each spelled out.
func CheckSetupOperations(known, operations []string) error {
	if len(operations) == 0 {
		return fmt.Errorf("%w: operations is required", ErrInvalidSetupGrant)
	}
	for _, op := range operations {
		if !slices.Contains(known, op) {
			return fmt.Errorf("%w: unknown operation %q", ErrInvalidSetupGrant, op)
		}
	}
	return nil
}

// SetupGrantRuleState says whether a rule issues grants. Only
// SetupRuleEnabled does.
type SetupGrantRuleState string

const (
	SetupRuleEnabled   SetupGrantRuleState = "ENABLED"
	SetupRuleDisabled  SetupGrantRuleState = "DISABLED"
	SetupRuleSuspended SetupGrantRuleState = "SUSPENDED"
)

// SetupGrantSuspension says why Hive suspended a rule; "" is not suspended.
type SetupGrantSuspension string

const (
	SetupEpochChanged     SetupGrantSuspension = "EPOCH_CHANGED"
	SetupHistoryRegressed SetupGrantSuspension = "HISTORY_REGRESSED"
	SetupHistoryMismatch  SetupGrantSuspension = "HISTORY_MISMATCH"
)

// SetupGrantCutoff is the end of the team creation history at the opt-in. Only
// later teams get grants.
type SetupGrantCutoff struct {
	Epoch    string
	AfterSeq int64
	Digest   string
}

// SetupGrantActor is the administrator who made a change.
type SetupGrantActor struct{ ID, Username, Kind string }

// SetupGrantRule is the opt-in for one operation of one calling service.
type SetupGrantRule struct {
	ServicePrincipal string
	Operation        string
	State            SetupGrantRuleState
	Cutoff           SetupGrantCutoff
	Suspension       SetupGrantSuspension
	// Revision is the revision of the rules that last changed this one.
	Revision int64
	// UpdatedBy is empty when Hive suspended the rule.
	UpdatedBy SetupGrantActor
	UpdatedAt time.Time
	// ActiveGrants counts the grants that work now, whatever State is.
	ActiveGrants int64
}

// SetupGrantKey identifies a grant. TeamID is literal.
type SetupGrantKey struct{ ServicePrincipal, Operation, TeamID string }

// SetupGrant is a permission that a rule issued. Once revoked it stays so.
type SetupGrant struct {
	SetupGrantKey
	Revoked      bool
	RuleRevision int64
	IssuedAt     time.Time
	RevokedAt    time.Time
	RevokedBy    SetupGrantActor
}

// SetupGrantChange enables or disables operations of one calling service.
type SetupGrantChange struct {
	// Caller, IdempotencyKey and RequestHash identify the request for replays.
	Caller         string
	IdempotencyKey string
	RequestHash    string

	ServicePrincipal string
	Operations       []string
	// BaseRevision must be the current revision unless it is nil.
	BaseRevision *int64
	By           SetupGrantActor
}

// SetupGrantAnswer encodes the answer to a change, which is stored for replays.
type SetupGrantAnswer func(rules []SetupGrantRule, revision int64) ([]byte, error)

// SetupGrantFilter selects grants; an empty field matches everything.
type SetupGrantFilter struct {
	SetupGrantKey
	IncludeRevoked bool
	// After is the last grant of the previous page.
	After SetupGrantKey
	Limit int
}

// SetupGrantOutcome says what IssueSetupGrant changed.
type SetupGrantOutcome struct {
	Issued    bool
	Suspended SetupGrantSuspension
}

// SetupGrantStore persists the opt-in rules and the grants they issued. It
// never reads or changes the policy.
type SetupGrantStore interface {
	// ListSetupGrantRules returns every rule that was ever enabled and the
	// revision of the rules.
	ListSetupGrantRules(ctx context.Context) ([]SetupGrantRule, int64, error)
	// EnableSetupGrants turns operations on. Those that weren't on get the end
	// of the team creation history, read in the same transaction, as cutoff. A
	// replay returns the first answer. It fails with ErrSetupRulesStale,
	// ErrIdempotencyConflict or ErrSetupHistoryUnavailable.
	EnableSetupGrants(ctx context.Context, c SetupGrantChange, answer SetupGrantAnswer) (raw []byte, replayed bool, err error)
	// DisableSetupGrants turns operations off. Issued grants keep working.
	DisableSetupGrants(ctx context.Context, c SetupGrantChange, answer SetupGrantAnswer) (raw []byte, replayed bool, err error)

	// HasSetupGrantPath reports whether the caller has an active grant, on any
	// team, or an enabled rule for the operation.
	HasSetupGrantPath(ctx context.Context, servicePrincipal, operation string) (bool, error)
	// IssueSetupGrant returns nil when the grant k is active, and issues it
	// first if an enabled rule covers the team. Otherwise it fails with
	// ErrDelegationDenied, also when it suspended the rule.
	IssueSetupGrant(ctx context.Context, k SetupGrantKey) (SetupGrantOutcome, error)

	// ListSetupGrants is ordered by service principal, operation and team.
	ListSetupGrants(ctx context.Context, f SetupGrantFilter) ([]SetupGrant, error)
	// RevokeSetupGrant revokes an issued grant for good. One that was revoked
	// before is returned as it is; ErrNotFound when none was issued.
	RevokeSetupGrant(ctx context.Context, k SetupGrantKey, by SetupGrantActor) (g *SetupGrant, changed bool, err error)
	// BulkRevokeSetupGrants revokes the active grants of the operations on
	// teamIDs, or on every team with allTeams, and returns how many.
	BulkRevokeSetupGrants(ctx context.Context, servicePrincipal string, operations, teamIDs []string, allTeams bool, by SetupGrantActor) (int64, error)
}

// SetupHistoryTeam is a live team in a SetupHistoryDirectory.
type SetupHistoryTeam struct {
	ID     string
	Seq    int64
	Digest string
}

// SetupHistoryDirectory is one read of the live teams with the end of the
// creation history. A negative Watermark or an empty Epoch or Digest is missing.
type SetupHistoryDirectory struct {
	Epoch     string
	Watermark int64
	Digest    string
	Teams     []SetupHistoryTeam
}

// SetupHistory reads the team creation history.
type SetupHistory interface {
	Directory(ctx context.Context) (*SetupHistoryDirectory, error)
	Checkpoint(ctx context.Context, seq int64) (*TeamCreationCheckpoint, error)
}

// historyTip is the end of the history as one read saw it.
type historyTip struct {
	epoch     string
	watermark int64
	digest    string
}

func (d *SetupHistoryDirectory) tip() historyTip { return historyTip{d.Epoch, d.Watermark, d.Digest} }

func (t historyTip) complete() bool { return t.epoch != "" && t.watermark >= 0 && t.digest != "" }

// Cutoff is the cutoff of an opt-in made now.
func (d *SetupHistoryDirectory) Cutoff() (SetupGrantCutoff, error) {
	if !d.tip().complete() {
		return SetupGrantCutoff{}, ErrSetupHistoryUnavailable
	}
	return SetupGrantCutoff{Epoch: d.Epoch, AfterSeq: d.Watermark, Digest: d.Digest}, nil
}

// contradicts reports whether the numbers and digests can't all be true.
func (d *SetupHistoryDirectory) contradicts() bool {
	seen := make(map[int64]bool, len(d.Teams))
	for _, t := range d.Teams {
		if t.Seq == 0 {
			continue
		}
		if t.Seq < 0 || seen[t.Seq] || t.Seq > d.Watermark || (t.Seq == d.Watermark && t.Digest != "" && t.Digest != d.Digest) {
			return true
		}
		seen[t.Seq] = true
	}
	return false
}

func (d *SetupHistoryDirectory) find(match func(SetupHistoryTeam) bool) (SetupHistoryTeam, bool) {
	if i := slices.IndexFunc(d.Teams, match); i >= 0 {
		return d.Teams[i], true
	}
	return SetupHistoryTeam{}, false
}

// rewrittenSince says how a read shows that the history was changed since an
// earlier one, or "". New teams are no change.
func (t historyTip) rewrittenSince(before historyTip) SetupGrantSuspension {
	switch {
	case t.epoch != before.epoch:
		return SetupEpochChanged
	case t.watermark < before.watermark:
		return SetupHistoryRegressed
	case t.watermark == before.watermark && t.digest != before.digest:
		return SetupHistoryMismatch
	}
	return ""
}

// SetupGrantProof is the verdict of ProveSetupGrant. When neither field is set,
// the team was created after the cutoff.
type SetupGrantProof struct {
	// Suspend is set when the history isn't the one that the rule was made for.
	Suspend SetupGrantSuspension
	// Refused is set when the rule is fine but doesn't cover the team, or the
	// proof is incomplete. TeamMissing says that the team doesn't exist.
	Refused     bool
	TeamMissing bool
}

// ProveSetupGrant checks whether a rule with this cutoff covers a team
// ("Issuing a grant", steps 2 to 6). It never uses an earlier read when a later
// one contradicts it. It fails with ErrSetupHistoryUnavailable when the history
// can't be read or teams were created during both attempts.
//
// The reads may come from different snapshots; those that Hive makes of its own
// database share one.
func ProveSetupGrant(ctx context.Context, h SetupHistory, cutoff SetupGrantCutoff, teamID string) (SetupGrantProof, error) {
	var seen []historyTip
	for range 2 {
		dir, err := h.Directory(ctx)
		if err != nil {
			return SetupGrantProof{}, err
		}
		if _, ok := dir.find(func(t SetupHistoryTeam) bool { return t.ID == teamID }); !ok {
			return SetupGrantProof{Refused: true, TeamMissing: true}, nil
		}
		if dir.tip().complete() {
			for _, before := range seen {
				if why := dir.tip().rewrittenSince(before); why != "" {
					return SetupGrantProof{Suspend: why}, nil
				}
			}
		}
		proof, advanced, err := proveOnce(ctx, h, dir, cutoff, teamID)
		if err != nil || advanced == nil {
			return proof, err
		}
		seen = append(seen, dir.tip(), *advanced)
	}
	return SetupGrantProof{}, fmt.Errorf("%w: teams are being created", ErrSetupHistoryUnavailable)
}

// proveOnce checks against one directory. advanced is the end of the history at
// a checkpoint that was read after more teams were created.
func proveOnce(ctx context.Context, h SetupHistory, dir *SetupHistoryDirectory, cutoff SetupGrantCutoff, teamID string) (proof SetupGrantProof, advanced *historyTip, err error) {
	refused := SetupGrantProof{Refused: true}
	switch {
	case !dir.tip().complete() || dir.contradicts():
		return refused, nil, nil
	case dir.Epoch != cutoff.Epoch:
		return SetupGrantProof{Suspend: SetupEpochChanged}, nil, nil
	case dir.Watermark < cutoff.AfterSeq:
		return SetupGrantProof{Suspend: SetupHistoryRegressed}, nil, nil
	}
	var digest string
	boundary, live := dir.find(func(t SetupHistoryTeam) bool { return cutoff.AfterSeq > 0 && t.Seq == cutoff.AfterSeq })
	switch {
	case dir.Watermark == cutoff.AfterSeq:
		digest = dir.Digest
	case live:
		digest = boundary.Digest
	default:
		// The team at the cutoff was deleted, or there was none.
		c, err := h.Checkpoint(ctx, cutoff.AfterSeq)
		if errors.Is(err, ErrNotFound) {
			return SetupGrantProof{}, nil, fmt.Errorf("%w: no checkpoint %d", ErrSetupHistoryUnavailable, cutoff.AfterSeq)
		}
		if err != nil {
			return SetupGrantProof{}, nil, err
		}
		tip := historyTip{c.Epoch, c.Watermark, c.WatermarkDigest}
		if !tip.complete() || c.Digest == "" || c.Seq != cutoff.AfterSeq {
			return refused, nil, nil
		}
		if why := tip.rewrittenSince(dir.tip()); why != "" {
			return SetupGrantProof{Suspend: why}, nil, nil
		}
		if c.Digest == cutoff.Digest && c.Watermark > dir.Watermark {
			return SetupGrantProof{}, &tip, nil
		}
		digest = c.Digest
	}
	if digest == "" {
		return refused, nil, nil
	}
	if digest != cutoff.Digest {
		return SetupGrantProof{Suspend: SetupHistoryMismatch}, nil, nil
	}
	team, _ := dir.find(func(t SetupHistoryTeam) bool { return t.ID == teamID })
	if team.Seq <= cutoff.AfterSeq || team.Digest == "" {
		return refused, nil, nil
	}
	return SetupGrantProof{}, nil, nil
}
