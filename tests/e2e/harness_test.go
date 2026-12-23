// SPDX-License-Identifier: Apache-2.0
package e2e_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Work-Fort/Hive/client"
)

const (
	// startupTimeout is how long to wait for the daemon health endpoint to
	// respond before declaring startup a failure.
	startupTimeout = 15 * time.Second

	// pollInterval is how often to probe the health endpoint during startup.
	pollInterval = 50 * time.Millisecond
)

type harnessOptions struct {
	PolicyFile string
	// NoBootstrapAdmin omits --bootstrap-admin e2e-admin.
	NoBootstrapAdmin bool
	// DBDSN reuses an existing database (no reset) instead of a fresh one.
	DBDSN      string
	EnableMTLS bool
	SANSuffix  string
	// ExtraArgs are appended to the daemon's flags.
	ExtraArgs []string
	// Port is the daemon's API port. Zero picks a free one. Tests that give
	// the daemon another listener pick both with freePorts so they differ.
	Port int
}

// Harness manages a single daemon process for a test. Each call to
// newHarness starts a fresh daemon with isolated XDG directories and a
// random port. Call h.Close() (or register it with t.Cleanup) to stop the
// daemon and remove temp files.
type Harness struct {
	t          *testing.T
	dir        string         // root temp directory for this harness
	cmd        *exec.Cmd      // the running hive process
	port       int            // the HTTP port the daemon is listening on
	mtlsPort   int            // the mTLS port (if enabled)
	MTLSURL    string         // https://127.0.0.1:<mtlsPort> (if enabled)
	CACertPath string         // test CA certificate path (if mTLS enabled)
	OIDCIssuer string         // stub OIDC issuer URL
	DBDSN      string         // daemon database path/DSN
	Client     *client.Client // pre-configured admin Bearer client
	stubStop   func()         // stops the OIDC stub server
	signJWT    func(sub, preferredUsername, name string, groups []string, extra ...map[string]any) string
	logFile    *os.File // stdout+stderr capture; closed in Close after wait

	caCert    *x509.Certificate
	caKey     *ecdsa.PrivateKey
	sanSuffix string
}

// SignJWT creates a signed OIDC JWT with the given identity claims: a person.
func (h *Harness) SignJWT(sub, preferredUsername, name string, groups []string) string {
	return h.signJWT(sub, preferredUsername, name, groups)
}

// SignAgentJWT creates a signed OIDC JWT that carries the agent claim, so
// Hive treats it as the agent named by preferredUsername.
func (h *Harness) SignAgentJWT(sub, preferredUsername, name string) string {
	return h.signJWT(sub, preferredUsername, name, nil, agentClaims)
}

// MintAgentCert issues a client certificate signed by the harness CA for
// agentName (with DNS SAN <agentName><sanSuffix> when SANSuffix is configured).
func (h *Harness) MintAgentCert(t *testing.T, agentName string) (certPath, keyPath string) {
	t.Helper()
	if h.caCert == nil || h.caKey == nil {
		t.Fatal("MintAgentCert called on harness without mTLS enabled")
	}
	var dnsNames []string
	if h.sanSuffix != "" {
		dnsNames = []string{agentName + "." + strings.TrimPrefix(h.sanSuffix, ".")}
	}
	return writeLeafCert(t, h.dir, "agent-"+agentName, h.caCert, h.caKey, agentName, dnsNames, nil, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
}

func newHarness(t *testing.T) *Harness {
	t.Helper()
	return newHarnessWithOpts(t, harnessOptions{})
}

// newHarnessWithOpts creates a Harness, starts the daemon, and waits for it to
// be healthy. The harness is automatically closed via t.Cleanup.
func newHarnessWithOpts(t *testing.T, opts harnessOptions) *Harness {
	t.Helper()

	dir, err := os.MkdirTemp("", "hive-e2e-harness-*")
	if err != nil {
		t.Fatalf("create harness temp dir: %v", err)
	}

	stateDir := filepath.Join(dir, "state")
	configDir := filepath.Join(dir, "config")
	for _, d := range []string{stateDir, configDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			os.RemoveAll(dir)
			t.Fatalf("create xdg dir %s: %v", d, err)
		}
	}

	oidcIssuer, stubStop, signJWT := startOIDCStub()

	harnessToken := signJWT(
		"00000000-0000-0000-0000-000000000000",
		"e2e-admin",
		"E2E Admin",
		[]string{"admin"},
	)

	// Pick the API and mTLS ports together so they can't be the same port.
	nPorts := 1
	if opts.EnableMTLS {
		nPorts = 2
	}
	ports, err := freePorts(nPorts)
	if err != nil {
		stubStop()
		os.RemoveAll(dir)
		t.Fatalf("pick free ports: %v", err)
	}
	port := ports[0]
	if opts.Port != 0 {
		port = opts.Port
	}

	dbDSN := os.Getenv("HIVE_DB")
	if opts.DBDSN != "" {
		dbDSN = opts.DBDSN
	} else if dbDSN == "" {
		dbDSN = filepath.Join(stateDir, "hive.db")
	} else if strings.HasPrefix(dbDSN, "postgres://") || strings.HasPrefix(dbDSN, "postgresql://") {
		if err := resetPostgres(dbDSN); err != nil {
			stubStop()
			os.RemoveAll(dir)
			t.Fatalf("reset postgres: %v", err)
		}
	}

	args := []string{
		"daemon",
		"--bind", "127.0.0.1",
		"--port", fmt.Sprintf("%d", port),
		"--db", dbDSN,
		"--oidc-issuer", oidcIssuer,
		"--oidc-client-id", "hive",
		"--log-level", "disabled",
		"--sweeper-interval", "200ms",
	}
	args = append(args, opts.ExtraArgs...)
	if opts.PolicyFile != "" {
		args = append(args, "--policy-file", opts.PolicyFile)
	}
	if !opts.NoBootstrapAdmin {
		args = append(args, "--bootstrap-admin", "e2e-admin")
	}

	var mtlsPort int
	var mtlsURL, caPath string
	var caCert *x509.Certificate
	var caKey *ecdsa.PrivateKey
	if opts.EnableMTLS {
		mtlsPort = ports[1]
		if mtlsPort == port {
			// opts.Port was given and happens to equal the picked port.
			mtlsPort = ports[0]
		}
		caCert, caKey, caPath = writeHarnessCA(t, dir)
		srvCert, srvKey := writeLeafCert(t, dir, "server", caCert, caKey, "127.0.0.1", []string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1")}, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth})
		mtlsAddr := fmt.Sprintf("127.0.0.1:%d", mtlsPort)
		mtlsURL = "https://" + mtlsAddr
		args = append(args,
			"--mtls-addr", mtlsAddr,
			"--mtls-cert", srvCert,
			"--mtls-key", srvKey,
			"--mtls-client-ca", caPath,
		)
		if opts.SANSuffix != "" {
			args = append(args, "--mtls-san-suffix", opts.SANSuffix)
		}
	}

	cmd := exec.Command(hiveBin, args...)
	cmd.Env = append(os.Environ(),
		"XDG_STATE_HOME="+stateDir,
		"XDG_CONFIG_HOME="+configDir,
	)

	logFile := filepath.Join(dir, "daemon.log")
	lf, err := os.Create(logFile)
	if err != nil {
		stubStop()
		os.RemoveAll(dir)
		t.Fatalf("create daemon log: %v", err)
	}
	cmd.Stdout = lf
	cmd.Stderr = lf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 10 * time.Second

	if err := cmd.Start(); err != nil {
		lf.Close()
		stubStop()
		os.RemoveAll(dir)
		t.Fatalf("start daemon: %v", err)
	}

	h := &Harness{
		t:          t,
		dir:        dir,
		cmd:        cmd,
		port:       port,
		mtlsPort:   mtlsPort,
		MTLSURL:    mtlsURL,
		CACertPath: caPath,
		OIDCIssuer: oidcIssuer,
		DBDSN:      dbDSN,
		Client:     client.New(fmt.Sprintf("http://127.0.0.1:%d", port), harnessToken),
		stubStop:   stubStop,
		signJWT:    signJWT,
		logFile:    lf,
		caCert:     caCert,
		caKey:      caKey,
		sanSuffix:  opts.SANSuffix,
	}

	if err := h.waitHealthy(); err != nil {
		if b, readErr := os.ReadFile(logFile); readErr == nil {
			t.Logf("daemon log:\n%s", b)
		}
		h.Close()
		t.Fatalf("daemon did not become healthy: %v", err)
	}

	t.Cleanup(h.Close)
	return h
}

// Close stops the daemon process (SIGTERM, then SIGKILL after 10s),
// shuts down the OIDC stub, and removes the temp directory.
func (h *Harness) Close() {
	h.t.Helper()
	if h.stubStop != nil {
		h.stubStop()
		h.stubStop = nil
	}
	if h.cmd != nil && h.cmd.Process != nil {
		pgid := h.cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- h.cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-done
		}
		h.cmd.Process = nil
	}

	var logBytes []byte
	if h.logFile != nil {
		logBytes, _ = os.ReadFile(h.logFile.Name())
		h.logFile.Close()
		h.logFile = nil
	}

	if h.t.Failed() && len(logBytes) > 0 {
		h.t.Logf("daemon log:\n%s", logBytes)
	}
	if bytes.Contains(logBytes, []byte("DATA RACE")) {
		h.t.Errorf("data race detected in daemon log:\n%s", logBytes)
	}

	if h.dir != "" {
		os.RemoveAll(h.dir)
		h.dir = ""
	}
}

func (h *Harness) waitHealthy() error {
	url := fmt.Sprintf("http://127.0.0.1:%d/v1/health", h.port)
	deadline := time.Now().Add(startupTimeout)
	httpClient := &http.Client{Timeout: 2 * time.Second}

	for time.Now().Before(deadline) {
		resp, err := httpClient.Get(url) //nolint:noctx
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
				return nil
			}
		}
		time.Sleep(pollInterval)
	}
	return fmt.Errorf("timed out after %s waiting for health endpoint %s", startupTimeout, url)
}

func writeHarnessCA(t *testing.T, dir string) (*x509.Certificate, *ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen ca key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "e2e-agent-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create ca cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse ca cert: %v", err)
	}
	caPath := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write ca pem: %v", err)
	}
	return caCert, key, caPath
}

func writeLeafCert(t *testing.T, dir, name string, caCert *x509.Certificate, caKey *ecdsa.PrivateKey, cn string, dnsNames []string, ips []net.IP, eku []x509.ExtKeyUsage) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen leaf key: %v", err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  eku,
		DNSNames:     dnsNames,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	certPath = filepath.Join(dir, name+".crt")
	keyPath = filepath.Join(dir, name+".key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write leaf cert: %v", err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write leaf key: %v", err)
	}
	return certPath, keyPath
}

func freePort() (int, error) {
	ports, err := freePorts(1)
	if err != nil {
		return 0, err
	}
	return ports[0], nil
}

// freePorts returns n distinct free ports. It holds every listener open until
// all n are picked, so the kernel can't hand out the same port twice (a port
// picked and closed one call earlier can be returned again by the next).
func freePorts(n int) ([]int, error) {
	ports := make([]int, 0, n)
	lns := make([]net.Listener, 0, n)
	defer func() {
		for _, ln := range lns {
			ln.Close()
		}
	}()
	for range n {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		lns = append(lns, ln)
		ports = append(ports, ln.Addr().(*net.TCPAddr).Port)
	}
	return ports, nil
}

func ctx() context.Context {
	return context.Background()
}
