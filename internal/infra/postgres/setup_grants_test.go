// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause) between
// internal/infra/sqlite and internal/infra/postgres.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

// The vectors are contract-tests/delegation_opt_in_v1.json of Proto v0.173.0.
const setupGrantVectorFile = "../../domain/testdata/delegation_opt_in_v1.json"

type (
	vecRequest struct {
		IdempotencyKey   string   `json:"idempotency_key"`
		ServicePrincipal string   `json:"service_principal"`
		Operations       []string `json:"operations"`
		BaseRevision     *int64   `json:"base_revision,string"`
		Operation        string   `json:"operation"`
		TeamID           string   `json:"team_id"`
		TeamIDs          []string `json:"team_ids"`
		AllTeams         bool     `json:"all_teams"`
		IncludeRevoked   bool     `json:"include_revoked"`
	}
	vecRead struct {
		Directory   string `json:"directory"`
		Seq         *int64 `json:"seq,string"`
		Checkpoint  string `json:"checkpoint"`
		NotFound    bool   `json:"not_found"`
		Unavailable bool   `json:"unavailable"`
	}
	vecStep struct {
		Do           string          `json:"do"`
		Request      json.RawMessage `json:"request"`
		Hive         []vecRead       `json:"hive"`
		BeforeCommit []vecStep       `json:"before_commit"`
		CommitFails  bool            `json:"commit_fails"`
		PolicyAdmin  *bool           `json:"policy_admin"`
		Caller       string          `json:"caller"`
		Principal    string          `json:"service_principal"`
		Operation    string          `json:"operation"`
		TeamID       string          `json:"team_id"`
		ProjectID    string          `json:"project_id"`
		ActorAllowed *bool           `json:"actor_allowed"`
		Answer       struct {
			Status   int    `json:"status"`
			Code     string `json:"code"`
			Body     any    `json:"body"`
			Rules    any    `json:"rules"`
			Revision string `json:"revision"`
		} `json:"answer"`
	}
	vecDirectory struct {
		Epoch     string `json:"directory_epoch"`
		Watermark *int64 `json:"team_creation_watermark,string"`
		Digest    string `json:"team_creation_digest"`
		Teams     []struct {
			ID       string `json:"id"`
			Seq      int64  `json:"created_seq,string"`
			Digest   string `json:"creation_history_digest"`
			Projects []struct {
				ID string `json:"id"`
			} `json:"projects"`
		} `json:"teams"`
	}
	vecCheckpoint struct {
		Epoch           string `json:"directory_epoch"`
		Watermark       *int64 `json:"team_creation_watermark,string"`
		Seq             int64  `json:"seq,string"`
		Digest          string `json:"history_digest"`
		WatermarkDigest string `json:"team_creation_digest"`
	}
	vecManual   = domain.SetupGrantKey
	vecScenario struct {
		ID       string `json:"id"`
		Receiver string `json:"receiver"`
		Cache    string `json:"cache"`
		Manual   []struct {
			Principal string `json:"service_principal"`
			Operation string `json:"operation"`
			TeamID    string `json:"team_id"`
		} `json:"manual"`
		Steps []vecStep `json:"steps"`
	}
	vecFile struct {
		Operations      map[string][]string      `json:"operations"`
		NeverOperations []string                 `json:"never_operations"`
		Directories     map[string]vecDirectory  `json:"directories"`
		Checkpoints     map[string]vecCheckpoint `json:"checkpoints"`
		Scenarios       []vecScenario            `json:"scenarios"`
	}
)

func loadSetupVectors(t *testing.T) vecFile {
	t.Helper()
	raw, err := os.ReadFile(setupGrantVectorFile)
	mustDo(t, err)
	var v vecFile
	mustDo(t, json.Unmarshal(raw, &v))
	return v
}

func watermarkOf(n *int64) int64 {
	if n == nil {
		return -1
	}
	return *n
}

// vecReceiver runs a scenario on Hive's rules, grants and proof. What a receiver
// other than Hive does by itself (its cached directory, and 503 for a team it
// doesn't know) is played by the test, as are permissions given by hand, which
// Hive keeps in its policy.
type vecReceiver struct {
	t        *testing.T
	s        *Store
	v        vecFile
	scenario vecScenario
	cache    vecDirectory
	manual   map[vecManual]bool
	reads    []vecRead
}

var (
	errVecDenied  = errors.New("refused by the receiver")
	errVecMissing = errors.New("the team or project isn't known")
)

func (r *vecReceiver) next() vecRead {
	r.t.Helper()
	if len(r.reads) == 0 {
		r.t.Fatal("unexpected read of the history")
	}
	out := r.reads[0]
	r.reads = r.reads[1:]
	return out
}

func (r *vecReceiver) readDirectory() error {
	n := r.next()
	if n.Seq != nil {
		r.t.Fatalf("read the directory, want checkpoint %d", *n.Seq)
	}
	if n.Unavailable {
		return domain.ErrSetupHistoryUnavailable
	}
	d, ok := r.v.Directories[n.Directory]
	if !ok {
		r.t.Fatalf("no directory %q", n.Directory)
	}
	r.cache = d
	return nil
}

// admit checks the team, project and person of a call against the cache.
func (r *vecReceiver) admit(s vecStep) error {
	team, project, elsewhere := false, s.ProjectID == "", false
	for _, d := range r.cache.Teams {
		team = team || d.ID == s.TeamID
		for _, p := range d.Projects {
			if p.ID == s.ProjectID {
				project = true
				elsewhere = elsewhere || d.ID != s.TeamID
			}
		}
	}
	if !team || !project {
		return errVecMissing
	}
	if elsewhere || (s.ActorAllowed != nil && !*s.ActorAllowed) {
		return errVecDenied
	}
	return nil
}

// vecHistory is the domain.SetupHistory of one call.
type vecHistory struct {
	r     *vecReceiver
	step  vecStep
	fresh bool
}

func (h *vecHistory) Directory(context.Context) (*domain.SetupHistoryDirectory, error) {
	if !h.fresh {
		if err := h.r.readDirectory(); err != nil {
			return nil, err
		}
		if err := h.r.admit(h.step); err != nil {
			return nil, err
		}
	}
	h.fresh = false
	d := h.r.cache
	out := &domain.SetupHistoryDirectory{Epoch: d.Epoch, Watermark: watermarkOf(d.Watermark), Digest: d.Digest}
	for _, t := range d.Teams {
		out.Teams = append(out.Teams, domain.SetupHistoryTeam{ID: t.ID, Seq: t.Seq, Digest: t.Digest})
	}
	return out, nil
}

func (h *vecHistory) Checkpoint(_ context.Context, seq int64) (*domain.TeamCreationCheckpoint, error) {
	n := h.r.next()
	if n.Seq == nil || *n.Seq != seq {
		h.r.t.Fatalf("read checkpoint %d, want %+v", seq, n)
	}
	if n.NotFound {
		return nil, domain.ErrNotFound
	}
	if n.Unavailable {
		return nil, domain.ErrSetupHistoryUnavailable
	}
	c, ok := h.r.v.Checkpoints[n.Checkpoint]
	if !ok {
		h.r.t.Fatalf("no checkpoint %q", n.Checkpoint)
	}
	return &domain.TeamCreationCheckpoint{
		Epoch: c.Epoch, Watermark: watermarkOf(c.Watermark), WatermarkDigest: c.WatermarkDigest, Seq: c.Seq, Digest: c.Digest,
	}, nil
}

func (r *vecReceiver) call(s vecStep) error {
	ctx, k := context.Background(), domain.SetupGrantKey{ServicePrincipal: s.Caller, Operation: s.Operation, TeamID: s.TeamID}
	path, err := r.s.HasSetupGrantPath(ctx, k.ServicePrincipal, k.Operation)
	mustDo(r.t, err)
	for m := range r.manual {
		path = path || (m.ServicePrincipal == s.Caller && m.Operation == s.Operation)
	}
	if !path {
		return domain.ErrDelegationDenied
	}
	fresh := false
	if r.scenario.Receiver == "hive" || errors.Is(r.admit(s), errVecMissing) {
		if err := r.readDirectory(); err != nil {
			return err
		}
		fresh = true
	}
	if err := r.admit(s); err != nil {
		return err
	}
	if r.manual[k] {
		return nil
	}
	rule, err := openSetupRule(ctx, r.s.db, k)
	if err != nil || rule == nil {
		return err
	}
	proof, err := domain.ProveSetupGrant(ctx, &vecHistory{r, s, fresh}, rule.Cutoff, k.TeamID)
	if err != nil {
		return err
	}
	r.run(s.BeforeCommit)
	var denied bool
	mustDo(r.t, r.s.withSetupGrantsTx(ctx, true, func(tx *sql.Tx, rev int64) (err error) {
		_, denied, err = settleSetupGrant(ctx, tx, rev, k, rule.Cutoff, proof)
		return err
	}))
	if denied {
		return domain.ErrDelegationDenied
	}
	return nil
}

// setTip makes the directory of the store end where the next read says. Without
// one, the end is missing, so that a read that isn't expected fails.
func (r *vecReceiver) setTip() {
	var d vecDirectory
	if len(r.reads) > 0 {
		if n := r.next(); !n.Unavailable {
			d = r.v.Directories[n.Directory]
		}
	}
	_, err := r.s.pool.Exec(policySQL("UPDATE directory_meta SET epoch = ?, team_creation_seq = ?, team_creation_digest = ? WHERE id = 1"),
		d.Epoch, watermarkOf(d.Watermark), d.Digest)
	mustDo(r.t, err)
}

func vecRules(rules []domain.SetupGrantRule) []any {
	out := []any{}
	for _, r := range rules {
		m := map[string]any{
			"service_principal": r.ServicePrincipal, "operation": r.Operation, "state": "SETUP_GRANT_RULE_STATE_" + string(r.State),
			"cutoff":   map[string]any{"directory_epoch": r.Cutoff.Epoch, "opt_in_after_seq": strconv.FormatInt(r.Cutoff.AfterSeq, 10), "cutoff_digest": r.Cutoff.Digest},
			"revision": strconv.FormatInt(r.Revision, 10),
		}
		if r.Suspension != "" {
			m["suspension_reason"] = "SETUP_GRANT_SUSPENSION_REASON_" + string(r.Suspension)
		}
		if r.ActiveGrants > 0 {
			m["active_grant_count"] = float64(r.ActiveGrants)
		}
		out = append(out, m)
	}
	return out
}

func vecGrant(g domain.SetupGrant) any {
	state := "ACTIVE"
	if g.Revoked {
		state = "REVOKED"
	}
	return map[string]any{
		"service_principal": g.ServicePrincipal, "operation": g.Operation, "team_id": g.TeamID,
		"state": "SETUP_GRANT_STATE_" + state, "rule_revision": strconv.FormatInt(g.RuleRevision, 10),
	}
}

// list leaves out an empty list, as ProtoJSON does.
func vecList(name string, list []any, more map[string]any) map[string]any {
	if len(list) > 0 {
		more[name] = list
	}
	return more
}

func (r *vecReceiver) change(s vecStep, q vecRequest) (any, error) {
	ctx := context.Background()
	var hash map[string]any
	mustDo(r.t, json.Unmarshal(s.Request, &hash))
	c := domain.SetupGrantChange{
		Caller: "user:root", IdempotencyKey: q.IdempotencyKey, RequestHash: s.Do + fmt.Sprint(hash), ServicePrincipal: q.ServicePrincipal,
		Operations: q.Operations, BaseRevision: q.BaseRevision, By: domain.SetupGrantActor{ID: "root", Kind: "user"},
	}
	encode := func(rules []domain.SetupGrantRule, revision int64) ([]byte, error) {
		if s.CommitFails {
			return nil, errors.New("commit fails")
		}
		body := map[string]any{}
		if revision != 0 {
			body["revision"] = strconv.FormatInt(revision, 10)
		}
		return json.Marshal(vecList("rules", vecRules(rules), body))
	}
	run := r.s.DisableSetupGrants
	if s.Do == "enable" {
		// The store reads the cutoff in its transaction, so what happens before
		// the commit happens before that read.
		r.run(s.BeforeCommit)
		r.setTip()
		run = r.s.EnableSetupGrants
	}
	raw, _, err := run(ctx, c, encode)
	if err != nil {
		return nil, err
	}
	var body any
	return body, errors.Join(json.Unmarshal(raw, &body), nil)
}

func (r *vecReceiver) names(q vecRequest) error {
	return errors.Join(domain.CheckSetupName("service_principal", q.ServicePrincipal),
		domain.CheckSetupOperations(r.v.Operations[r.scenario.Receiver], q.Operations))
}

func (r *vecReceiver) answer(s vecStep) (any, error) {
	ctx, by := context.Background(), domain.SetupGrantActor{ID: "root", Kind: "user"}
	var q vecRequest
	if s.Request != nil {
		mustDo(r.t, json.Unmarshal(s.Request, &q))
	}
	switch s.Do {
	case "enable", "disable":
		// The checks of rest_setup_grants.go, which has its own tests.
		if s.PolicyAdmin != nil && !*s.PolicyAdmin {
			return nil, domain.ErrPermissionDenied
		}
		if q.IdempotencyKey == "" || (s.Do == "enable" && q.BaseRevision == nil) {
			return nil, domain.ErrInvalidSetupGrant
		}
		if err := r.names(q); err != nil {
			return nil, err
		}
		body, err := r.change(s, q)
		return body, err
	case "revoke":
		g, _, err := r.s.RevokeSetupGrant(ctx, domain.SetupGrantKey{ServicePrincipal: q.ServicePrincipal, Operation: q.Operation, TeamID: q.TeamID}, by)
		if err != nil {
			return nil, err
		}
		return map[string]any{"grant": vecGrant(*g)}, nil
	case "bulk_revoke":
		if err := r.names(q); err != nil {
			return nil, err
		}
		n, err := r.s.BulkRevokeSetupGrants(ctx, q.ServicePrincipal, q.Operations, q.TeamIDs, q.AllTeams, by)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return map[string]any{}, nil
		}
		return map[string]any{"revoked_count": float64(n)}, nil
	case "list_grants":
		grants, err := r.s.ListSetupGrants(ctx, domain.SetupGrantFilter{
			SetupGrantKey:  domain.SetupGrantKey{ServicePrincipal: q.ServicePrincipal, Operation: q.Operation, TeamID: q.TeamID},
			IncludeRevoked: q.IncludeRevoked, Limit: 100,
		})
		var out []any
		for _, g := range grants {
			out = append(out, vecGrant(g))
		}
		return vecList("grants", out, map[string]any{}), err
	case "call":
		if s.TeamID == "" {
			return nil, domain.ErrInvalidSetupGrant
		}
		return nil, r.call(s)
	}
	r.t.Fatalf("unknown step %q", s.Do)
	return nil, nil
}

func (r *vecReceiver) status(s vecStep, err error) (int, string) {
	const code = "PROVISIONING_ERROR_CODE_"
	switch {
	case err == nil:
		return 200, ""
	case errors.Is(err, domain.ErrInvalidSetupGrant):
		if s.Do == "call" {
			return 400, code + "INVALID_CONTEXT"
		}
		return 400, ""
	case errors.Is(err, domain.ErrPermissionDenied):
		return 403, ""
	case errors.Is(err, errVecMissing) && r.scenario.Receiver != "hive", errors.Is(err, domain.ErrSetupHistoryUnavailable):
		return 503, code + "UNAVAILABLE"
	case errors.Is(err, errVecMissing), errors.Is(err, errVecDenied), errors.Is(err, domain.ErrDelegationDenied):
		return 403, code + "DELEGATION_DENIED"
	case errors.Is(err, domain.ErrNotFound):
		return 404, ""
	case errors.Is(err, domain.ErrSetupRulesStale):
		return 409, code + "POLICY_REVISION_STALE"
	case errors.Is(err, domain.ErrIdempotencyConflict):
		return 409, code + "IDEMPOTENCY_CONFLICT"
	}
	return 500, ""
}

func (r *vecReceiver) run(steps []vecStep) {
	r.t.Helper()
	outer := r.reads
	defer func() { r.reads = outer }()
	for i, s := range steps {
		where := fmt.Sprintf("step %d (%s %s)", i+1, s.Do, s.TeamID)
		r.reads = s.Hive
		switch s.Do {
		case "grant_by_hand":
			r.manual[vecManual{ServicePrincipal: s.Principal, Operation: s.Operation, TeamID: s.TeamID}] = true
			continue
		case "restart":
			// The store keeps nothing in memory. The daemon's
			// TestDisableAutoSetupKeepsIssuedGrants opens it again.
			continue
		case "list_rules":
			rules, revision, err := r.s.ListSetupGrantRules(context.Background())
			mustDo(r.t, err)
			if got := vecRules(rules); !sameSet(got, s.Answer.Rules) || strconv.FormatInt(revision, 10) != s.Answer.Revision {
				r.t.Errorf("%s: revision %d, rules\n got %v\nwant %s %v", where, revision, got, s.Answer.Revision, s.Answer.Rules)
			}
			continue
		}
		body, err := r.answer(s)
		if status, code := r.status(s, err); status != s.Answer.Status || code != s.Answer.Code {
			r.t.Errorf("%s: answer %d %s (%v), want %d %s", where, status, code, err, s.Answer.Status, s.Answer.Code)
		} else if s.Answer.Body != nil && !reflect.DeepEqual(body, s.Answer.Body) {
			r.t.Errorf("%s:\n got %v\nwant %v", where, body, s.Answer.Body)
		}
		if len(r.reads) != 0 {
			r.t.Errorf("%s: %d reads of the history are missing", where, len(r.reads))
		}
	}
}

// sameSet compares lists without their order.
func sameSet(a, b any) bool {
	list := func(v any) []string {
		var out []string
		for _, x := range v.([]any) {
			raw, _ := json.Marshal(x)
			out = append(out, string(raw))
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(list(a), list(b))
}

// TestSetupGrantContractVectors runs every scenario of the shared contract on
// Hive's proof, rules and grants.
func TestSetupGrantContractVectors(t *testing.T) {
	v := loadSetupVectors(t)
	if !slices.Equal(v.Operations["hive"], domain.SetupGrantOperations()) {
		t.Errorf("operations %q, want %q", domain.SetupGrantOperations(), v.Operations["hive"])
	}
	for _, op := range v.NeverOperations {
		if domain.CheckSetupOperations(domain.SetupGrantOperations(), []string{op}) == nil {
			t.Errorf("operation %q is accepted", op)
		}
	}
	s := openPolicyTestStore(t)
	ran := map[string]bool{}
	for _, sc := range v.Scenarios {
		ran[sc.ID] = true
		t.Run(sc.ID, func(t *testing.T) {
			for _, q := range []string{"DELETE FROM setup_grants", "DELETE FROM setup_grant_rules", "DELETE FROM setup_grant_requests", "UPDATE setup_grants_meta SET revision = 0"} {
				_, err := s.pool.Exec(q)
				mustDo(t, err)
			}
			r := &vecReceiver{t: t, s: s, v: v, scenario: sc, cache: v.Directories[sc.Cache], manual: map[vecManual]bool{}}
			for _, m := range sc.Manual {
				r.manual[vecManual{ServicePrincipal: m.Principal, Operation: m.Operation, TeamID: m.TeamID}] = true
			}
			r.run(sc.Steps)
		})
	}
	for _, id := range []string{
		"second-directory-behind-checkpoint", "second-directory-other-tip-than-checkpoint", "disable-keeps-issued-grants",
		"disable-keeps-issued-grants-until-bulk-revoke", "unknown-team-in-hive", "revoke-wins-over-replay",
	} {
		if !ran[id] {
			t.Errorf("no scenario %s", id)
		}
	}
	if len(ran) != 42 {
		t.Errorf("%d scenarios, want 42", len(ran))
	}
}

const vecService = "service-flow"

// setupFixture has team tm_1 and an enabled rule for each of ops.
func setupFixture(t *testing.T, ops ...string) *Store {
	t.Helper()
	s := openPolicyTestStore(t)
	mustDo(t, s.CreateTeam(context.Background(), &domain.Team{ID: "tm_1", Name: "one"}))
	setSetupRules(t, s, true, ops...)
	return s
}

func setSetupRules(t *testing.T, s *Store, on bool, ops ...string) {
	t.Helper()
	_, rev, err := s.ListSetupGrantRules(context.Background())
	mustDo(t, err)
	run := s.DisableSetupGrants
	if on {
		run = s.EnableSetupGrants
	}
	_, _, err = run(context.Background(), domain.SetupGrantChange{
		Caller: "user:root", IdempotencyKey: fmt.Sprintf("k-%d-%t", rev, on), RequestHash: "h", ServicePrincipal: vecService, Operations: ops, BaseRevision: &rev,
	}, func([]domain.SetupGrantRule, int64) ([]byte, error) { return []byte("{}"), nil })
	mustDo(t, err)
}

func setupKey(team string) domain.SetupGrantKey {
	return domain.SetupGrantKey{ServicePrincipal: vecService, Operation: domain.SetupOpProjectCreate, TeamID: team}
}

func expectIssue(t *testing.T, s *Store, team string, want error) domain.SetupGrantOutcome {
	t.Helper()
	out, err := s.IssueSetupGrant(context.Background(), setupKey(team))
	if !errors.Is(err, want) {
		t.Errorf("issue for %s: %v, want %v", team, err, want)
	}
	return out
}

func onlySetupRule(t *testing.T, s *Store) domain.SetupGrantRule {
	t.Helper()
	rules, _, err := s.ListSetupGrantRules(context.Background())
	mustDo(t, err)
	if len(rules) != 1 {
		t.Fatalf("%d rules", len(rules))
	}
	return rules[0]
}

// TestAutoSetupHistoryMismatchSuspendsRule: when the team history isn't the one
// of the opt-in any more, the rule is suspended, its cutoff stays, and grants
// that were issued keep working.
func TestAutoSetupHistoryMismatchSuspendsRule(t *testing.T) {
	for name, c := range map[string]struct {
		change string
		want   domain.SetupGrantSuspension
	}{
		"epoch":     {"UPDATE directory_meta SET epoch = 'another-database'", domain.SetupEpochChanged},
		"watermark": {"UPDATE directory_meta SET team_creation_seq = 0", domain.SetupHistoryRegressed},
		"digest":    {"UPDATE teams SET creation_history_digest = 'other' WHERE id = 'tm_1'", domain.SetupHistoryMismatch},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := setupFixture(t, domain.SetupOpProjectCreate)
			before := onlySetupRule(t, s)
			mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_2", Name: "two"}), s.CreateTeam(ctx, &domain.Team{ID: "tm_3", Name: "three"}))
			if out := expectIssue(t, s, "tm_2", nil); !out.Issued {
				t.Error("no grant was issued")
			}
			_, err := s.pool.Exec(c.change)
			mustDo(t, err)
			if name == "watermark" {
				// A restored database has no later teams either.
				_, err := s.pool.Exec("UPDATE teams SET created_seq = NULL WHERE id = 'none'")
				mustDo(t, err)
				_, err = s.pool.Exec("DELETE FROM teams WHERE id <> 'tm_3'")
				mustDo(t, err)
				_, err = s.pool.Exec("UPDATE teams SET created_seq = 0")
				mustDo(t, err)
			}
			if out := expectIssue(t, s, "tm_3", domain.ErrDelegationDenied); out.Suspended != c.want {
				t.Errorf("suspended for %q, want %q", out.Suspended, c.want)
			}
			expectIssue(t, s, "tm_2", nil)
			for range 2 {
				r := onlySetupRule(t, s)
				if r.State != domain.SetupRuleSuspended || r.Suspension != c.want || r.Cutoff != before.Cutoff || r.Revision != before.Revision+1 || r.ActiveGrants != 1 {
					t.Errorf("rule %+v, want it suspended with the cutoff %+v", r, before.Cutoff)
				}
				expectIssue(t, s, "tm_3", domain.ErrDelegationDenied)
			}
		})
	}
}

// TestTeamMissingOnGrantRetry: a team that was deleted since the first check
// gets no grant, and that isn't the rule's fault.
func TestTeamMissingOnGrantRetry(t *testing.T) {
	ctx := context.Background()
	s := setupFixture(t, domain.SetupOpProjectCreate)
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_2", Name: "two"}), s.DeleteTeam(ctx, "tm_2", domain.SystemActor))
	for _, team := range []string{"tm_2", "tm_unknown", "*", "tm_?"} {
		if out := expectIssue(t, s, team, domain.ErrDelegationDenied); out != (domain.SetupGrantOutcome{}) {
			t.Errorf("%s: %+v", team, out)
		}
	}
	// Not even when the history is broken too.
	_, err := s.pool.Exec("UPDATE directory_meta SET epoch = 'another-database'")
	mustDo(t, err)
	expectIssue(t, s, "tm_2", domain.ErrDelegationDenied)
	if r := onlySetupRule(t, s); r.State != domain.SetupRuleEnabled || r.ActiveGrants != 0 {
		t.Errorf("rule %+v, want it enabled without grants", r)
	}
}

// A deleted team at the cutoff keeps its place in the history, and an older team
// never gets a grant.
func TestSetupGrantDeletedBoundary(t *testing.T) {
	ctx := context.Background()
	s := setupFixture(t, domain.SetupOpAgentCreate)
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_2", Name: "two"}))
	setSetupRules(t, s, true, domain.SetupOpProjectCreate)
	mustDo(t, s.DeleteTeam(ctx, "tm_2", domain.SystemActor), s.CreateTeam(ctx, &domain.Team{ID: "tm_3", Name: "three"}))
	expectIssue(t, s, "tm_1", domain.ErrDelegationDenied)
	if out := expectIssue(t, s, "tm_3", nil); !out.Issued {
		t.Error("no grant was issued")
	}
	rules, _, err := s.ListSetupGrantRules(ctx)
	mustDo(t, err)
	if rules[0].Cutoff.AfterSeq != 1 || rules[1].Cutoff.AfterSeq != 2 {
		t.Errorf("cutoffs %+v and %+v: adding an operation must not move the first one", rules[0].Cutoff, rules[1].Cutoff)
	}
}

// A revoked grant stays revoked, also when its rule is removed and made again.
func TestSetupGrantTombstoneSurvivesRule(t *testing.T) {
	ctx := context.Background()
	s := setupFixture(t, domain.SetupOpProjectCreate)
	mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_2", Name: "two"}))
	expectIssue(t, s, "tm_2", nil)
	_, changed, err := s.RevokeSetupGrant(ctx, setupKey("tm_2"), domain.SetupGrantActor{ID: "root"})
	mustDo(t, err)
	if _, again, err := s.RevokeSetupGrant(ctx, setupKey("tm_2"), domain.SetupGrantActor{ID: "other"}); err != nil || again || !changed {
		t.Errorf("revoked %t, and again %t, %v", changed, again, err)
	}
	expectIssue(t, s, "tm_2", domain.ErrDelegationDenied)
	_, err = s.pool.Exec("DELETE FROM setup_grant_rules")
	mustDo(t, err)
	setSetupRules(t, s, true, domain.SetupOpProjectCreate)
	// Even if the team were newer than the new cutoff.
	_, err = s.pool.Exec("UPDATE setup_grant_rules SET opt_in_after_seq = 1, cutoff_digest = (SELECT creation_history_digest FROM teams WHERE id = 'tm_1')")
	mustDo(t, err)
	expectIssue(t, s, "tm_2", domain.ErrDelegationDenied)
	if _, _, err := s.RevokeSetupGrant(ctx, setupKey("tm_1"), domain.SetupGrantActor{}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoke a grant that never was: %v", err)
	}
}

// Issuing, disabling and revoking at the same time: whatever order they take, no
// grant is active after both the rule was disabled and all grants were revoked.
func TestSetupGrantIssueRace(t *testing.T) {
	ctx := context.Background()
	s := setupFixture(t, domain.SetupOpProjectCreate)
	const teams = 8
	for i := range teams {
		mustDo(t, s.CreateTeam(ctx, &domain.Team{ID: fmt.Sprintf("tm_n%d", i), Name: fmt.Sprintf("n%d", i)}))
	}
	var wg sync.WaitGroup
	for i := range 3 * teams {
		wg.Go(func() {
			if _, err := s.IssueSetupGrant(ctx, setupKey(fmt.Sprintf("tm_n%d", i%teams))); err != nil && !errors.Is(err, domain.ErrDelegationDenied) {
				t.Errorf("issue: %v", err)
			}
		})
	}
	wg.Go(func() { mustDoErr(t, s.CreateTeam(ctx, &domain.Team{ID: "tm_late", Name: "late"})) })
	wg.Go(func() {
		_, _, err := s.DisableSetupGrants(ctx, domain.SetupGrantChange{
			Caller: "user:root", IdempotencyKey: "off", ServicePrincipal: vecService, Operations: []string{domain.SetupOpProjectCreate},
		}, func([]domain.SetupGrantRule, int64) ([]byte, error) { return []byte("{}"), nil })
		mustDoErr(t, err)
		_, err = s.BulkRevokeSetupGrants(ctx, vecService, []string{domain.SetupOpProjectCreate}, nil, true, domain.SetupGrantActor{ID: "root"})
		mustDoErr(t, err)
	})
	wg.Wait()
	if r := onlySetupRule(t, s); r.State != domain.SetupRuleDisabled || r.ActiveGrants != 0 {
		t.Errorf("rule %+v, want it disabled without active grants", r)
	}
}

func mustDoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Error(err)
	}
}
