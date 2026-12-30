// SPDX-License-Identifier: Apache-2.0
package sqlite

// NOTE: shared verbatim (modulo package clause) with
// internal/infra/postgres/device_grants_test.go.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Work-Fort/Hive/internal/domain"
)

func TestDeviceGrantStore(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()
	dev := domain.DeviceRef{Owner: "sub-kim", Kind: "android", Serial: "R58M123"}
	other := domain.DeviceRef{Owner: "sub-lee", Kind: "android", Serial: "R58M123"}

	got, err := s.ListDeviceGrants(ctx, dev)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty list = %v, %v", got, err)
	}
	if err := s.DeleteDeviceGrants(ctx, dev); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("delete missing err = %v", err)
	}

	grants := []domain.DeviceGrant{{TeamID: "tm_1", CreatedBy: "sub-kim"}, {AgentID: "a2", CreatedBy: "sub-kim"}}
	if err := s.ReplaceDeviceGrants(ctx, dev, grants); err != nil {
		t.Fatal(err)
	}
	if grants[0].CreatedAt.IsZero() {
		t.Error("created_at not filled in")
	}
	if err := s.ReplaceDeviceGrants(ctx, other, []domain.DeviceGrant{{AgentID: "a1"}}); err != nil {
		t.Fatal(err)
	}
	got, err = s.ListDeviceGrants(ctx, dev)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].AgentID != "a2" || got[1].TeamID != "tm_1" || got[0].CreatedBy != "sub-kim" {
		t.Fatalf("list = %+v", got)
	}
	created := got[0].CreatedAt

	// Replacing keeps the creation time of grants that stay.
	if err := s.ReplaceDeviceGrants(ctx, dev, []domain.DeviceGrant{{AgentID: "a2"}, {AgentID: "a1"}}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ListDeviceGrants(ctx, dev)
	if len(got) != 2 || got[0].AgentID != "a1" || got[1].AgentID != "a2" || !got[1].CreatedAt.Equal(created) {
		t.Fatalf("after replace = %+v (created %v)", got, created)
	}

	// Unknown grantees and invalid lists change nothing.
	for _, bad := range [][]domain.DeviceGrant{{{AgentID: "ghost"}}, {{TeamID: "tm_ghost"}}} {
		if err := s.ReplaceDeviceGrants(ctx, dev, bad); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("replace %+v err = %v", bad, err)
		}
	}
	for _, bad := range [][]domain.DeviceGrant{{{AgentID: "a1", TeamID: "tm_1"}}, {{}}, {{AgentID: "a1"}, {AgentID: "a1"}}} {
		if err := s.ReplaceDeviceGrants(ctx, dev, bad); !errors.Is(err, domain.ErrInvalidDeviceGrant) {
			t.Errorf("replace %+v err = %v", bad, err)
		}
	}
	if err := s.ReplaceDeviceGrants(ctx, domain.DeviceRef{Owner: "sub-kim", Kind: "Bad Kind", Serial: "x"}, nil); !errors.Is(err, domain.ErrInvalidDeviceGrant) {
		t.Errorf("bad kind err = %v", err)
	}
	if got, _ = s.ListDeviceGrants(ctx, dev); len(got) != 2 {
		t.Fatalf("after failed replaces = %+v", got)
	}

	// Deleting an agent drops its grants.
	if err := s.DeleteAgent(ctx, "a1", domain.ActorNamed("test")); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.ListDeviceGrants(ctx, dev); len(got) != 1 || got[0].AgentID != "a2" {
		t.Fatalf("after agent delete = %+v", got)
	}
	if got, _ = s.ListDeviceGrants(ctx, other); len(got) != 0 {
		t.Fatalf("other device after agent delete = %+v", got)
	}

	if err := s.DeleteDeviceGrants(ctx, dev); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.ListDeviceGrants(ctx, dev); len(got) != 0 {
		t.Fatalf("after delete = %+v", got)
	}
}

func TestListOwnerDeviceGrants(t *testing.T) {
	s := newReplacementStore(t)
	ctx := context.Background()

	if got, err := s.ListOwnerDeviceGrants(ctx, "sub-kim"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty list = %v, %v", got, err)
	}
	put := func(owner, kind, serial string, grants ...domain.DeviceGrant) {
		t.Helper()
		if err := s.ReplaceDeviceGrants(ctx, domain.DeviceRef{Owner: owner, Kind: kind, Serial: serial}, grants); err != nil {
			t.Fatal(err)
		}
	}
	a1, a2, team := domain.DeviceGrant{AgentID: "a1"}, domain.DeviceGrant{AgentID: "a2"}, domain.DeviceGrant{TeamID: "tm_1"}
	put("sub-kim", "usb", "A1", a1)
	put("sub-kim", "android", "s1", a1)
	put("sub-kim", "android", "S2", team)
	put("sub-kim", "android", "S10", team, a2, a1)
	put("sub-lee", "android", "S1", a1)
	put("sub-kim", "android", "S3", a1)
	put("sub-kim", "android", "S3")

	got, err := s.ListOwnerDeviceGrants(ctx, "sub-kim")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range got {
		names = append(names, d.Device.Kind+"/"+d.Device.Serial)
		if d.Device.Owner != "sub-kim" {
			t.Errorf("owner of %s = %q", names[len(names)-1], d.Device.Owner)
		}
		// Each device has the same list as its own read.
		one, err := s.ListDeviceGrants(ctx, d.Device)
		if err != nil || !slices.Equal(d.Grants, one) {
			t.Errorf("%s: grants = %+v, want %+v (%v)", names[len(names)-1], d.Grants, one, err)
		}
	}
	// Byte order: 10 before 2, upper case before lower case.
	if want := []string{"android/S10", "android/S2", "android/s1", "usb/A1"}; !slices.Equal(names, want) {
		t.Fatalf("devices = %v, want %v", names, want)
	}
	if g := got[0].Grants; len(g) != 3 || g[0].AgentID != "a1" || g[1].AgentID != "a2" || g[2].TeamID != "tm_1" {
		t.Errorf("grants of S10 = %+v", g)
	}
	if got, err := s.ListOwnerDeviceGrants(ctx, "sub-lee"); err != nil || len(got) != 1 || got[0].Device.Serial != "S1" {
		t.Errorf("other owner = %+v, %v", got, err)
	}
}
