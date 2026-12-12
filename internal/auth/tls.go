// SPDX-License-Identifier: GPL-3.0-or-later
package auth

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/charmbracelet/log"
)

// LoadCertPool returns a copy of the system cert pool (or an empty pool if
// unavailable) with PEM certificates from caCertPath appended when non-empty.
func LoadCertPool(caCertPath string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if caCertPath == "" {
		return pool, nil
	}
	pemBytes, err := os.ReadFile(caCertPath)
	if err != nil {
		return nil, fmt.Errorf("read CA bundle %s: %w", caCertPath, err)
	}
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("no valid PEM certificates found in %s", caCertPath)
	}
	return pool, nil
}

func buildTLSHTTPTransport(pool *x509.CertPool) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	// Leave CurvePreferences nil so Go 1.26 negotiates post-quantum X25519MLKEM768 by default.
	tr.TLSClientConfig = &tls.Config{
		RootCAs:    pool,
		MinVersion: tls.VersionTLS13,
	}
	return tr
}

// NewHTTPClient returns an *http.Client configured for TLS 1.3 (Go default
// X25519MLKEM768) trusting the system cert pool plus caCertPath (if non-empty).
func NewHTTPClient(caCertPath string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	pool, err := LoadCertPool(caCertPath)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: buildTLSHTTPTransport(pool),
	}, nil
}

// ReloadingTransport is an http.RoundTripper that dynamically reloads a
// multi-root PEM CA bundle from disk when the file changes.
type ReloadingTransport struct {
	caCertPath string
	mu         sync.RWMutex
	tr         *http.Transport
	caInfo     os.FileInfo
	caModTime  time.Time
	caSize     int64
}

// NewReloadingTransport constructs a ReloadingTransport and validates any
// configured caCertPath immediately.
func NewReloadingTransport(caCertPath string) (*ReloadingTransport, error) {
	pool, err := LoadCertPool(caCertPath)
	if err != nil {
		return nil, err
	}
	var info os.FileInfo
	var modTime time.Time
	var size int64
	if caCertPath != "" {
		info, err = os.Stat(caCertPath)
		if err != nil {
			return nil, fmt.Errorf("stat CA bundle %s: %w", caCertPath, err)
		}
		modTime = info.ModTime()
		size = info.Size()
	}
	return &ReloadingTransport{
		caCertPath: caCertPath,
		tr:         buildTLSHTTPTransport(pool),
		caInfo:     info,
		caModTime:  modTime,
		caSize:     size,
	}, nil
}

// RoundTrip checks for CA bundle updates before forwarding the request.
func (t *ReloadingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr := t.currentTransport()
	return tr.RoundTrip(req)
}

// CloseIdleConnections forwards idle connection cleanup to the active transport.
func (t *ReloadingTransport) CloseIdleConnections() {
	t.mu.RLock()
	tr := t.tr
	t.mu.RUnlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

func (t *ReloadingTransport) currentTransport() *http.Transport {
	t.mu.RLock()
	tr := t.tr
	prevInfo := t.caInfo
	prevMod := t.caModTime
	prevSize := t.caSize
	t.mu.RUnlock()

	if t.caCertPath == "" {
		return tr
	}

	stat, err := os.Stat(t.caCertPath)
	if err != nil {
		log.Warn("tls: stat CA bundle failed; keeping active roots", "path", t.caCertPath, "err", err)
		return tr
	}
	if !fileChanged(stat, prevInfo, prevMod, prevSize) {
		return tr
	}

	var oldTr *http.Transport
	t.mu.Lock()
	if !fileChanged(stat, t.caInfo, t.caModTime, t.caSize) {
		cur := t.tr
		t.mu.Unlock()
		return cur
	}
	pool, err := LoadCertPool(t.caCertPath)
	if err != nil {
		log.Warn("tls: reload CA bundle failed; keeping active roots", "path", t.caCertPath, "err", err)
		cur := t.tr
		t.mu.Unlock()
		return cur
	}
	oldTr = t.tr
	t.tr = buildTLSHTTPTransport(pool)
	t.caInfo = stat
	t.caModTime = stat.ModTime()
	t.caSize = stat.Size()
	tr = t.tr
	t.mu.Unlock()

	if oldTr != nil {
		oldTr.CloseIdleConnections()
	}
	return tr
}

// NewReloadingHTTPClient returns an *http.Client using ReloadingTransport so
// multi-root CA bundle updates take effect without restarting the process.
func NewReloadingHTTPClient(caCertPath string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	rt, err := NewReloadingTransport(caCertPath)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: rt,
	}, nil
}

func fileChanged(cur, prev os.FileInfo, prevMTime time.Time, prevSize int64) bool {
	if cur == nil || prev == nil {
		return true
	}
	return !cur.ModTime().Equal(prevMTime) || cur.Size() != prevSize || !os.SameFile(cur, prev)
}
