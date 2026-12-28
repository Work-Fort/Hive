// SPDX-License-Identifier: Apache-2.0
package nexus

import (
	"context"
	"strings"
	"testing"

	nexusv1 "github.com/Work-Fort/Proto/gen/go/workfort/nexus/v1"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/Work-Fort/Hive/internal/domain"
)

const createdVM = `{"id":"vm1","name":"dev","state":"created"}`

// sentBody runs call against a fake Nexus and returns the body it sent.
func sentBody(t *testing.T, route string, rep reply, call func(*Client) error) string {
	t.Helper()
	c, got := serve(t, map[string]reply{route: rep})
	if err := call(c); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 {
		t.Fatalf("requests = %q", *got)
	}
	method, path, _ := strings.Cut(route, " ")
	body, ok := strings.CutPrefix((*got)[0], method+" "+path+" ")
	if !ok {
		t.Fatalf("request = %q", (*got)[0])
	}
	return body
}

func TestSetImageWithoutAllowRootIsUnchanged(t *testing.T) {
	body := sentBody(t, "PUT /v1/vms/vm1/image", reply{200, createdVM}, func(c *Client) error {
		return c.SetImage(context.Background(), "vm1", "ghcr.io/x/a:1", domain.SetImageOptions{})
	})
	if body != `{"image":"ghcr.io/x/a:1"}` {
		t.Errorf("body = %s", body)
	}
	// A reason without allow_root is never sent either.
	body = sentBody(t, "PUT /v1/vms/vm1/image", reply{200, createdVM}, func(c *Client) error {
		return c.SetImage(context.Background(), "vm1", "ghcr.io/x/a:1", domain.SetImageOptions{AllowRootReason: "x"})
	})
	if body != `{"image":"ghcr.io/x/a:1"}` {
		t.Errorf("body with a stray reason = %s", body)
	}
}

func TestSetImageAllowRootContract(t *testing.T) {
	body := sentBody(t, "PUT /v1/vms/vm1/image", reply{200, createdVM}, func(c *Client) error {
		return c.SetImage(context.Background(), "vm1", "ghcr.io/x/a:1", domain.SetImageOptions{AllowRoot: true, AllowRootReason: "starts as root"})
	})
	if body != `{"image":"ghcr.io/x/a:1","allow_root":true,"allow_root_reason":"starts as root"}` {
		t.Errorf("body = %s", body)
	}
	var pb nexusv1.SetVmImageRequest
	if err := protojson.Unmarshal([]byte(body), &pb); err != nil {
		t.Fatalf("not a SetVmImageRequest: %v", err)
	}
	if pb.GetImage() != "ghcr.io/x/a:1" || pb.AllowRoot == nil || !pb.GetAllowRoot() || pb.GetAllowRootReason() != "starts as root" {
		t.Errorf("decoded = %v", &pb)
	}

	// Without allow_root, Nexus sees no allow_root at all and keeps the VM's setting.
	var unset nexusv1.SetVmImageRequest
	if err := protojson.Unmarshal([]byte(`{"image":"ghcr.io/x/a:1"}`), &unset); err != nil || unset.AllowRoot != nil {
		t.Errorf("unset = %v, %v", &unset, err)
	}
}

func TestCreateVMWithoutAllowRootIsUnchanged(t *testing.T) {
	req := domain.CreateVMRequest{Name: "dev", Tags: []string{"agent"}, Image: "ghcr.io/x/a:1", Cores: 2, MemoryGiB: 4, StoppedTTLSec: 600}
	body := sentBody(t, "POST /v1/vms", reply{201, createdVM}, func(c *Client) error {
		_, err := c.CreateVM(context.Background(), req)
		return err
	})
	want := `{"name":"dev","tags":["agent"],"image":"ghcr.io/x/a:1","cores":2,"memory_gib":4,"stopped_ttl_sec":600}`
	if body != want {
		t.Errorf("body = %s, want %s", body, want)
	}
}

func TestCreateVMAllowRootContract(t *testing.T) {
	req := domain.CreateVMRequest{Name: "dev", Tags: []string{"agent"}, Image: "ghcr.io/x/a:1", Cores: 2, MemoryGiB: 4,
		StoppedTTLSec: 600, RunsAs: "agent", RestartPolicy: "always", Env: map[string]string{"A": "b"},
		Shares: []string{"models"}, AllowRoot: true, AllowRootReason: "starts as root"}
	body := sentBody(t, "POST /v1/vms", reply{201, createdVM}, func(c *Client) error {
		_, err := c.CreateVM(context.Background(), req)
		return err
	})
	if !strings.HasSuffix(body, `"allow_root":true,"allow_root_reason":"starts as root"}`) {
		t.Errorf("body = %s", body)
	}
	var pb nexusv1.CreateVmRequest
	if err := protojson.Unmarshal([]byte(body), &pb); err != nil {
		t.Fatalf("not a CreateVmRequest: %v", err)
	}
	if pb.GetName() != "dev" || pb.GetImage() != "ghcr.io/x/a:1" || !pb.GetAllowRoot() || pb.GetAllowRootReason() != "starts as root" {
		t.Errorf("decoded = %v", &pb)
	}
}
