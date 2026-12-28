// SPDX-License-Identifier: Apache-2.0
package domain

import (
	"errors"
	"testing"
	"time"
)

func TestWorkerLeaseCheck(t *testing.T) {
	now := time.Now()
	a := WorkerAttempt{AttemptID: "att", AgentID: "dev", LeaseGeneration: 2, NodeID: "node", DriveID: "drv"}
	good := WorkerLease{WorkerAttempt: a, Active: true, ExpiresAt: now.Add(time.Second)}
	if err := good.Check(a, now); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*WorkerLease){
		"attempt":        func(l *WorkerLease) { l.AttemptID = "x" },
		"agent":          func(l *WorkerLease) { l.AgentID = "x" },
		"old generation": func(l *WorkerLease) { l.LeaseGeneration = 1 },
		"new generation": func(l *WorkerLease) { l.LeaseGeneration = 3 },
		"node":           func(l *WorkerLease) { l.NodeID = "" },
		"drive":          func(l *WorkerLease) { l.DriveID = "x" },
		"inactive":       func(l *WorkerLease) { l.Active = false },
		"expired":        func(l *WorkerLease) { l.ExpiresAt = now },
		"no expiry":      func(l *WorkerLease) { l.ExpiresAt = time.Time{} },
	} {
		l := good
		change(&l)
		if err := l.Check(a, now); !errors.Is(err, ErrWorkerLeaseRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	a.LeaseGeneration, good.LeaseGeneration = 0, 0
	if err := good.Check(a, now); !errors.Is(err, ErrWorkerLeaseRefused) {
		t.Errorf("generation 0: %v", err)
	}
}
