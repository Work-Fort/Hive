// SPDX-License-Identifier: GPL-3.0-or-later

// Package cliclient builds configured HTTP and Hive REST clients from CLI
// flags, workspace .hive/ discovery, XDG configuration, and environment variables.
package cliclient

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/log"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"

	"github.com/Work-Fort/Hive/client"
	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/config"
)

// Options holds common connection and auth options for Hive CLI subcommands.
// Raw secrets (--token / --api-key) are intentionally omitted from CLI flags so
// credentials never leak via process argv.
type Options struct {
	BaseURL         string
	Host            string
	Port            int
	Identity        string
	TokenFile       string
	CredentialsFile string
	ClientCert      string
	ClientKey       string
	CACert          string

	flagTokenFile       string
	flagCredentialsFile string
	remoteConfigured    bool
	wsHiveDir           string
	xdgConfigDir        string
}

type fileConfig struct {
	URL      string `yaml:"url"`
	Identity string `yaml:"identity"`
	CACert   string `yaml:"ca_cert"`
}

// RegisterFlags adds standard connection and file/env-based auth flags to cmd.
func RegisterFlags(cmd *cobra.Command, opts *Options) {
	registerFlagsOn(cmd.Flags(), opts)
}

// RegisterPersistentFlags adds standard connection and file/env-based auth
// flags to cmd.PersistentFlags so subcommands inherit them automatically.
func RegisterPersistentFlags(cmd *cobra.Command, opts *Options) {
	registerFlagsOn(cmd.PersistentFlags(), opts)
}

func registerFlagsOn(f *pflag.FlagSet, opts *Options) {
	f.StringVar(&opts.BaseURL, "url", "", "Daemon base URL (overrides --host/--port; env: HIVE_URL)")
	f.StringVar(&opts.Host, "host", config.DefaultBind, "Daemon host")
	f.IntVar(&opts.Port, "port", config.DefaultPort, "Daemon port")
	f.StringVar(&opts.Identity, "identity", "", "Identity name under .hive/identities/<name> (env: HIVE_IDENTITY)")
	f.StringVar(&opts.TokenFile, "token-file", "", "Path to file containing Bearer token or hvk_ key (env: HIVE_TOKEN_FILE)")
	f.StringVar(&opts.CredentialsFile, "credentials-file", "", "Path to credentials file containing Bearer token or hvk_ key (env: HIVE_CREDENTIALS_FILE)")
	f.StringVar(&opts.ClientCert, "client-cert", "", "Path to client TLS certificate PEM for mTLS (env: HIVE_CLIENT_CERT)")
	f.StringVar(&opts.ClientKey, "client-key", "", "Path to client TLS private key PEM for mTLS (env: HIVE_CLIENT_KEY)")
	f.StringVar(&opts.CACert, "ca-cert", "", "Path to CA bundle PEM for verifying the daemon TLS cert (env: HIVE_CA_CERT)")
}

// Resolve populates unset fields from env, workspace .hive/ discovery (walking up
// from CWD), and XDG fallback configuration.
func (o *Options) Resolve(cmd *cobra.Command) {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "."
	}
	o.ResolveFromDir(cmd, cwd)
}

// ResolveFromDir performs Resolve using startDir for workspace .hive/ walk-up.
func (o *Options) ResolveFromDir(cmd *cobra.Command, startDir string) {
	o.xdgConfigDir = config.GetPaths().ConfigDir
	o.wsHiveDir = findWorkspaceHiveDir(startDir)

	wsCfg := loadYAMLConfig(filepath.Join(o.wsHiveDir, "config.yaml"), o.wsHiveDir)
	xdgCfg := loadYAMLConfig(filepath.Join(o.xdgConfigDir, "config.yaml"), o.xdgConfigDir)

	flagChanged := func(name string) bool {
		return cmd != nil && cmd.Flags().Changed(name)
	}

	if flagChanged("token-file") {
		o.flagTokenFile = strings.TrimSpace(o.TokenFile)
	} else {
		o.flagTokenFile = ""
	}
	if flagChanged("credentials-file") {
		o.flagCredentialsFile = strings.TrimSpace(o.CredentialsFile)
	} else {
		o.flagCredentialsFile = ""
	}

	envURL := strings.TrimSpace(os.Getenv("HIVE_URL"))
	switch {
	case flagChanged("url"):
		o.BaseURL = strings.TrimSpace(o.BaseURL)
	case envURL != "":
		o.BaseURL = envURL
	case wsCfg.URL != "":
		o.BaseURL = wsCfg.URL
	case xdgCfg.URL != "":
		o.BaseURL = xdgCfg.URL
	}

	if !flagChanged("host") {
		if envBind := strings.TrimSpace(os.Getenv("HIVE_BIND")); envBind != "" {
			o.Host = envBind
		} else if b := strings.TrimSpace(viper.GetString("bind")); b != "" {
			o.Host = b
		} else if o.Host == "" {
			o.Host = config.DefaultBind
		}
	}
	if !flagChanged("port") {
		if envPort := strings.TrimSpace(os.Getenv("HIVE_PORT")); envPort != "" {
			if p, err := strconv.Atoi(envPort); err == nil && p > 0 {
				o.Port = p
			}
		} else if p := viper.GetInt("port"); p != 0 {
			o.Port = p
		} else if o.Port == 0 {
			o.Port = config.DefaultPort
		}
	}

	o.remoteConfigured = flagChanged("url") || flagChanged("host") || flagChanged("port") ||
		envURL != "" || wsCfg.URL != "" || xdgCfg.URL != ""

	envCACert := strings.TrimSpace(os.Getenv("HIVE_CA_CERT"))
	switch {
	case flagChanged("ca-cert"):
		o.CACert = strings.TrimSpace(o.CACert)
	case envCACert != "":
		o.CACert = envCACert
	case wsCfg.CACert != "":
		o.CACert = wsCfg.CACert
	case xdgCfg.CACert != "":
		o.CACert = xdgCfg.CACert
	}

	if !flagChanged("client-cert") {
		if v := strings.TrimSpace(os.Getenv("HIVE_CLIENT_CERT")); v != "" {
			o.ClientCert = v
		} else if v := strings.TrimSpace(viper.GetString("client-cert")); v != "" {
			o.ClientCert = v
		}
	}
	if !flagChanged("client-key") {
		if v := strings.TrimSpace(os.Getenv("HIVE_CLIENT_KEY")); v != "" {
			o.ClientKey = v
		} else if v := strings.TrimSpace(viper.GetString("client-key")); v != "" {
			o.ClientKey = v
		}
	}

	envIdentity := strings.TrimSpace(os.Getenv("HIVE_IDENTITY"))
	switch {
	case flagChanged("identity"):
		o.Identity = strings.TrimSpace(o.Identity)
	case envIdentity != "":
		o.Identity = envIdentity
	case wsCfg.Identity != "":
		o.Identity = wsCfg.Identity
	case xdgCfg.Identity != "":
		o.Identity = xdgCfg.Identity
	}
}

// HasRemoteConfig reports whether a target daemon URL or host/port was configured
// via flags, env, workspace .hive/config.yaml, or XDG config.yaml.
func (o *Options) HasRemoteConfig() bool {
	return o.remoteConfigured || strings.TrimSpace(o.BaseURL) != ""
}

// EffectiveURL returns the resolved daemon base URL without trailing slash.
func (o *Options) EffectiveURL() string {
	if strings.TrimSpace(o.BaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(o.BaseURL), "/")
	}
	scheme := "http"
	if o.ClientCert != "" || o.CACert != "" {
		scheme = "https"
	}
	host := o.Host
	if host == "" {
		host = config.DefaultBind
	}
	port := o.Port
	if port == 0 {
		port = config.DefaultPort
	}
	return fmt.Sprintf("%s://%s:%d", scheme, host, port)
}

// ReadToken resolves a Bearer token (OIDC JWT or hvk_ scoped API key) using
// strict precedence:
//  1. --token-file flag
//  2. --credentials-file flag
//  3. HIVE_TOKEN env var
//  4. HIVE_TOKEN_FILE env var
//  5. HIVE_CREDENTIALS_FILE env var
//  6. Workspace .hive/identities/<identity>, then XDG config/identities/<identity>
func (o *Options) ReadToken() (string, error) {
	tok, _, err := o.resolveCredential()
	return tok, err
}

// CredentialFilePath returns the resolved file path backing ReadToken, or empty
// if credentials came from HIVE_TOKEN or are unconfigured.
func (o *Options) CredentialFilePath() string {
	_, path, err := o.resolveCredential()
	if err != nil {
		return ""
	}
	return path
}

func (o *Options) resolveCredential() (token, filePath string, err error) {
	tokenFileFlag := o.flagTokenFile
	if tokenFileFlag == "" && o.xdgConfigDir == "" && strings.TrimSpace(o.TokenFile) != "" {
		tokenFileFlag = strings.TrimSpace(o.TokenFile)
	}
	if tokenFileFlag != "" {
		t, err := readCredentialFile(tokenFileFlag)
		return t, tokenFileFlag, err
	}

	credFileFlag := o.flagCredentialsFile
	if credFileFlag == "" && o.xdgConfigDir == "" && strings.TrimSpace(o.CredentialsFile) != "" {
		credFileFlag = strings.TrimSpace(o.CredentialsFile)
	}
	if credFileFlag != "" {
		t, err := readCredentialFile(credFileFlag)
		return t, credFileFlag, err
	}

	if envTok := strings.TrimSpace(os.Getenv("HIVE_TOKEN")); envTok != "" {
		return envTok, "", nil
	}
	if envTF := strings.TrimSpace(os.Getenv("HIVE_TOKEN_FILE")); envTF != "" {
		t, err := readCredentialFile(envTF)
		return t, envTF, err
	}
	if envCF := strings.TrimSpace(os.Getenv("HIVE_CREDENTIALS_FILE")); envCF != "" {
		t, err := readCredentialFile(envCF)
		return t, envCF, err
	}

	if o.Identity != "" {
		return o.resolveIdentityFile(o.Identity)
	}

	return "", "", nil
}

func (o *Options) resolveIdentityFile(identity string) (string, string, error) {
	if err := validateIdentityName(identity); err != nil {
		return "", "", err
	}
	var candidates []string
	if o.wsHiveDir != "" {
		candidates = append(candidates, filepath.Join(o.wsHiveDir, "identities", identity))
	}
	xdgDir := o.xdgConfigDir
	if xdgDir == "" {
		xdgDir = config.GetPaths().ConfigDir
	}
	candidates = append(candidates, filepath.Join(xdgDir, "identities", identity))

	for _, p := range candidates {
		info, err := os.Stat(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", "", fmt.Errorf("stat identity file %q: %w", p, err)
		}
		if info.IsDir() {
			continue
		}
		if info.Mode().Perm()&0o077 != 0 {
			log.Warn("identity file permissions are too broad; recommend 0600", "path", p, "mode", fmt.Sprintf("%04o", info.Mode().Perm()))
		}
		tok, err := readCredentialFile(p)
		if err != nil {
			return "", "", err
		}
		return tok, p, nil
	}

	if o.ClientCert != "" {
		return "", "", nil
	}
	return "", "", fmt.Errorf("identity %q credentials not found (searched: %s)", identity, strings.Join(candidates, ", "))
}

func validateIdentityName(name string) error {
	if name == "" || name == "." || name == ".." ||
		strings.ContainsAny(name, `/\`) ||
		strings.Contains(name, "..") ||
		strings.IndexByte(name, 0) >= 0 {
		return fmt.Errorf("invalid identity name %q", name)
	}
	return nil
}

func readCredentialFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read credentials file %q: %w", path, err)
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", fmt.Errorf("credentials file %q is empty", path)
	}
	return tok, nil
}

func findWorkspaceHiveDir(startDir string) string {
	dir := startDir
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err == nil {
		dir = abs
	}
	for {
		candidate := filepath.Join(dir, ".hive")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			if hasHiveArtifacts(candidate) {
				return candidate
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func hasHiveArtifacts(hiveDir string) bool {
	if _, err := os.Stat(filepath.Join(hiveDir, "config.yaml")); err == nil {
		return true
	}
	if info, err := os.Stat(filepath.Join(hiveDir, "identities")); err == nil && info.IsDir() {
		return true
	}
	return false
}

func loadYAMLConfig(path, baseDir string) fileConfig {
	if path == "" || baseDir == "" {
		return fileConfig{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fileConfig{}
	}
	var cfg fileConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		log.Warn("failed to parse config yaml", "path", path, "err", err)
		return fileConfig{}
	}
	cfg.URL = strings.TrimSpace(cfg.URL)
	cfg.Identity = strings.TrimSpace(cfg.Identity)
	cfg.CACert = strings.TrimSpace(cfg.CACert)
	if cfg.CACert != "" && !filepath.IsAbs(cfg.CACert) {
		cfg.CACert = filepath.Join(baseDir, cfg.CACert)
	}
	return cfg
}

// HTTPClient builds an *http.Client honoring mTLS client cert/key and/or CA bundle.
func (o *Options) HTTPClient(timeout time.Duration) (*http.Client, error) {
	if o.ClientCert != "" || o.ClientKey != "" {
		return hiveauth.NewMTLSHTTPClient(o.ClientCert, o.ClientKey, o.CACert, timeout)
	}
	return hiveauth.NewHTTPClient(o.CACert, timeout)
}

// RESTClient constructs a Hive Go *client.Client from Options.
func (o *Options) RESTClient() (*client.Client, error) {
	tok, err := o.ReadToken()
	if err != nil {
		return nil, err
	}
	hc, err := o.HTTPClient(30 * time.Second)
	if err != nil {
		return nil, err
	}
	return client.New(o.EffectiveURL(), tok, client.WithHTTPClient(hc)), nil
}
