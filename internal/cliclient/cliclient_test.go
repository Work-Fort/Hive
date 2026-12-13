// SPDX-License-Identifier: Apache-2.0
package cliclient

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func writeFilePerm(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestRegisterFlags_OmitsRawSecretFlags(t *testing.T) {
	var opts Options
	cmd := &cobra.Command{Use: "test"}
	RegisterFlags(cmd, &opts)

	for _, forbidden := range []string{"token", "api-key", "secret"} {
		if cmd.Flags().Lookup(forbidden) != nil {
			t.Fatalf("raw secret flag --%s must not be registered", forbidden)
		}
	}
	for _, want := range []string{"url", "host", "port", "identity", "token-file", "credentials-file", "client-cert", "client-key", "ca-cert"} {
		if cmd.Flags().Lookup(want) == nil {
			t.Errorf("expected flag --%s to be registered", want)
		}
	}
}

func TestOptions_WorkspaceWalkUpAndPrecedence(t *testing.T) {
	root := t.TempDir()
	wsDir := filepath.Join(root, "workspace")
	nestedDir := filepath.Join(wsDir, "sub", "deep")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	xdgDir := filepath.Join(root, "xdg")

	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	t.Setenv("HIVE_URL", "")
	t.Setenv("HIVE_TOKEN", "")
	t.Setenv("HIVE_TOKEN_FILE", "")
	t.Setenv("HIVE_CREDENTIALS_FILE", "")
	t.Setenv("HIVE_IDENTITY", "")
	t.Setenv("HIVE_CA_CERT", "")
	t.Setenv("HIVE_CLIENT_CERT", "")
	t.Setenv("HIVE_CLIENT_KEY", "")
	t.Setenv("HIVE_BIND", "")
	t.Setenv("HIVE_PORT", "")

	// XDG fallback files
	writeFilePerm(t, filepath.Join(xdgDir, "hive", "config.yaml"), "url: https://xdg.example.internal\nidentity: xdg-user\nca_cert: xdg-ca.pem\n", 0o600)
	writeFilePerm(t, filepath.Join(xdgDir, "hive", "identities", "xdg-only"), "hvk_xdg_token\n", 0o600)

	// Workspace .hive overrides XDG when walking up from nestedDir.
	writeFilePerm(t, filepath.Join(wsDir, ".hive", "config.yaml"), "url: https://ws.example.internal\nidentity: agent-ws\nca_cert: ca.pem\n", 0o600)
	writeFilePerm(t, filepath.Join(wsDir, ".hive", "identities", "agent-ws"), "hvk_workspace_token\n", 0o600)
	writeFilePerm(t, filepath.Join(wsDir, ".hive", "identities", "agent-override"), "hvk_override_token\n", 0o600)

	var opts Options
	cmd := &cobra.Command{Use: "test"}
	RegisterFlags(cmd, &opts)
	opts.ResolveFromDir(cmd, nestedDir)

	if opts.EffectiveURL() != "https://ws.example.internal" {
		t.Errorf("EffectiveURL = %q, want https://ws.example.internal", opts.EffectiveURL())
	}
	if opts.CACert != filepath.Join(wsDir, ".hive", "ca.pem") {
		t.Errorf("CACert = %q, want %q", opts.CACert, filepath.Join(wsDir, ".hive", "ca.pem"))
	}
	if opts.Identity != "agent-ws" {
		t.Errorf("Identity = %q, want agent-ws", opts.Identity)
	}
	tok, err := opts.ReadToken()
	if err != nil {
		t.Fatalf("ReadToken workspace identity: %v", err)
	}
	if tok != "hvk_workspace_token" {
		t.Errorf("tok = %q, want hvk_workspace_token", tok)
	}
	if wantPath := filepath.Join(wsDir, ".hive", "identities", "agent-ws"); opts.CredentialFilePath() != wantPath {
		t.Errorf("CredentialFilePath = %q, want %q", opts.CredentialFilePath(), wantPath)
	}

	// XDG identity fallback works when workspace lacks xdg-only.
	t.Setenv("HIVE_IDENTITY", "xdg-only")
	opts = Options{}
	cmd = &cobra.Command{Use: "test"}
	RegisterFlags(cmd, &opts)
	opts.ResolveFromDir(cmd, nestedDir)
	tok, err = opts.ReadToken()
	if err != nil || tok != "hvk_xdg_token" {
		t.Fatalf("XDG fallback tok=%q err=%v", tok, err)
	}

	// Precedence: --token-file > --credentials-file > HIVE_TOKEN > HIVE_TOKEN_FILE > HIVE_CREDENTIALS_FILE > identity
	tf := filepath.Join(root, "tokfile")
	cf := filepath.Join(root, "credfile")
	etf := filepath.Join(root, "envtokfile")
	ecf := filepath.Join(root, "envcredfile")
	writeFilePerm(t, tf, "hvk_flag_tokenfile\n", 0o600)
	writeFilePerm(t, cf, "hvk_flag_credfile\n", 0o600)
	writeFilePerm(t, etf, "hvk_env_tokenfile\n", 0o600)
	writeFilePerm(t, ecf, "hvk_env_credfile\n", 0o600)

	t.Setenv("HIVE_CREDENTIALS_FILE", ecf)
	opts = Options{}
	cmd = &cobra.Command{Use: "test"}
	RegisterFlags(cmd, &opts)
	opts.ResolveFromDir(cmd, nestedDir)
	if tok, _ := opts.ReadToken(); tok != "hvk_env_credfile" {
		t.Errorf("HIVE_CREDENTIALS_FILE got %q", tok)
	}

	t.Setenv("HIVE_TOKEN_FILE", etf)
	opts.ResolveFromDir(cmd, nestedDir)
	if tok, _ := opts.ReadToken(); tok != "hvk_env_tokenfile" {
		t.Errorf("HIVE_TOKEN_FILE got %q", tok)
	}

	t.Setenv("HIVE_TOKEN", "hvk_env_raw")
	opts.ResolveFromDir(cmd, nestedDir)
	if tok, _ := opts.ReadToken(); tok != "hvk_env_raw" {
		t.Errorf("HIVE_TOKEN got %q", tok)
	}

	_ = cmd.Flags().Set("credentials-file", cf)
	opts.ResolveFromDir(cmd, nestedDir)
	if tok, _ := opts.ReadToken(); tok != "hvk_flag_credfile" {
		t.Errorf("--credentials-file got %q", tok)
	}

	_ = cmd.Flags().Set("token-file", tf)
	opts.ResolveFromDir(cmd, nestedDir)
	if tok, _ := opts.ReadToken(); tok != "hvk_flag_tokenfile" {
		t.Errorf("--token-file got %q", tok)
	}
}

func TestOptions_RejectsPathTraversalIdentity(t *testing.T) {
	for _, bad := range []string{"../etc/passwd", "a/b", `a\b`, ".."} {
		opts := Options{Identity: bad}
		_, err := opts.ReadToken()
		if err == nil || !strings.Contains(err.Error(), "invalid identity name") {
			t.Errorf("Identity %q: err = %v, want invalid identity name", bad, err)
		}
	}
}
