// SPDX-License-Identifier: Apache-2.0
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"golang.org/x/sync/singleflight"
)

const (
	defaultOIDCRefreshInterval = 15 * time.Minute
	degradedRetryInterval      = 30 * time.Second
	maxOIDCResponseBytes       = 1 << 20 // 1 MiB
)

var supportedJWSAlgs = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512,
	jose.ES256, jose.ES384, jose.ES512,
	jose.PS256, jose.PS384, jose.PS512,
	jose.EdDSA,
}

// OIDCConfig configures generic OpenID Connect discovery and JWKS validation.
type OIDCConfig struct {
	Issuer string
	// JWKSURL is where to fetch the signing keys. When set, the issuer is
	// never contacted and tokens must carry exactly Issuer as iss.
	JWKSURL     string
	ClientID    string
	Audiences   []string
	GroupsClaim string
	// AgentClaim marks agent tokens as "claim=value" (for example
	// "type=agent", as in Sharkfin). A token whose claim equals value (or,
	// for a list claim, contains it) is an agent (AuthMethodOIDCAgent); every
	// other token is a human (AuthMethodOIDC). Empty: every token is a human.
	AgentClaim      string
	CACertPath      string
	CacheFile       string
	RefreshInterval time.Duration
}

// DiscoveryDoc holds the subset of OIDC discovery metadata needed by Hive.
type DiscoveryDoc struct {
	Issuer  string `json:"issuer"`
	JWKSURI string `json:"jwks_uri"`
}

type oidcDiskCache struct {
	// JWKSURL is OIDCConfig.JWKSURL at fetch time; empty with discovery.
	JWKSURL   string          `json:"jwks_url,omitempty"`
	Discovery DiscoveryDoc    `json:"discovery"`
	JWKS      json.RawMessage `json:"jwks"`
	FetchedAt time.Time       `json:"fetched_at"`
}

// OIDCProvider validates OIDC Bearer JWTs using coreos/go-oidc with a
// disk-cached JWKS KeySet so Hive remains operational across IdP outages.
type OIDCProvider struct {
	cfg              OIDCConfig
	httpClient       *http.Client
	allowedAudiences map[string]struct{}
	verifier         *oidc.IDTokenVerifier

	mu                 sync.RWMutex
	discovery          *DiscoveryDoc
	keySet             *jose.JSONWebKeySet
	lastRefreshAttempt time.Time
	sf                 singleflight.Group

	stopCh chan struct{}
	doneCh chan struct{}
	closed sync.Once
}

// NewOIDCProvider initializes an OIDCProvider. It loads any disk-cached
// discovery+JWKS first and attempts a live refresh; if the IdP is unreachable
// on startup, it logs a warning and starts cleanly using cached keys or
// retrying in the background.
func NewOIDCProvider(ctx context.Context, cfg OIDCConfig) (*OIDCProvider, error) {
	if strings.TrimSpace(cfg.Issuer) == "" {
		return nil, errors.New("oidc issuer is required")
	}
	if cfg.JWKSURL == "" {
		cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	} else if err := CheckHTTPURL(cfg.JWKSURL); err != nil {
		return nil, fmt.Errorf("oidc jwks url: %w", err)
	}
	if cfg.GroupsClaim == "" {
		cfg.GroupsClaim = "groups"
	}
	if _, _, err := ParseAgentClaim(cfg.AgentClaim); err != nil {
		return nil, err
	}
	if cfg.RefreshInterval <= 0 {
		cfg.RefreshInterval = defaultOIDCRefreshInterval
	}

	httpClient, err := NewReloadingHTTPClient(cfg.CACertPath, 10*time.Second)
	if err != nil {
		return nil, err
	}

	audiences := make(map[string]struct{})
	if a := strings.TrimSpace(cfg.ClientID); a != "" {
		audiences[a] = struct{}{}
	}
	for _, a := range cfg.Audiences {
		if a = strings.TrimSpace(a); a != "" {
			audiences[a] = struct{}{}
		}
	}

	p := &OIDCProvider{
		cfg:              cfg,
		httpClient:       httpClient,
		allowedAudiences: audiences,
		stopCh:           make(chan struct{}),
		doneCh:           make(chan struct{}),
	}
	p.verifier = oidc.NewVerifier(cfg.Issuer, p, &oidc.Config{
		SkipClientIDCheck: true, // checked against allowedAudiences (multi-client support)
	})

	if err := p.loadCache(); err != nil {
		log.Warn("oidc: failed to load disk cache", "path", cfg.CacheFile, "err", err)
	}

	fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = p.refresh(fetchCtx)
	cancel()
	if err != nil {
		if p.hasKeys() {
			log.Warn("oidc: issuer unreachable at startup, using cached JWKS", "issuer", cfg.Issuer, "err", err)
		} else {
			log.Warn("oidc: issuer unreachable at startup and no cached JWKS available; retrying in background", "issuer", cfg.Issuer, "err", err)
		}
	}

	go p.refreshLoop(ctx)
	return p, nil
}

// CheckHTTPURL verifies that raw is an absolute http or https URL. The error
// does not contain raw.
func CheckHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be an http or https URL")
	}
	return nil
}

// Close stops the background JWKS refresh goroutine and closes idle
// connections to the issuer.
func (p *OIDCProvider) Close() {
	if p == nil {
		return
	}
	p.closed.Do(func() {
		close(p.stopCh)
		<-p.doneCh
		if p.httpClient != nil {
			p.httpClient.CloseIdleConnections()
		}
	})
}

func (p *OIDCProvider) hasKeys() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.keySet != nil && len(p.keySet.Keys) > 0
}

// VerifySignature implements oidc.KeySet against the cached JSONWebKeySet,
// triggering a singleflight refresh on unknown/missing keys when rate limit allows.
func (p *OIDCProvider) VerifySignature(ctx context.Context, rawJWT string) ([]byte, error) {
	jws, err := jose.ParseSignedCompact(rawJWT, supportedJWSAlgs)
	if err != nil {
		return nil, fmt.Errorf("parse compact jws: %w", err)
	}

	p.mu.RLock()
	set := p.keySet
	lastAttempt := p.lastRefreshAttempt
	p.mu.RUnlock()

	if set != nil && len(set.Keys) > 0 {
		if payload, ok := verifyWithJWKSet(jws, set); ok {
			return payload, nil
		}
		if time.Since(lastAttempt) >= 30*time.Second {
			if err := p.refresh(ctx); err == nil {
				p.mu.RLock()
				set = p.keySet
				p.mu.RUnlock()
				if payload, ok := verifyWithJWKSet(jws, set); ok {
					return payload, nil
				}
			}
		}
		return nil, errors.New("oidc: token signature verification failed")
	}

	if time.Since(lastAttempt) >= 10*time.Second {
		if err := p.refresh(ctx); err == nil {
			p.mu.RLock()
			set = p.keySet
			p.mu.RUnlock()
			if set != nil {
				if payload, ok := verifyWithJWKSet(jws, set); ok {
					return payload, nil
				}
			}
		}
	}
	return nil, errors.New("oidc: JWKS unavailable")
}

func verifyWithJWKSet(jws *jose.JSONWebSignature, set *jose.JSONWebKeySet) ([]byte, bool) {
	var kids []string
	for _, sig := range jws.Signatures {
		if sig.Header.KeyID != "" {
			kids = append(kids, sig.Header.KeyID)
		}
	}
	if len(kids) > 0 {
		for _, kid := range kids {
			for _, k := range set.Key(kid) {
				if payload, err := jws.Verify(k); err == nil {
					return payload, true
				}
			}
		}
		return nil, false
	}
	for _, k := range set.Keys {
		if payload, err := jws.Verify(k); err == nil {
			return payload, true
		}
	}
	return nil, false
}

func (p *OIDCProvider) refreshLoop(ctx context.Context) {
	defer close(p.doneCh)
	for {
		interval := p.cfg.RefreshInterval
		if !p.hasKeys() {
			interval = degradedRetryInterval
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.stopCh:
			timer.Stop()
			return
		case <-timer.C:
			rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := p.refresh(rctx); err != nil && ctx.Err() == nil {
				log.Warn("oidc: background JWKS refresh failed", "issuer", p.cfg.Issuer, "err", err)
			}
			cancel()
		}
	}
}

func (p *OIDCProvider) refresh(ctx context.Context) error {
	_, err, _ := p.sf.Do("refresh", func() (any, error) {
		p.mu.Lock()
		p.lastRefreshAttempt = time.Now()
		p.mu.Unlock()

		doc := DiscoveryDoc{Issuer: p.cfg.Issuer, JWKSURI: p.cfg.JWKSURL}
		if p.cfg.JWKSURL == "" {
			var err error
			if doc, err = p.discover(ctx); err != nil {
				return nil, err
			}
		}

		jwksReq, err := http.NewRequestWithContext(ctx, http.MethodGet, doc.JWKSURI, nil)
		if err != nil {
			return nil, fmt.Errorf("build jwks request: %w", err)
		}
		jwksResp, err := p.httpClient.Do(jwksReq)
		if err != nil {
			return nil, fmt.Errorf("fetch jwks %s: %w", doc.JWKSURI, err)
		}
		jwksBody, readErr := io.ReadAll(io.LimitReader(jwksResp.Body, maxOIDCResponseBytes))
		jwksResp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read jwks: %w", readErr)
		}
		if jwksResp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("jwks HTTP %d", jwksResp.StatusCode)
		}

		var set jose.JSONWebKeySet
		if err := json.Unmarshal(jwksBody, &set); err != nil {
			return nil, fmt.Errorf("parse jwks: %w", err)
		}

		p.mu.Lock()
		p.discovery = &doc
		p.keySet = &set
		p.mu.Unlock()

		if err := p.saveCache(doc, jwksBody); err != nil {
			log.Warn("oidc: failed to persist disk cache", "path", p.cfg.CacheFile, "err", err)
		}
		return nil, nil
	})
	return err
}

func (p *OIDCProvider) discover(ctx context.Context) (DiscoveryDoc, error) {
	var doc DiscoveryDoc
	prov, err := oidc.NewProvider(oidc.ClientContext(ctx, p.httpClient), p.cfg.Issuer)
	if err != nil {
		return doc, fmt.Errorf("oidc discovery %s: %w", p.cfg.Issuer, err)
	}
	if err := prov.Claims(&doc); err != nil {
		return doc, fmt.Errorf("decode discovery claims: %w", err)
	}
	if doc.JWKSURI == "" {
		return doc, errors.New("discovery document missing jwks_uri")
	}
	if doc.Issuer == "" {
		doc.Issuer = p.cfg.Issuer
	}
	return doc, nil
}

func (p *OIDCProvider) loadCache() error {
	if p.cfg.CacheFile == "" {
		return nil
	}
	data, err := os.ReadFile(p.cfg.CacheFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var cached oidcDiskCache
	if err := json.Unmarshal(data, &cached); err != nil {
		return err
	}
	if len(cached.JWKS) == 0 {
		return nil
	}
	if cached.Discovery.Issuer != p.cfg.Issuer || cached.JWKSURL != p.cfg.JWKSURL {
		log.Info("oidc: ignoring cached JWKS of another issuer or JWKS URL", "path", p.cfg.CacheFile)
		return nil
	}
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(cached.JWKS, &set); err != nil {
		return err
	}

	p.mu.Lock()
	p.discovery = &cached.Discovery
	p.keySet = &set
	p.mu.Unlock()
	return nil
}

func (p *OIDCProvider) saveCache(doc DiscoveryDoc, jwksBody []byte) error {
	if p.cfg.CacheFile == "" {
		return nil
	}
	dir := filepath.Dir(p.cfg.CacheFile)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return err
	}
	payload, err := json.Marshal(oidcDiskCache{
		JWKSURL:   p.cfg.JWKSURL,
		Discovery: doc,
		JWKS:      json.RawMessage(jwksBody),
		FetchedAt: time.Now().UTC(),
	})
	if err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".oidc-cache-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, p.cfg.CacheFile)
}

// Validate implements Validator for OIDC JWTs.
func (p *OIDCProvider) Validate(ctx context.Context, rawJWT string) (Identity, error) {
	tok, err := p.verifier.Verify(ctx, rawJWT)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if tok.Subject == "" {
		return Identity{}, fmt.Errorf("%w: oidc token missing sub claim", ErrInvalidToken)
	}

	if len(p.allowedAudiences) > 0 {
		matched := false
		for _, aud := range tok.Audience {
			if _, ok := p.allowedAudiences[aud]; ok {
				matched = true
				break
			}
		}
		if !matched {
			return Identity{}, fmt.Errorf("%w: oidc token audience not allowed", ErrInvalidToken)
		}
	}

	claims := map[string]any{}
	if err := tok.Claims(&claims); err != nil {
		return Identity{}, fmt.Errorf("%w: decode oidc claims: %v", ErrInvalidToken, err)
	}

	preferredUsername, _ := claims["preferred_username"].(string)
	claimUsername, _ := claims["username"].(string)
	email, _ := claims["email"].(string)
	name, _ := claims["name"].(string)

	// Prefer preferred_username, then sub (with username/email as secondary OIDC fallbacks if preferred_username is absent).
	username := firstNonEmpty(preferredUsername, tok.Subject, claimUsername, email)
	groups := extractStringSlice(claims[p.cfg.GroupsClaim])

	method := AuthMethodOIDC
	if claimName, claimValue, _ := ParseAgentClaim(p.cfg.AgentClaim); claimName != "" && claimHasValue(claims[claimName], claimValue) {
		method = AuthMethodOIDCAgent
	}

	return Identity{
		Subject:    tok.Subject,
		Username:   username,
		Name:       firstNonEmpty(name, username),
		Groups:     groups,
		AuthMethod: method,
	}, nil
}

// ParseAgentClaim splits an OIDCConfig.AgentClaim ("claim=value") into its
// claim name and value. Empty input yields empty name and value (no agent
// tokens).
func ParseAgentClaim(spec string) (name, value string, err error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", "", nil
	}
	name, value, ok := strings.Cut(spec, "=")
	name, value = strings.TrimSpace(name), strings.TrimSpace(value)
	if !ok || name == "" || value == "" {
		return "", "", fmt.Errorf("oidc agent claim %q must be claim=value (for example type=agent)", spec)
	}
	return name, value, nil
}

// claimHasValue reports whether a claim is want, or a list containing it.
func claimHasValue(raw any, want string) bool {
	for _, v := range extractStringSlice(raw) {
		if v == want {
			return true
		}
	}
	return false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func extractStringSlice(raw any) []string {
	switch tv := raw.(type) {
	case []string:
		out := make([]string, 0, len(tv))
		for _, s := range tv {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(tv))
		for _, item := range tv {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
		return out
	case string:
		if s := strings.TrimSpace(tv); s != "" {
			return []string{s}
		}
	}
	return nil
}
