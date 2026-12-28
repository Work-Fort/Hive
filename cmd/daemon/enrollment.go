// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/charmbracelet/log"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/flow"
	"github.com/Work-Fort/Hive/internal/infra/stepca"
)

// enrollmentKeys starts with the flags that are set all together or not at all.
var enrollmentKeys = []string{
	"node-enrollment-ca", "node-enrollment-namespace", "node-enrollment-nodes", "node-enrollment-spki-pins",
	"agent-ca-url", "agent-ca-root", "agent-ca-provisioner", "agent-ca-cert", "agent-ca-key",
	"agent-cert-lifetime", "agent-session-grace", "worker-ca-max-cert-ttl", "worker-ca-min-cert-ttl",
}

const requiredEnrollmentKeys = 9

// Which node may ask for whose certificate is a security boundary, so it is
// configuration and not in the database: no API call may loosen it.
func addEnrollmentFlags(flags *pflag.FlagSet) {
	flags.String("node-enrollment-ca", "", "Path to PEM CA certificates that issue the nodes' own enrollment certificates")
	flags.String("node-enrollment-namespace", "", "DNS name below which every name is reserved for nodes' enrollment certificates; no agent can get one")
	flags.String("node-enrollment-nodes", "", "Comma-separated nodes that may enroll agents, each <node id>=<DNS name in its enrollment certificate>/<DNS name in its server certificate>")
	flags.String("node-enrollment-spki-pins", "", "Comma-separated keys of those nodes' enrollment certificates, each <node id>=<sha256>[+<sha256>]: the lowercase hex SHA-256 of the DER SubjectPublicKeyInfo, two while a key is replaced. Every node needs one")
	flags.String("agent-ca-url", "", "step-ca that issues agents' certificates; enables certificate enrollment, with the --node-enrollment flags")
	flags.String("agent-ca-root", "", "Path to that CA's root certificates PEM")
	flags.String("agent-ca-provisioner", "", "Name of the CA's X5C provisioner for Hive")
	flags.String("agent-ca-cert", "", "Path to the certificate PEM with which Hive authenticates to the provisioner")
	flags.String("agent-ca-key", "", "Path to the private key PEM of --agent-ca-cert")
	flags.Duration("agent-cert-lifetime", hiveDaemon.DefaultAgentCertLifetime, "Lifetime of agents' certificates; not above the CA's maximum")
	flags.Duration("worker-ca-max-cert-ttl", hiveDaemon.DefaultWorkerCertMaxTTL, "Longest lifetime of the certificate of an ephemeral worker attempt, at most 24h; it ends with the attempt's lease if that is earlier")
	flags.Duration("worker-ca-min-cert-ttl", hiveDaemon.DefaultWorkerCertMinTTL, "Shortest lifetime that the CA issues; a worker attempt whose lease ends sooner gets no certificate")
	flags.Duration("agent-session-grace", 0, "How long after a client certificate's expiry every service that relies on it has closed the sessions it opened; set it only when all of them do (0: an operator confirms it with hive admin enrollment sessions-closed)")
}

// localKeyDir keeps the API keys of agents in local mode.
type localKeyDir string

func (d localKeyDir) path(agentID string) string { return filepath.Join(string(d), agentID+".key") }

func (d localKeyDir) Write(agentID, key string) error {
	if agentID == "" || filepath.Base(agentID) != agentID {
		return errors.New("the agent ID can't be a file name")
	}
	if err := os.MkdirAll(string(d), 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file private to Hive's user.
	f, err := os.CreateTemp(string(d), ".key-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) //nolint:errcheck // gone after the rename
	_, err = f.WriteString(key + "\n")
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), d.path(agentID))
}

func (d localKeyDir) Remove(agentID string) error {
	if err := os.Remove(d.path(agentID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// newEnrollment builds the enrollment service. nodeCA is the PEM of
// --node-enrollment-ca for the mTLS listener, nil without certificate
// enrollment.
func newEnrollment(store domain.Store, localMode bool, stateDir, agentSuffix string) (svc *hiveDaemon.EnrollmentService, nodeCA []byte, err error) {
	opts := hiveDaemon.EnrollmentOptions{CertLifetime: viper.GetDuration("agent-cert-lifetime"), SessionGrace: viper.GetDuration("agent-session-grace")}
	if opts.CertLifetime <= 0 || opts.SessionGrace < 0 {
		return nil, nil, errors.New("--agent-cert-lifetime must be above 0 and --agent-session-grace must not be negative")
	}
	opts.WorkerCertMaxTTL, opts.WorkerCertMinTTL = viper.GetDuration("worker-ca-max-cert-ttl"), viper.GetDuration("worker-ca-min-cert-ttl")
	if opts.WorkerCertMinTTL <= 0 || opts.WorkerCertMaxTTL < opts.WorkerCertMinTTL || opts.WorkerCertMaxTTL > hiveDaemon.MaxWorkerCertTTL {
		return nil, nil, fmt.Errorf("--worker-ca-min-cert-ttl must be above 0, and --worker-ca-max-cert-ttl between it and %s", hiveDaemon.MaxWorkerCertTTL)
	}
	if localMode {
		opts.Local = localKeyDir(filepath.Join(stateDir, "agent-keys"))
	}
	get := func(k string) string { return strings.TrimSpace(viper.GetString(k)) }
	required := enrollmentKeys[:requiredEnrollmentKeys]
	set := 0
	for _, k := range required {
		if get(k) != "" {
			set++
		}
	}
	if set == 0 {
		return hiveDaemon.NewEnrollmentService(store, opts), nil, nil
	}
	if set < len(required) {
		return nil, nil, fmt.Errorf("certificate enrollment needs all of --%s", strings.Join(required, ", --"))
	}
	if get("mtls-addr") == "" || get("nexus-url") == "" || get("nexus-ca-cert") == "" {
		return nil, nil, errors.New("certificate enrollment needs --mtls-addr, --nexus-url and --nexus-ca-cert")
	}
	if nodeCA, err = os.ReadFile(get("node-enrollment-ca")); err != nil {
		return nil, nil, fmt.Errorf("--node-enrollment-ca: %w", err)
	}
	pins, err := parseSPKIPins(get("node-enrollment-spki-pins"))
	if err != nil {
		return nil, nil, fmt.Errorf("--node-enrollment-spki-pins: %w", err)
	}
	var nodes []hiveauth.EnrollmentNode
	for i, n := range splitList(get("node-enrollment-nodes")) {
		id, names, _ := strings.Cut(n, "=")
		client, server, ok := strings.Cut(names, "/")
		if !ok {
			return nil, nil, fmt.Errorf("--node-enrollment-nodes: entry %d must be <node id>=<client name>/<server name>", i+1)
		}
		id = strings.TrimSpace(id)
		if len(pins[id]) == 0 {
			return nil, nil, fmt.Errorf("--node-enrollment-spki-pins: no entry for node %q", id)
		}
		nodes = append(nodes, hiveauth.EnrollmentNode{ID: id, ClientSAN: client, ServerSAN: server, ClientSPKIPins: pins[id]})
	}
	for id := range pins {
		if !slices.ContainsFunc(nodes, func(n hiveauth.EnrollmentNode) bool { return n.ID == id }) {
			return nil, nil, fmt.Errorf("--node-enrollment-spki-pins: node %q is not in --node-enrollment-nodes", id)
		}
	}
	if opts.Nodes, err = hiveauth.NewNodeDirectory(nodeCA, get("node-enrollment-namespace"), agentSuffix, nodes); err != nil {
		return nil, nil, fmt.Errorf("--node-enrollment-nodes, --node-enrollment-spki-pins: %w", err)
	}
	if opts.Issuer, err = stepca.New(stepca.Config{
		URL: get("agent-ca-url"), RootFile: get("agent-ca-root"), Provisioner: get("agent-ca-provisioner"),
		CertFile: get("agent-ca-cert"), KeyFile: get("agent-ca-key"),
	}); err != nil {
		return nil, nil, fmt.Errorf("agent CA: %w", err)
	}
	if opts.Node, err = verifiedNodes(opts.Nodes); err != nil {
		return nil, nil, err
	}
	// Persistent agents don't need it, so Hive starts without it.
	if leases, err := flow.NewLeaseClient(flowConfig()); err != nil {
		log.Warn("Hive enrolls no ephemeral workers: it can't read their leases from Flow (--flow-url)", "err", err)
	} else {
		opts.Leases = leases
	}
	return hiveDaemon.NewEnrollmentService(store, opts), nodeCA, nil
}

// parseSPKIPins returns the pins by node ID. NewNodeDirectory checks the pins
// themselves.
func parseSPKIPins(raw string) (map[string][]string, error) {
	pins := map[string][]string{}
	for i, entry := range strings.Split(raw, ",") {
		id, list, ok := strings.Cut(entry, "=")
		id, list = strings.TrimSpace(id), strings.TrimSpace(list)
		if !ok || id == "" || list == "" {
			return nil, fmt.Errorf("entry %d must be <node id>=<sha256>[+<sha256>]", i+1)
		}
		if _, dup := pins[id]; dup {
			return nil, fmt.Errorf("node %q has two entries; join its pins with +", id)
		}
		pins[id] = strings.Split(list, "+")
	}
	return pins, nil
}

// verifiedNodes returns clients whose connections check that the peer is the
// node. A client is kept, with its connections.
func verifiedNodes(nodes *hiveauth.NodeDirectory) (func(nodeURL, nodeID string) (hiveDaemon.NodeCredentials, error), error) {
	client, err := newNexusClient()
	if err != nil {
		return nil, err
	}
	caPEM, err := os.ReadFile(strings.TrimSpace(viper.GetString("nexus-ca-cert")))
	if err != nil {
		return nil, fmt.Errorf("--nexus-ca-cert: %w", err)
	}
	// Only Nexus's own CA counts here, not those of the system.
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("--nexus-ca-cert has no CA certificate")
	}
	var mu sync.Mutex
	known := map[string]hiveDaemon.NodeCredentials{}
	return func(nodeURL, nodeID string) (hiveDaemon.NodeCredentials, error) {
		mu.Lock()
		defer mu.Unlock()
		key := nodeID + " " + nodeURL
		if n := known[key]; n != nil {
			return n, nil
		}
		n, err := client.ForVerifiedNode(nodeURL, roots, nodes.VerifyServer(nodeID))
		if err != nil {
			return nil, err
		}
		known[key] = n
		return n, nil
	}, nil
}
