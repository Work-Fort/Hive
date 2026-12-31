// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	// enrollmentTokenTTL is how long a node has to redeem a token.
	enrollmentTokenTTL = 10 * time.Minute
	// signingTimeout bounds one request to the CA. signingLease outlasts it.
	signingTimeout = 20 * time.Second
	signingLease   = time.Minute
	// enrollmentSkew is how far a service's clock may be behind: a
	// certificate counts as expired only this long after its expiry.
	enrollmentSkew = 2 * time.Minute
	// retireTimeout is short: a revocation doesn't need the node.
	retireTimeout = 5 * time.Second
	// readyTTL is how long a check of the CA and a node is good.
	readyTTL     = 30 * time.Second
	readyTimeout = 8 * time.Second
	// enrollmentInterval is how often unfinished work is tried again.
	enrollmentInterval = time.Minute
	// DefaultAgentCertLifetime is the lifetime of agents' certificates.
	DefaultAgentCertLifetime = 24 * time.Hour
)

// localKeyScopes is what the API key of an agent in local mode may be used for,
// within the rights that the policy gives the agent.
var localKeyScopes = []string{
	"agent:read", "memory:read", "memory:write", "role:read", "task:read", "task:write", "team:read",
}

// NodeCredentials is the drive credential API of a node that was verified by
// its certificate. Its errors follow domain.RemoteAPIError.
type NodeCredentials interface {
	CSRIssuer(ctx context.Context) (domain.NodeCSRIssuer, error)
	EnrollDriveCredential(ctx context.Context, e domain.DriveEnrollment) error
	DriveCredentialStatus(ctx context.Context, driveID, enrollmentID string) (domain.DriveCredentialState, error)
	RetireDriveCredential(ctx context.Context, r domain.DriveRetirement) error
}

// LocalKeys puts the API keys of local agents in their place.
type LocalKeys interface {
	Write(agentID, key string) error
	Remove(agentID string) error
}

// EnrollmentOptions configures an EnrollmentService. Agents are enrolled by
// hand unless Issuer, Nodes and Node are all set, or Local is.
type EnrollmentOptions struct {
	Issuer domain.CSRIssuer
	Nodes  *hiveauth.NodeDirectory
	// Node returns the API of the node, on connections that check that the
	// peer is that node.
	Node func(nodeURL, nodeID string) (NodeCredentials, error)
	// CertLifetime bounds agents' certificates; zero is the default.
	CertLifetime time.Duration
	// SessionGrace is how long after a certificate's expiry every service that
	// relies on it has closed the sessions it opened. Zero: not known, so an
	// operator has to confirm it.
	SessionGrace time.Duration
	// Local is set in local mode.
	Local LocalKeys
	// Leases verifies the leases of worker attempts. Nil: no worker is enrolled.
	Leases domain.WorkerLeaseVerifier
	// WorkerCertMaxTTL bounds workers' certificates, besides their lease; zero
	// is the default. WorkerCertMinTTL is the shortest lifetime that the CA
	// issues; zero is the default.
	WorkerCertMaxTTL time.Duration
	WorkerCertMinTTL time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// EnrollmentService gives agents their credentials and takes them back.
type EnrollmentService struct {
	EnrollmentOptions
	store domain.Store

	// dispatching has a *sync.Mutex per enrollment, so that two calls don't
	// replace each other's token.
	dispatching sync.Map

	// workerWork wakes Run when a worker enrollment has to be cleaned up.
	workerWork chan struct{}

	readyMu sync.Mutex
	ready   map[string]readiness
}

type readiness struct {
	until time.Time
	err   error
}

// NewEnrollmentService creates an EnrollmentService. Run does its background
// work.
func NewEnrollmentService(store domain.Store, opts EnrollmentOptions) *EnrollmentService {
	if opts.CertLifetime <= 0 {
		opts.CertLifetime = DefaultAgentCertLifetime
	}
	if opts.WorkerCertMaxTTL <= 0 {
		opts.WorkerCertMaxTTL = DefaultWorkerCertMaxTTL
	}
	if opts.WorkerCertMinTTL <= 0 {
		opts.WorkerCertMinTTL = DefaultWorkerCertMinTTL
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &EnrollmentService{EnrollmentOptions: opts, store: store, workerWork: make(chan struct{}, 1), ready: map[string]readiness{}}
}

func (s *EnrollmentService) hostCSR() bool { return s.Issuer != nil && s.Nodes != nil && s.Node != nil }

// checkNode reports why no agent can be enrolled on the node now. It connects
// to the node, which must prove its identity and have a certificate of its own
// for enrollment.
func (s *EnrollmentService) checkNode(ctx context.Context, nodeURL, nodeID string) error {
	if !s.hostCSR() || !s.Nodes.Has(nodeID) || nodeURL == "" {
		return errors.New("the node is not set up for enrollment")
	}
	key := nodeID + " " + nodeURL
	s.readyMu.Lock()
	r, ok := s.ready[key]
	s.readyMu.Unlock()
	if ok && s.Now().Before(r.until) {
		return r.err
	}
	err := func() error {
		ctx, cancel := context.WithTimeout(ctx, readyTimeout)
		defer cancel()
		if err := s.Issuer.Check(ctx); err != nil {
			return err
		}
		node, err := s.Node(nodeURL, nodeID)
		if err != nil {
			return err
		}
		c, err := node.CSRIssuer(ctx)
		if err != nil {
			return err
		}
		if !c.Available || c.NodeID != nodeID {
			return fmt.Errorf("the node can't enroll (%q)", c.UnavailableReason)
		}
		return nil
	}()
	if ctx.Err() == nil {
		s.readyMu.Lock()
		s.ready[key] = readiness{s.Now().Add(readyTTL), err}
		s.readyMu.Unlock()
	}
	if err != nil {
		log.Warn("agents can't be enrolled on the node", "node_id", nodeID, "err", err)
	}
	return err
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// dispatch goes on with a pending enrollment. Errors are Hive's own; what the
// node does is in the enrollment.
func (s *EnrollmentService) dispatch(ctx context.Context, id string, replayed bool) (*domain.AgentEnrollment, error) {
	mu, _ := s.dispatching.LoadOrStore(id, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	if err := s.resolveStale(ctx, id); err != nil {
		return nil, err
	}
	e, err := s.store.GetAgentEnrollment(ctx, id)
	if err != nil || e.Status != domain.EnrollmentPending {
		return e, err
	}
	if e.Mode == domain.EnrollmentLocalKey {
		err = s.placeLocalKey(ctx, e)
	} else {
		err = s.sendToken(ctx, e, replayed)
	}
	// The CA was asked meanwhile, or the enrollment was fenced.
	if err != nil && !errors.Is(err, domain.ErrResourceChanged) {
		return nil, err
	}
	return s.store.GetAgentEnrollment(ctx, id)
}

func (s *EnrollmentService) placeLocalKey(ctx context.Context, e *domain.AgentEnrollment) error {
	if s.Local == nil {
		return refuse(codeUnavailable, "Hive isn't in local mode any more.")
	}
	if e.APIKeyID != "" {
		// An earlier call didn't get to place this one.
		if err := s.store.RevokeAPIKey(ctx, e.APIKeyID, s.Now()); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	plaintext, prefix, hash, err := hiveauth.GenerateAPIKey()
	if err != nil {
		return err
	}
	key := &domain.APIKey{ID: NewID("ak"), Name: "enrollment " + e.ID, Principal: e.AgentID, KeyPrefix: prefix, KeyHash: hash, Scopes: localKeyScopes, CreatedAt: s.Now().UTC()}
	if err := s.store.SetEnrollmentAPIKey(ctx, e.ID, key.ID); err != nil {
		return err
	}
	if err := s.store.CreateAPIKey(ctx, key); err != nil {
		return err
	}
	if err := s.Local.Write(e.AgentID, plaintext); err != nil {
		return fmt.Errorf("place the agent's API key: %w", err)
	}
	return s.store.FinishPendingEnrollment(ctx, e.ID, domain.EnrollmentEnrolled, "")
}

// sendToken asks the node to enroll, with a new single-use token.
func (s *EnrollmentService) sendToken(ctx context.Context, e *domain.AgentEnrollment, replayed bool) error {
	if signings, err := s.store.ListEnrollmentSignings(ctx, e.ID); err != nil || len(signings) > 0 {
		return err // the node has redeemed its token
	}
	outcome, err := s.deliverToken(ctx, tokenDelivery{
		nodeURL: e.NodeURL, expires: e.TokenExpires, replayed: replayed,
		request: domain.DriveEnrollment{
			IdempotencyKey: "enroll:" + e.ID, DriveID: e.DriveID, EnrollmentID: e.ID, NodeID: e.NodeID, PrincipalID: e.AgentID,
			CommonName: e.CommonName, DNSNames: []string{e.DNSName},
		},
		save: func(hash string, expires time.Time) error {
			return s.store.SetEnrollmentToken(ctx, e.ID, hash, expires)
		},
	})
	if err != nil {
		return err
	}
	switch outcome {
	case deliveryNotConfigured:
		return s.store.FinishPendingEnrollment(ctx, e.ID, domain.EnrollmentPending, "Hive isn't set up for enrollment any more.")
	case deliveryNodeUnusable:
		return s.store.FinishPendingEnrollment(ctx, e.ID, domain.EnrollmentPending, "The node can't be used.")
	case deliveryNoAnswer:
		return s.store.FinishPendingEnrollment(ctx, e.ID, domain.EnrollmentPending, "The node doesn't answer. Repeat the call with the same key.")
	case deliveryNodeStopped:
		return s.store.FinishPendingEnrollment(ctx, e.ID, domain.EnrollmentFailed, "The node gave up. Enroll the agent again with a new key.")
	case deliveryRefused:
		return s.store.FinishPendingEnrollment(ctx, e.ID, domain.EnrollmentFailed, "The node refused. Enroll the agent again with a new key.")
	}
	return nil
}

// tokenDelivery is one attempt to have a node enroll.
type tokenDelivery struct {
	nodeURL string
	// request has everything but the token.
	request domain.DriveEnrollment
	// expires is when the token that the node may have ends.
	expires time.Time
	// replayed: the node may have been asked before.
	replayed bool
	// save stores the hash of a new token before the node gets it.
	save func(hash string, expires time.Time) error
}

type deliveryOutcome int

const (
	// deliveryDone: the node works with a token.
	deliveryDone deliveryOutcome = iota
	deliveryNotConfigured
	deliveryNodeUnusable
	deliveryNoAnswer
	// deliveryNodeStopped: the node has given up, and the CA was never asked.
	deliveryNodeStopped
	deliveryRefused
)

// deliverToken asks the node to enroll. Errors are Hive's own.
func (s *EnrollmentService) deliverToken(ctx context.Context, d tokenDelivery) (deliveryOutcome, error) {
	r := d.request
	failed := func(o deliveryOutcome, err error) (deliveryOutcome, error) {
		log.Warn("have a node enroll", "enrollment_id", r.EnrollmentID, "agent_id", r.PrincipalID, "node_id", r.NodeID, "err", err)
		return o, nil
	}
	if !s.hostCSR() {
		return failed(deliveryNotConfigured, errors.New("not configured"))
	}
	node, err := s.Node(d.nodeURL, r.NodeID)
	if err != nil {
		return failed(deliveryNodeUnusable, err)
	}
	if d.replayed {
		state, err := node.DriveCredentialStatus(ctx, r.DriveID, r.EnrollmentID)
		if err != nil {
			return failed(deliveryNoAnswer, err)
		}
		switch state {
		case domain.DriveCredentialStopped:
			return deliveryNodeStopped, nil
		case domain.DriveCredentialPending:
			if s.Now().Before(d.expires) {
				return deliveryDone, nil // it is still working with its token
			}
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return 0, err
	}
	r.Token = hex.EncodeToString(raw)
	if err := d.save(hashToken(r.Token), s.Now().Add(enrollmentTokenTTL)); err != nil {
		return 0, err
	}
	if err = node.EnrollDriveCredential(ctx, r); err == nil {
		return deliveryDone, nil
	}
	if _, refused := domain.Refused(err); refused {
		return failed(deliveryRefused, err)
	}
	return failed(deliveryNoAnswer, err)
}

// certNames are the only names that a certificate may have.
type certNames struct{ commonName, dnsName string }

// parseCSR checks that the request has exactly these names.
func parseCSR(csrPEM, fingerprint string, names certNames) (*x509.CertificateRequest, error) {
	invalid := func(why string) error { return refuse(codeInvalid, "The signing request %s.", why) }
	block, rest := pem.Decode([]byte(csrPEM))
	if block == nil || block.Type != "CERTIFICATE REQUEST" || strings.TrimSpace(string(rest)) != "" {
		return nil, invalid("isn't one PEM block")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		return nil, invalid("can't be read or isn't signed by its key")
	}
	sum := sha256.Sum256(block.Bytes)
	if hex.EncodeToString(sum[:]) != fingerprint {
		return nil, invalid("doesn't have this fingerprint")
	}
	if len(csr.Subject.Names) != 1 || csr.Subject.CommonName != names.commonName ||
		len(csr.Extensions) != 1 || !hiveauth.OnlyDNSNames(csr.Extensions, 1) || !slices.Equal(csr.DNSNames, []string{names.dnsName}) {
		return nil, invalid("must have exactly the names of the enrollment and nothing else")
	}
	switch k := csr.PublicKey.(type) {
	case *ecdsa.PublicKey, ed25519.PublicKey:
	case *rsa.PublicKey:
		if k.N.BitLen() < 2048 {
			return nil, invalid("has a weak key")
		}
	default:
		return nil, invalid("has an unsupported key")
	}
	return csr, nil
}

// errOtherKey: the certificate may be somebody else's.
var errOtherKey = errors.New("the certificate has another key")

// inspectCertificate fills in what the CA issued and checks it. The serial is
// set also with an error, when the certificate could be read.
func inspectCertificate(c *domain.IssuedCertificate, names certNames, csr *x509.CertificateRequest, maxNotAfter time.Time) error {
	block, _ := pem.Decode([]byte(c.CertificatePEM))
	if block == nil || block.Type != "CERTIFICATE" {
		return errors.New("no certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return errors.New("unreadable certificate")
	}
	sum := sha256.Sum256(leaf.Raw)
	c.Serial, c.SHA256 = hex.EncodeToString(leaf.SerialNumber.Bytes()), hex.EncodeToString(sum[:])
	c.NotBefore, c.NotAfter = leaf.NotBefore.UTC(), leaf.NotAfter.UTC()
	if csr != nil {
		if !bytes.Equal(csr.RawSubjectPublicKeyInfo, leaf.RawSubjectPublicKeyInfo) {
			return errOtherKey
		}
	}
	if leaf.IsCA || leaf.Subject.CommonName != names.commonName || !slices.Equal(leaf.DNSNames, []string{names.dnsName}) || !hiveauth.OnlyDNSNames(leaf.Extensions, 1) {
		return errors.New("the certificate has other names")
	}
	if leaf.NotAfter.After(maxNotAfter) {
		return errors.New("the certificate is valid for too long")
	}
	return nil
}

// sign answers a node's request for a certificate: the one that was issued for
// exactly this request before, or a new one. The certificate is nil when the
// status isn't EnrollmentEnrolled.
func (s *EnrollmentService) sign(ctx context.Context, c domain.SigningClaim, csrPEM string) (*domain.AgentEnrollment, *domain.EnrollmentSigning, error) {
	// The node is known; anything it asks about another node's enrollment is
	// denied before its request is looked at.
	e, err := s.store.GetAgentEnrollment(ctx, c.EnrollmentID)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && (e.NodeID != c.NodeID || e.Mode != domain.EnrollmentHostCSR)) {
		return nil, nil, denied()
	}
	if err != nil {
		return nil, nil, err
	}
	if s.Issuer == nil || s.Nodes.Reserved(e.AgentID) {
		return nil, nil, denied()
	}
	csr, err := parseCSR(csrPEM, c.CSRFingerprint, certNames{e.CommonName, e.DNSName})
	if err != nil {
		return nil, nil, err
	}
	if err := s.store.LapseSignings(ctx, s.Now().Add(-enrollmentSkew)); err != nil {
		return nil, nil, err
	}
	c.Now, c.Lease, c.OperationID = s.Now(), signingLease, NewID("ca")
	c.MaxNotAfter = c.Now.Add(s.CertLifetime).Truncate(time.Second)
	// A node that goes away must not leave the outcome unknown.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signingTimeout+5*time.Second)
	defer cancel()
	e, sg, dispatch, err := s.store.BeginSigning(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case dispatch:
		if e, err = s.askCA(ctx, e, sg, csr, csrPEM); err != nil {
			return nil, nil, err
		}
	case sg == nil:
		// Another request's outcome is unknown.
		return &domain.AgentEnrollment{ID: e.ID, Status: domain.EnrollmentUnknown}, nil, nil
	case sg.State == domain.SigningDispatched && sg.LeaseUntil.After(c.Now):
		return nil, nil, &domain.OperationInProgressError{ID: sg.OperationID}
	case sg.State != domain.SigningIssued:
		if e, err = s.lookUp(ctx, e, sg); err != nil {
			return nil, nil, err
		}
	}
	if e.Status == domain.EnrollmentRevoking || e.Status == domain.EnrollmentRevoked {
		return nil, nil, denied() // fenced while the CA worked
	}
	signings, err := s.store.ListEnrollmentSignings(ctx, e.ID)
	if err != nil {
		return nil, nil, err
	}
	for _, x := range signings {
		if x.OperationID != sg.OperationID {
			continue
		}
		switch x.State {
		case domain.SigningIssued:
			if !x.RevokedAt.IsZero() {
				return nil, nil, denied()
			}
			return e, x, nil
		case domain.SigningRefused:
			return nil, nil, refuse(codeUnavailable, "The certificate authority refused the request.")
		}
	}
	return &domain.AgentEnrollment{ID: e.ID, Status: domain.EnrollmentUnknown}, nil, nil
}

// askCA has the CA sign, and records what became of it.
func (s *EnrollmentService) askCA(ctx context.Context, e *domain.AgentEnrollment, sg *domain.EnrollmentSigning, csr *x509.CertificateRequest, csrPEM string) (*domain.AgentEnrollment, error) {
	cctx, cancel := context.WithTimeout(ctx, signingTimeout)
	defer cancel()
	cert, err := s.Issuer.SignCSR(cctx, domain.CSRSigning{
		OperationID: sg.OperationID, CSRPEM: csrPEM, CommonName: e.CommonName, DNSNames: []string{e.DNSName}, NotAfter: sg.MaxNotAfter,
	})
	if err == nil {
		if err = inspectCertificate(cert, certNames{e.CommonName, e.DNSName}, csr, sg.MaxNotAfter); err == nil {
			return s.store.FinishSigning(ctx, sg.OperationID, domain.SigningIssued, cert)
		}
		log.Error("ALERT the CA issued a certificate that was not asked for; revoke it and reconcile the enrollment",
			"enrollment_id", e.ID, "agent_id", e.AgentID, "operation_id", sg.OperationID, "cert_serial", cert.Serial, "not_after", cert.NotAfter, "err", err)
		return s.store.FinishSigning(ctx, sg.OperationID, domain.SigningUnknown, nil)
	}
	log.Warn("sign agent certificate", "enrollment_id", e.ID, "agent_id", e.AgentID, "operation_id", sg.OperationID, "err", err)
	if errors.Is(err, domain.ErrIssuerRefused) {
		return s.store.FinishSigning(ctx, sg.OperationID, domain.SigningRefused, nil)
	}
	return s.lookUp(ctx, e, sg)
}

// lookUp finds out what the CA did for a signing whose answer was lost.
// Without a CA that can say it, the outcome stays unknown.
func (s *EnrollmentService) lookUp(ctx context.Context, e *domain.AgentEnrollment, sg *domain.EnrollmentSigning) (*domain.AgentEnrollment, error) {
	if l, ok := s.Issuer.(domain.OperationLookup); ok {
		cert, err := l.LookupOperation(ctx, sg.OperationID)
		if err == nil {
			if err = inspectCertificate(cert, certNames{e.CommonName, e.DNSName}, nil, sg.MaxNotAfter); err == nil {
				return s.store.FinishSigning(ctx, sg.OperationID, domain.SigningIssued, cert)
			}
		}
		log.Warn("look up a certificate operation", "enrollment_id", e.ID, "operation_id", sg.OperationID, "err", err)
	}
	return s.store.FinishSigning(ctx, sg.OperationID, domain.SigningUnknown, nil)
}

// resolveStale settles requests to the CA that a crash cut off, of one
// enrollment or of all (id empty).
func (s *EnrollmentService) resolveStale(ctx context.Context, id string) error {
	stale, err := s.store.ListStaleSignings(ctx, s.Now())
	if err != nil {
		return err
	}
	for _, sg := range stale {
		if id != "" && sg.EnrollmentID != id {
			continue
		}
		e, err := s.store.GetAgentEnrollment(ctx, sg.EnrollmentID)
		if err != nil {
			return err
		}
		if _, err := s.lookUp(ctx, e, sg); err != nil {
			return err
		}
	}
	return s.store.LapseSignings(ctx, s.Now().Add(-enrollmentSkew))
}

// advance goes on with a revocation as far as it can. The node isn't needed.
func (s *EnrollmentService) advance(ctx context.Context, id string) (*domain.AgentEnrollment, error) {
	return s.revoke(ctx, id, true)
}

// revoke is advance that only asks the node to drop the credential with retire.
func (s *EnrollmentService) revoke(ctx context.Context, id string, retire bool) (*domain.AgentEnrollment, error) {
	if err := s.resolveStale(ctx, id); err != nil {
		return nil, err
	}
	e, err := s.store.GetAgentEnrollment(ctx, id)
	if err != nil || e.Status != domain.EnrollmentRevoking {
		return e, err
	}
	if e.APIKeyID != "" {
		if err := s.store.RevokeAPIKey(ctx, e.APIKeyID, s.Now()); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		if s.Local != nil {
			if err := s.Local.Remove(e.AgentID); err != nil {
				log.Warn("remove the API key file of an agent (the key is revoked)", "agent_id", e.AgentID, "err", err)
			}
		}
	}
	signings, err := s.store.ListEnrollmentSignings(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, sg := range signings {
		if sg.State != domain.SigningIssued || !sg.RevokedAt.IsZero() || s.Now().Add(-enrollmentSkew).After(sg.Certificate.NotAfter) {
			continue
		}
		if s.Issuer == nil {
			log.Warn("a certificate can't be revoked: no CA is configured", "enrollment_id", id, "cert_serial", sg.Certificate.Serial)
			break
		}
		cctx, cancel := context.WithTimeout(ctx, signingTimeout/2)
		err := s.Issuer.RevokeSerial(cctx, sg.Certificate.Serial)
		cancel()
		if err != nil {
			log.Warn("revoke agent certificate", "enrollment_id", id, "agent_id", e.AgentID, "cert_serial", sg.Certificate.Serial, "err", err)
			break // the next one would fail the same way
		}
		if err := s.store.MarkSigningRevoked(ctx, sg.OperationID, s.Now()); err != nil {
			return nil, err
		}
	}
	if retire {
		s.retire(ctx, e)
	}
	return s.store.SettleRevocation(ctx, id, s.Now().Add(-enrollmentSkew), s.SessionGrace)
}

// retire asks the node, when it can be reached, to drop the credential.
func (s *EnrollmentService) retire(ctx context.Context, e *domain.AgentEnrollment) {
	if e.Mode != domain.EnrollmentHostCSR || e.NodeRetired || !s.hostCSR() {
		return
	}
	if err := s.retireOnNode(ctx, e); err != nil {
		log.Warn("retire drive credential (the revocation goes on without the node)", "enrollment_id", e.ID, "node_id", e.NodeID, "err", err)
		return
	}
	if err := s.store.MarkNodeRetired(context.WithoutCancel(ctx), e.ID); err != nil {
		log.Warn("record retired drive credential", "enrollment_id", e.ID, "err", err)
	}
}

// retireOnNode has the node drop the credential. One that is gone already counts
// as dropped.
func (s *EnrollmentService) retireOnNode(ctx context.Context, e *domain.AgentEnrollment) error {
	if !s.hostCSR() {
		return errors.New("Hive isn't set up for enrollment any more")
	}
	ctx, cancel := context.WithTimeout(ctx, retireTimeout)
	defer cancel()
	node, err := s.Node(e.NodeURL, e.NodeID)
	if err != nil {
		return err
	}
	err = node.RetireDriveCredential(ctx, domain.DriveRetirement{IdempotencyKey: "retire:" + e.ID, DriveID: e.DriveID, EnrollmentID: e.ID})
	if domain.RemoteStatus(err) == http.StatusNotFound {
		return nil
	}
	return err
}

// RevokeForCleanup implements AgentEnrollments. The cleanup has fenced the
// agent's enrollments already.
func (s *EnrollmentService) RevokeForCleanup(ctx context.Context, agentID, _ string) (bool, error) {
	list, err := s.store.ListAgentEnrollments(ctx, agentID, domain.EnrollmentRevoking)
	if err != nil {
		return false, err
	}
	for _, e := range list {
		if e, err = s.advance(ctx, e.ID); err != nil {
			return false, err
		}
		if e.Status != domain.EnrollmentRevoked {
			return false, nil
		}
	}
	return true, nil
}

// Run goes on with revocations and lost answers until ctx ends.
func (s *EnrollmentService) Run(ctx context.Context) {
	tick := time.NewTicker(enrollmentInterval)
	defer tick.Stop()
	for {
		s.work(ctx)
		for wait := true; wait; {
			select {
			case <-ctx.Done():
				return
			case <-s.workerWork:
				s.workWorkers(ctx)
			case <-tick.C:
				wait = false
			}
		}
	}
}

func (s *EnrollmentService) work(ctx context.Context) {
	if err := s.resolveStale(ctx, ""); err != nil && ctx.Err() == nil {
		log.Warn("settle certificate requests", "err", err)
	}
	list, err := s.store.ListAgentEnrollments(ctx, "", domain.EnrollmentRevoking)
	if err != nil && ctx.Err() == nil {
		log.Warn("list revocations", "err", err)
	}
	for _, e := range list {
		if ctx.Err() != nil {
			return
		}
		if _, err := s.advance(ctx, e.ID); err != nil {
			log.Warn("go on with a revocation", "enrollment_id", e.ID, "err", err)
		}
	}
	s.workWorkers(ctx)
}

// CheckCertificate refuses client certificates that authenticate nobody on
// Hive's ordinary routes: those of nodes, those of enrollments that ended, and
// expired ones on a connection that is still open.
func (s *EnrollmentService) CheckCertificate(ctx context.Context, cert *x509.Certificate) error {
	if s.Nodes.IsNodeCertificate(cert) {
		return errors.New("the certificate is only for node enrollment")
	}
	if s.Now().After(cert.NotAfter) {
		return errors.New("the client certificate has expired")
	}
	sum := sha256.Sum256(cert.Raw)
	fp := hex.EncodeToString(sum[:])
	fenced, err := s.store.CertificateFenced(ctx, fp)
	if err == nil && !fenced {
		fenced, err = s.store.WorkerCertificateFenced(ctx, fp)
	}
	if err != nil {
		log.Error("check client certificate", "err", err)
		return errors.New("the client certificate can't be checked now")
	}
	if fenced {
		return errors.New("the client certificate was revoked")
	}
	return nil
}
