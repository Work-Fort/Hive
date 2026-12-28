// SPDX-License-Identifier: Apache-2.0
package postgres

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// This file is shared verbatim between the sqlite and postgres stores.

// workerEnrollment is enrollment "wen-<name>" of attempt "att-<name>".
func workerEnrollment(name, agentID string, generation uint64) *domain.WorkerEnrollment {
	return &domain.WorkerEnrollment{
		WorkerAttempt: domain.WorkerAttempt{AttemptID: "att-" + name, AgentID: agentID, LeaseGeneration: generation, NodeID: "node-1", DriveID: "drv-" + name},
		ID:            "wen-" + name, Caller: "agent:flow", TeamID: "tm-main", NodeURL: "https://node.test", CommonName: agentID + ".test", DNSName: agentID + ".test",
	}
}

func beginWorker(t *testing.T, s *Store, name, agentID string, generation uint64) {
	t.Helper()
	if _, _, err := s.BeginWorkerEnrollment(context.Background(), guardedCall(domain.OpEnrollWorker, "begin-"+name), workerEnrollment(name, agentID, generation)); err != nil {
		t.Fatalf("begin %s: %v", name, err)
	}
}

func workerClaim(name, agentID string) domain.WorkerSigningClaim {
	now := time.Now()
	return domain.WorkerSigningClaim{
		OperationID: "op-" + name, EnrollmentID: "wen-" + name, NodeID: "node-1", AgentID: agentID, DriveID: "drv-" + name,
		CSRFingerprint: "csr-" + name, TokenHash: "token", MaxNotAfter: now.Add(time.Hour), Now: now, Lease: time.Minute,
	}
}

func issuedWorker(name string) domain.WorkerSigningResult {
	return domain.WorkerSigningResult{State: domain.SigningIssued, Certificate: &domain.IssuedCertificate{
		CertificatePEM: "pem", CAPEM: "ca", Serial: "serial-" + name, SHA256: "sha-" + name, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour),
	}}
}

// openWorkerStore has "dev" and "dev-2" in the worker pool, and "other" outside.
func openWorkerStore(t *testing.T) *Store {
	t.Helper()
	s := openPolicyTestStore(t)
	ctx := context.Background()
	workerMust(t, s.CreateTeam(ctx, &domain.Team{ID: "tm-main", Name: "main"}))
	workerMust(t, s.CreateTeam(ctx, &domain.Team{ID: "tm-2", Name: "second"}))
	for _, id := range []string{"dev", "dev-2", "other"} {
		workerMust(t, s.CreateAgent(ctx, &domain.Agent{ID: id, Name: id, TeamID: "tm-main"}))
	}
	workerMust(t, s.SetWorkerPoolEligible(ctx, "dev", true))
	workerMust(t, s.SetWorkerPoolEligible(ctx, "dev-2", true))
	return s
}

func workerMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantWorker(t *testing.T, s *Store, name string, status domain.WorkerEnrollmentStatus, revision int64) *domain.WorkerEnrollment {
	t.Helper()
	e, err := s.GetWorkerEnrollment(context.Background(), "wen-"+name)
	workerMust(t, err)
	if e.Status != status || e.Revision != revision {
		t.Fatalf("%s is %s at revision %d (%s), want %s at %d", name, e.Status, e.Revision, e.Detail, status, revision)
	}
	return e
}

// enrolledWorker begins, signs and finishes.
func enrolledWorker(t *testing.T, s *Store, name string) {
	t.Helper()
	ctx := context.Background()
	beginWorker(t, s, name, "dev", 1)
	workerMust(t, s.SetWorkerEnrollmentToken(ctx, "wen-"+name, "token", time.Now().Add(time.Hour)))
	_, _, dispatch, err := s.BeginWorkerSigning(ctx, workerClaim(name, "dev"))
	workerMust(t, err)
	if !dispatch {
		t.Fatal("nothing to sign")
	}
	_, err = s.FinishWorkerSigning(ctx, "op-"+name, issuedWorker(name))
	workerMust(t, err)
	wantWorker(t, s, name, domain.WorkerEnrolled, 2)
}

func TestWorkerPool(t *testing.T) {
	s := openWorkerStore(t)
	ctx := context.Background()
	for id, want := range map[string]bool{"dev": true, "other": false} {
		if got, err := s.WorkerPoolEligible(ctx, id); err != nil || got != want {
			t.Errorf("%s: %v %v", id, got, err)
		}
	}
	// Other changes of the agent keep it.
	workerMust(t, s.UpdateAgent(ctx, &domain.Agent{ID: "dev", Name: "dev", TeamID: "tm-main", Model: "m"}))
	if got, err := s.WorkerPoolEligible(ctx, "dev"); err != nil || !got {
		t.Errorf("after an update: %v %v", got, err)
	}
	if _, err := s.WorkerPoolEligible(ctx, "nobody"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent: %v", err)
	}
	if err := s.SetWorkerPoolEligible(ctx, "nobody", true); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown agent: %v", err)
	}
	workerMust(t, s.PutAgentWakeSpec(ctx, &domain.AgentWakeSpec{AgentID: "other", NodeURL: "http://node.test"}))
	if err := s.SetWorkerPoolEligible(ctx, "other", true); !errors.Is(err, domain.ErrDelegationDenied) {
		t.Errorf("agent with a wake spec: %v", err)
	}
	workerMust(t, s.SetWorkerPoolEligible(ctx, "other", false))
}

func TestWorkerEnrollment_AttemptsAreIsolated(t *testing.T) {
	s := openWorkerStore(t)
	ctx := context.Background()
	enrolledWorker(t, s, "a")
	enrolledWorker(t, s, "b")
	e, err := s.RetireWorkerEnrollment(ctx, guardedCall(domain.OpRetireWorker, "r"), "wen-a")
	workerMust(t, err)
	if e.Status != domain.WorkerRetiring || e.Revision != 3 || e.CertSHA256 != "sha-a" {
		t.Errorf("retiring = %+v", e)
	}
	for sha, want := range map[string]bool{"sha-a": true, "sha-b": false, "sha-x": false} {
		if got, err := s.WorkerCertificateFenced(ctx, sha); err != nil || got != want {
			t.Errorf("%s fenced: %v %v", sha, got, err)
		}
	}
	if _, _, _, err := s.BeginWorkerSigning(ctx, workerClaim("a", "dev")); !errors.Is(err, domain.ErrDelegationDenied) {
		t.Errorf("replay after retiring: %v", err)
	}
	if _, sg, dispatch, err := s.BeginWorkerSigning(ctx, workerClaim("b", "dev")); err != nil || dispatch || sg.Certificate.Serial != "serial-b" {
		t.Errorf("replay for b: %+v %v %v", sg, dispatch, err)
	}

	// Retired only after the CA and the node.
	now := time.Now()
	settle := func(at time.Time) {
		t.Helper()
		_, err := s.SettleWorkerRetirement(ctx, "wen-a", at)
		workerMust(t, err)
	}
	settle(now)
	workerMust(t, s.MarkWorkerSigningRevoked(ctx, "op-a", now))
	settle(now)
	wantWorker(t, s, "a", domain.WorkerRetiring, 3)
	workerMust(t, s.MarkWorkerNodeRetired(ctx, "wen-a"))
	settle(now)
	if e := wantWorker(t, s, "a", domain.WorkerRetired, 4); e.CertSerial != "serial-a" {
		t.Errorf("retired = %+v", e)
	}
	if err := s.MarkWorkerNodeRetired(ctx, "wen-b"); !errors.Is(err, domain.ErrResourceChanged) {
		t.Errorf("node retired an open enrollment: %v", err)
	}
	wantWorker(t, s, "b", domain.WorkerEnrolled, 2)
	open, err := s.ListOpenWorkerEnrollments(ctx)
	if err != nil || len(open) != 1 || open[0].ID != "wen-b" {
		t.Errorf("open = %v %v", open, err)
	}
}

func TestWorkerEnrollment_OnePerAttempt(t *testing.T) {
	s := openWorkerStore(t)
	ctx := context.Background()
	// Of concurrent calls with keys of their own, one wins.
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			e := workerEnrollment("a", "dev", 1)
			e.ID += strings.Repeat("x", i)
			_, _, errs[i] = s.BeginWorkerEnrollment(ctx, guardedCall(domain.OpEnrollWorker, e.ID), e)
		})
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		var open *domain.OperationInProgressError
		if err == nil {
			won++
		} else if !errors.As(err, &open) || !strings.HasPrefix(open.ID, "wen-a") {
			t.Error(err)
		}
	}
	open, err := s.ListOpenWorkerEnrollments(ctx)
	if err != nil || won != 1 || len(open) != 1 {
		t.Fatalf("%d calls won, %d enrollments, %v", won, len(open), err)
	}
	id := open[0].ID
	// The database holds it too.
	if _, err := s.db.ExecContext(ctx, policySQL(`INSERT INTO worker_attempt_enrollments (id, caller, agent_id, team_id, attempt_id, lease_generation, node_id, node_url,
		drive_id, common_name, dns_name, status, created_at, updated_at) VALUES ('x', 'c', 'dev', 't', 'att-a', '2', 'n', 'u', 'd', 'n', 'n', 'pending', 1, 1)`)); err == nil {
		t.Error("the database took a second open enrollment of the attempt")
	}

	// The same key finds it; for another request it is a conflict.
	call := guardedCall(domain.OpEnrollWorker, id)
	if e, replayed, err := s.BeginWorkerEnrollment(ctx, call, workerEnrollment("zzz", "dev", 1)); err != nil || !replayed || e.ID != id {
		t.Errorf("replay: %v %v %v", e, replayed, err)
	}
	call.RequestHash = "other"
	if _, _, err := s.BeginWorkerEnrollment(ctx, call, workerEnrollment("zzz", "dev", 1)); !errors.Is(err, domain.ErrIdempotencyConflict) {
		t.Errorf("conflict: %v", err)
	}

	// A retired generation is never opened again. A new one is.
	workerMust(t, s.CloseWorkerEnrollment(ctx, id, "over"))
	workerMust(t, s.MarkWorkerNodeRetired(ctx, id))
	if e, err := s.SettleWorkerRetirement(ctx, id, time.Now()); err != nil || e.Status != domain.WorkerRetired {
		t.Fatalf("settle: %+v %v", e, err)
	}
	again := workerEnrollment("again", "dev", 1)
	again.AttemptID = "att-a"
	if _, _, err := s.BeginWorkerEnrollment(ctx, guardedCall(domain.OpEnrollWorker, "again"), again); !errors.Is(err, domain.ErrDelegationDenied) {
		t.Errorf("same generation: %v", err)
	}
	again.LeaseGeneration = math.MaxUint64
	if e, _, err := s.BeginWorkerEnrollment(ctx, guardedCall(domain.OpEnrollWorker, "again"), again); err != nil || e.LeaseGeneration != math.MaxUint64 {
		t.Errorf("next generation: %+v %v", e, err)
	}
}

func TestWorkerEnrollment_Eligibility(t *testing.T) {
	s := openWorkerStore(t)
	ctx := context.Background()
	beginWorker(t, s, "a", "dev", 1)
	workerMust(t, s.SetWorkerEnrollmentToken(ctx, "wen-a", "token", time.Now().Add(time.Hour)))
	turn := func(on bool, step domain.SwitchStep) error {
		a, err := s.GetAgent(ctx, "dev")
		workerMust(t, err)
		a.Switch.Enabled, a.Switch.Step, a.Switch.ChangedAt = on, step, time.Now()
		return s.UpdateAgentSwitch(ctx, "dev", &a.Switch)
	}
	breaks := map[string][2]func() error{
		"pool": {func() error { return s.SetWorkerPoolEligible(ctx, "dev", false) }, func() error { return s.SetWorkerPoolEligible(ctx, "dev", true) }},
		"wake spec": {func() error {
			return s.PutAgentWakeSpec(ctx, &domain.AgentWakeSpec{AgentID: "dev", NodeURL: "http://node.test"})
		}, func() error { return s.DeleteAgentWakeSpec(ctx, "dev") }},
		"switch": {func() error { return turn(false, domain.SwitchOff) }, func() error { return turn(true, domain.SwitchOn) }},
		"team": {func() error { return s.UpdateAgent(ctx, &domain.Agent{ID: "dev", Name: "dev", TeamID: "tm-2"}) },
			func() error { return s.UpdateAgent(ctx, &domain.Agent{ID: "dev", Name: "dev", TeamID: "tm-main"}) }},
	}
	for name, b := range breaks {
		workerMust(t, b[0]())
		if _, _, err := s.BeginWorkerEnrollment(ctx, guardedCall(domain.OpEnrollWorker, "k"), workerEnrollment("b", "dev", 1)); !errors.Is(err, domain.ErrDelegationDenied) {
			t.Errorf("%s: begin: %v", name, err)
		}
		if _, _, _, err := s.BeginWorkerSigning(ctx, workerClaim("a", "dev")); !errors.Is(err, domain.ErrDelegationDenied) {
			t.Errorf("%s: sign: %v", name, err)
		}
		workerMust(t, b[1]())
	}
	for _, id := range []string{"other", "nobody"} {
		if _, _, err := s.BeginWorkerEnrollment(ctx, guardedCall(domain.OpEnrollWorker, "k"), workerEnrollment("b", id, 1)); !errors.Is(err, domain.ErrDelegationDenied) {
			t.Errorf("%s: %v", id, err)
		}
	}
	// Lost while the CA signs: the certificate is recorded, and withheld.
	_, _, _, err := s.BeginWorkerSigning(ctx, workerClaim("a", "dev"))
	workerMust(t, err)
	workerMust(t, breaks["pool"][0]())
	_, err = s.FinishWorkerSigning(ctx, "op-a", issuedWorker("a"))
	workerMust(t, err)
	if e := wantWorker(t, s, "a", domain.WorkerRetiring, 2); e.CertSHA256 != "sha-a" || e.Detail == "" {
		t.Errorf("withheld = %+v", e)
	}
	// The record outlives the agent, whose ID can't be used again yet.
	workerMust(t, s.DeleteAgent(ctx, "dev", domain.Actor{}))
	wantWorker(t, s, "a", domain.WorkerRetiring, 2)
	if err := s.CreateAgent(ctx, &domain.Agent{ID: "dev", Name: "dev", TeamID: "tm-main"}); !errors.Is(err, domain.ErrHasDependencies) {
		t.Errorf("the ID was reused: %v", err)
	}
	// An agent without such certificates can come back, outside the pool.
	workerMust(t, s.DeleteAgent(ctx, "dev-2", domain.Actor{}))
	workerMust(t, s.CreateAgent(ctx, &domain.Agent{ID: "dev-2", Name: "dev-2", TeamID: "tm-main"}))
	if got, err := s.WorkerPoolEligible(ctx, "dev-2"); err != nil || got {
		t.Errorf("new agent: %v %v", got, err)
	}
}

func TestWorkerSigning_Fences(t *testing.T) {
	s := openWorkerStore(t)
	ctx := context.Background()
	beginWorker(t, s, "a", "dev", 1)
	claim := func(change func(*domain.WorkerSigningClaim)) error {
		c := workerClaim("a", "dev")
		change(&c)
		_, _, _, err := s.BeginWorkerSigning(ctx, c)
		return err
	}
	if err := claim(func(c *domain.WorkerSigningClaim) { c.TokenHash = "" }); !errors.Is(err, domain.ErrDelegationDenied) {
		t.Errorf("before there is a token: %v", err)
	}
	expires := time.Now().Add(time.Hour)
	workerMust(t, s.SetWorkerEnrollmentToken(ctx, "wen-a", "token", expires))
	for name, change := range map[string]func(*domain.WorkerSigningClaim){
		"enrollment": func(c *domain.WorkerSigningClaim) { c.EnrollmentID = "wen-x" },
		"node":       func(c *domain.WorkerSigningClaim) { c.NodeID = "node-2" },
		"no node":    func(c *domain.WorkerSigningClaim) { c.NodeID = "" },
		"agent":      func(c *domain.WorkerSigningClaim) { c.AgentID = "dev-2" },
		"drive":      func(c *domain.WorkerSigningClaim) { c.DriveID = "drv-b" },
		"token":      func(c *domain.WorkerSigningClaim) { c.TokenHash = "x" },
		"late":       func(c *domain.WorkerSigningClaim) { c.Now = expires },
	} {
		if err := claim(change); !errors.Is(err, domain.ErrDelegationDenied) {
			t.Errorf("%s: %v", name, err)
		}
	}
	workerMust(t, claim(func(*domain.WorkerSigningClaim) {}))
	if e := wantWorker(t, s, "a", domain.WorkerPending, 1); e.TokenHash != "" {
		t.Error("the token can be used again")
	}
	if err := s.SetWorkerEnrollmentToken(ctx, "wen-a", "t2", expires); !errors.Is(err, domain.ErrResourceChanged) {
		t.Errorf("a new token after the signing: %v", err)
	}
	workerMust(t, s.NoteWorkerDispatch(ctx, "wen-a", domain.WorkerFailed, "x"))
	wantWorker(t, s, "a", domain.WorkerPending, 1)
	if err := claim(func(c *domain.WorkerSigningClaim) { c.CSRFingerprint = "other" }); !errors.Is(err, domain.ErrDelegationDenied) {
		t.Errorf("another CSR: %v", err)
	}

	// Unknown stays unknown, and a late certificate only gets revoked.
	_, err := s.FinishWorkerSigning(ctx, "op-a", domain.WorkerSigningResult{State: domain.SigningUnknown})
	workerMust(t, err)
	wantWorker(t, s, "a", domain.WorkerUnknown, 2)
	_, err = s.FinishWorkerSigning(ctx, "op-a", domain.WorkerSigningResult{State: domain.SigningRefused})
	workerMust(t, err)
	wantWorker(t, s, "a", domain.WorkerUnknown, 2)
	_, err = s.FinishWorkerSigning(ctx, "op-a", issuedWorker("a"))
	workerMust(t, err)
	wantWorker(t, s, "a", domain.WorkerRetiring, 3)

	// Refused by the CA.
	beginWorker(t, s, "b", "dev", 1)
	workerMust(t, s.SetWorkerEnrollmentToken(ctx, "wen-b", "token", expires))
	_, _, _, err = s.BeginWorkerSigning(ctx, workerClaim("b", "dev"))
	workerMust(t, err)
	_, err = s.FinishWorkerSigning(ctx, "op-b", domain.WorkerSigningResult{State: domain.SigningRefused})
	workerMust(t, err)
	wantWorker(t, s, "b", domain.WorkerFailed, 2)

	// What isn't the certificate that was asked for is never shown as it.
	beginWorker(t, s, "c", "dev", 1)
	workerMust(t, s.SetWorkerEnrollmentToken(ctx, "wen-c", "token", expires))
	_, _, _, err = s.BeginWorkerSigning(ctx, workerClaim("c", "dev"))
	workerMust(t, err)
	wrong := issuedWorker("c")
	wrong.Misissued = true
	_, err = s.FinishWorkerSigning(ctx, "op-c", wrong)
	workerMust(t, err)
	if e := wantWorker(t, s, "c", domain.WorkerRetiring, 2); e.CertSHA256 != "" {
		t.Errorf("wrong certificate = %+v", e)
	}
	if fenced, err := s.WorkerCertificateFenced(ctx, "sha-c"); err != nil || !fenced {
		t.Errorf("wrong certificate fenced: %v %v", fenced, err)
	}
}

// Migration 064 can be taken back and leaves the persistent enrollments alone.
func TestMigration064(t *testing.T) {
	s := openWorkerStore(t)
	ctx := context.Background()
	if _, _, err := s.BeginAgentEnrollment(ctx, guardedCall(domain.OpEnrollAgent, "e"), manualEnrollment("enr-1", "dev")); err != nil {
		t.Fatal(err)
	}
	enrolledWorker(t, s, "a")
	workerMust(t, migrateDownTo(s, 63))
	if _, err := s.GetWorkerEnrollment(ctx, "wen-a"); err == nil {
		t.Error("the tables are still there")
	}
	workerMust(t, migrateUpTo(s, 64))
	if e, err := s.GetAgentEnrollment(ctx, "enr-1"); err != nil || e.AgentID != "dev" {
		t.Errorf("persistent enrollment: %v %v", e, err)
	}
	if got, err := s.WorkerPoolEligible(ctx, "dev"); err != nil || got {
		t.Errorf("eligibility after the migration: %v %v", got, err)
	}
}
