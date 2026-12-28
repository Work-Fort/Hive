// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestNewEnrollment_Flags(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	viper.Set("agent-cert-lifetime", time.Hour)
	viper.Set("worker-ca-max-cert-ttl", 4*time.Hour)
	viper.Set("worker-ca-min-cert-ttl", 5*time.Minute)
	if svc, ca, err := newEnrollment(nil, false, t.TempDir(), ""); err != nil || svc == nil || ca != nil {
		t.Errorf("without flags: %v, CA %q", err, ca)
	}
	viper.Set("agent-ca-url", "https://ca.test")
	if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "needs all of") {
		t.Errorf("some flags: %v", err)
	}
	required := enrollmentKeys[:requiredEnrollmentKeys]
	for _, k := range required {
		viper.Set(k, "x")
	}
	for _, k := range required {
		viper.Set(k, " ")
		if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "needs all of") {
			t.Errorf("without --%s: %v", k, err)
		}
		viper.Set(k, "x")
	}
	if !slices.Contains(required, "node-enrollment-spki-pins") {
		t.Error("the pins are optional")
	}
	if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), "--mtls-addr") {
		t.Errorf("without mTLS: %v", err)
	}
	viper.Reset()
	viper.Set("agent-cert-lifetime", 0)
	if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); err == nil {
		t.Error("a lifetime of 0 was accepted")
	}
}

func TestNewEnrollment_WorkerTTL(t *testing.T) {
	t.Cleanup(viper.Reset)
	for name, c := range map[string]struct {
		min, max time.Duration
		ok       bool
	}{
		"defaults":        {5 * time.Minute, 4 * time.Hour, true},
		"most":            {5 * time.Minute, 24 * time.Hour, true},
		"too long":        {5 * time.Minute, 24*time.Hour + time.Second, false},
		"no maximum":      {5 * time.Minute, 0, false},
		"no minimum":      {0, time.Hour, false},
		"below the least": {time.Hour, time.Minute, false},
	} {
		viper.Reset()
		viper.Set("agent-cert-lifetime", time.Hour)
		viper.Set("worker-ca-min-cert-ttl", c.min)
		viper.Set("worker-ca-max-cert-ttl", c.max)
		if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Hive must not start without exactly one valid entry for each node.
func TestNewEnrollment_SPKIPins(t *testing.T) {
	t.Cleanup(viper.Reset)
	viper.Reset()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "nodes"}, NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"agent-cert-lifetime": "1h", "worker-ca-max-cert-ttl": "4h", "worker-ca-min-cert-ttl": "5m", "mtls-addr": "x", "nexus-url": "x", "nexus-ca-cert": "x", "node-enrollment-ca": ca, "node-enrollment-namespace": "nodes.test",
		"node-enrollment-nodes": "n1=n1.nodes.test/nexus-1.test, n2=n2.nodes.test/nexus-2.test",
		// Refused after the nodes were accepted.
		"agent-ca-url": "http://no-tls.test", "agent-ca-root": "x", "agent-ca-provisioner": "x", "agent-ca-cert": "x", "agent-ca-key": "x",
	} {
		viper.Set(k, v)
	}
	a, b, c, d := strings.Repeat("a1", 32), strings.Repeat("b2", 32), strings.Repeat("c3", 32), strings.Repeat("d4", 32)
	for name, tc := range map[string]struct{ pins, want string }{
		"one pin each":     {"n1=" + a + ",n2=" + b, "agent CA:"},
		"spaces and order": {" n2 = " + b + " , n1=" + a, "agent CA:"},
		"two pins":         {"n1=" + a + "+" + c + ",n2=" + b, "agent CA:"},
		"missing node":     {"n1=" + a, `no entry for node "n2"`},
		"extra node":       {"n1=" + a + ",n2=" + b + ",n3=" + c, `node "n3" is not in`},
		"duplicate node":   {"n1=" + a + ",n2=" + b + ",n1=" + c, `node "n1" has two entries`},
		"same entry twice": {"n1=" + a + ",n2=" + b + ",n1=" + a, `node "n1" has two entries`},
		"empty entry":      {"n1=" + a + ",,n2=" + b, "entry 2 must be"},
		"trailing comma":   {"n1=" + a + ",n2=" + b + ",", "entry 3 must be"},
		"no pin":           {"n1=" + a + ",n2=", "entry 2 must be"},
		"no node":          {"n1=" + a + ",=" + b, "entry 2 must be"},
		"only a pin":       {a, "entry 1 must be"},
		"half a rotation":  {"n1=" + a + "+,n2=" + b, "64 lowercase hex"},
		"three pins":       {"n1=" + a + "+" + c + "+" + d + ",n2=" + b, "needs 1 to 2 SPKI pins"},
		"uppercase":        {"n1=" + strings.ToUpper(a) + ",n2=" + b, "64 lowercase hex"},
		"malformed":        {"n1=" + a[1:] + ",n2=" + b, "64 lowercase hex"},
		"twice in a node":  {"n1=" + a + "+" + a + ",n2=" + b, "repeats an SPKI pin"},
		"in two nodes":     {"n1=" + a + ",n2=" + b + "+" + a, "repeats an SPKI pin"},
	} {
		viper.Set("node-enrollment-spki-pins", tc.pins)
		if _, _, err := newEnrollment(nil, false, t.TempDir(), ""); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestLocalKeyDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	d := localKeyDir(dir)
	for _, id := range []string{"", "../x", "a/b"} {
		if d.Write(id, "k") == nil {
			t.Errorf("wrote the key of %q", id)
		}
	}
	for _, key := range []string{"one", "two"} {
		if err := d.Write("dev", key); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "dev.key")
		b, err := os.ReadFile(path)
		if err != nil || string(b) != key+"\n" {
			t.Errorf("key = %q, %v", b, err)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, %v", fi.Mode(), err)
		}
	}
	for range 2 { // also when it is gone
		if err := d.Remove("dev"); err != nil {
			t.Error(err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}
