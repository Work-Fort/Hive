// SPDX-License-Identifier: Apache-2.0
package admin

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/sqlite"
	"github.com/Work-Fort/Hive/internal/infra/sqlite/sqlitetest"
)

func TestEnrollmentCommands(t *testing.T) {
	path, ctx := sqlitetest.Path(t), context.Background()
	store, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.CreateTeam(ctx, &domain.Team{ID: "tm", Name: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, &domain.Agent{ID: "dev", Name: "Dev", TeamID: "tm"}); err != nil {
		t.Fatal(err)
	}
	call := domain.ProvisioningCall{ProvisioningKey: domain.ProvisioningKey{TeamID: "tm", Operation: domain.OpEnrollAgent, IdempotencyKey: "k"}, OperationID: "op-1", RequestHash: "h"}
	if _, _, err := store.BeginAgentEnrollment(ctx, call, &domain.AgentEnrollment{ID: "enr-1", AgentID: "dev", TeamID: "tm", Mode: domain.EnrollmentManual, Status: domain.EnrollmentWaiting}); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		cmd, out := newEnrollmentCmd(), &bytes.Buffer{}
		cmd.SetOut(out)
		cmd.SetErr(out)
		cmd.SetArgs(append(args, "--db", path))
		err := cmd.Execute()
		return out.String(), err
	}
	if out, err := run("list", "--agent", "dev"); err != nil || !strings.Contains(out, "enr-1") || !strings.Contains(out, "waiting") {
		t.Errorf("list: %v\n%s", err, out)
	}
	if out, err := run("list", "--agent", "other"); err != nil || strings.Contains(out, "enr-1") {
		t.Errorf("list of another agent: %v\n%s", err, out)
	}
	for _, c := range []string{"reconcile", "sessions-closed"} {
		if _, err := run(c, "enr-1"); err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Errorf("%s without --yes: %v", c, err)
		}
	}
	// Without an unknown certificate there is nothing to settle.
	if out, err := run("reconcile", "enr-1", "--yes"); err != nil || !strings.Contains(out, "enr-1 is waiting") {
		t.Errorf("reconcile: %v\n%s", err, out)
	}
	if _, err := run("sessions-closed", "enr-1", "--yes"); err == nil {
		t.Error("closed the sessions of an enrollment that has not ended")
	}
}
