// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
)

func TestOIDCObserver_DisplayName(t *testing.T) {
	st := &countingOIDCStore{}
	o := newOIDCObserver(st)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	o.now = func() time.Time { return now }
	ctx := context.Background()
	id := hiveauth.Identity{Subject: "s1", Username: "alice", Name: "Alice A", AuthMethod: "oidc"}

	o.Observe(ctx, id)
	if len(st.writes) != 1 || st.writes[0].DisplayName != "Alice A" {
		t.Fatalf("writes = %+v", st.writes)
	}
	// Unchanged within the interval: not written again.
	o.Observe(ctx, id)
	if len(st.writes) != 1 {
		t.Fatalf("unchanged name rewrote: %d", len(st.writes))
	}
	// A changed name is written immediately, inside the interval.
	id.Name = "Alice Anderson"
	o.Observe(ctx, id)
	if len(st.writes) != 2 || st.writes[1].DisplayName != "Alice Anderson" {
		t.Fatalf("changed name not written: %+v", st.writes)
	}
	// A dropped name claim is written too.
	id.Name = ""
	o.Observe(ctx, id)
	if len(st.writes) != 3 || st.writes[2].DisplayName != "" {
		t.Fatalf("cleared name not written: %+v", st.writes)
	}
}
