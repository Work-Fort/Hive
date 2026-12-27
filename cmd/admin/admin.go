// SPDX-License-Identifier: Apache-2.0
package admin

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/cliclient"
	"github.com/Work-Fort/Hive/internal/config"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra"
	"github.com/Work-Fort/Hive/internal/policy"
)

type keyRecord struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Principal  string     `json:"principal"`
	KeyPrefix  string     `json:"key_prefix"`
	Scopes     []string   `json:"scopes"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	Key        string     `json:"key,omitempty"`
	OutputFile string     `json:"output_file,omitempty"`
}

// NewCmd returns the admin cobra command tree.
func NewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "admin",
		Short: "Administrative commands for Hive",
	}
	cmd.AddCommand(newKeyCmd(), newEnrollmentCmd(), newRepairLocalFlowReadCmd())
	return cmd
}

func newKeyCmd() *cobra.Command {
	var opts cliclient.Options
	var dbFlag string

	keyCmd := &cobra.Command{
		Use:   "key",
		Short: "Manage scoped API keys (hvk_)",
	}
	keyCmd.PersistentFlags().StringVar(&dbFlag, "db", "", "Database DSN for direct DB access")
	cliclient.RegisterPersistentFlags(keyCmd, &opts)

	keyCmd.AddCommand(
		newKeyCreateCmd(&opts, &dbFlag),
		newKeyListCmd(&opts, &dbFlag),
		newKeyRevokeCmd(&opts, &dbFlag),
	)
	return keyCmd
}

func newKeyCreateCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	var principal string
	var name string
	var scopes []string
	var expires time.Duration
	var outputFile string
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a scoped API key",
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Resolve(cmd)
			principal = strings.TrimSpace(principal)
			if principal == "" {
				return fmt.Errorf("--principal is required")
			}
			name = strings.TrimSpace(name)
			if name == "" {
				name = principal
			}
			cleanScopes, err := normalizeScopes(scopes)
			if err != nil {
				return err
			}
			if expires < 0 {
				return fmt.Errorf("--expires must not be negative")
			}
			var expiresAt *time.Time
			if expires > 0 {
				t := time.Now().UTC().Add(expires)
				expiresAt = &t
			}

			store, restClient, cleanup, err := openKeyBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()

			var rec keyRecord
			var rawKey string
			if restClient != nil {
				resp, err := restClient.CreateAPIKey(cmd.Context(), client.CreateAPIKeyInput{
					Name:      name,
					Principal: principal,
					Scopes:    cleanScopes,
					ExpiresAt: expiresAt,
				})
				if err != nil {
					return err
				}
				rec = recordFromClient(resp.APIKey)
				rawKey = resp.Key
			} else {
				plaintext, prefix, hash, err := hiveauth.GenerateAPIKey()
				if err != nil {
					return err
				}
				id, err := newAPIKeyID()
				if err != nil {
					return err
				}
				now := time.Now().UTC()
				k := &domain.APIKey{
					ID:        id,
					Name:      name,
					Principal: principal,
					KeyPrefix: prefix,
					KeyHash:   hash,
					Scopes:    cleanScopes,
					ExpiresAt: expiresAt,
					CreatedAt: now,
				}
				if err := store.CreateAPIKey(cmd.Context(), k); err != nil {
					return err
				}
				rec = recordFromDomain(k)
				rawKey = plaintext
			}

			if outputFile != "" {
				if err := writeKeyFile(outputFile, rawKey); err != nil {
					return err
				}
				rec.OutputFile = outputFile
			} else {
				rec.Key = rawKey
			}

			if jsonOut {
				return writeJSON(rec)
			}
			if outputFile != "" {
				fmt.Printf("Created API key %s (%s) for %s; key written to %s\n", rec.ID, rec.KeyPrefix, rec.Principal, outputFile)
			} else {
				fmt.Printf("ID: %s\nPrincipal: %s\nPrefix: %s\nScopes: %s\nKey: %s\n",
					rec.ID, rec.Principal, rec.KeyPrefix, formatScopes(rec.Scopes), rec.Key)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&principal, "principal", "", "Principal (username or agent name) bound to this key")
	cmd.Flags().StringVar(&name, "name", "", "Descriptive key name (defaults to --principal)")
	cmd.Flags().StringSliceVar(&scopes, "scope", nil, "Capability scope to attach (repeatable; empty = unscoped)")
	cmd.Flags().DurationVar(&expires, "expires", 0, "Optional TTL duration (e.g. 24h, 720h)")
	cmd.Flags().StringVar(&outputFile, "output-file", "", "Write plaintext key with 0600 permissions to file (omits secret from stdout)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func newKeyListCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	var principal string
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List scoped API keys",
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Resolve(cmd)
			store, restClient, cleanup, err := openKeyBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()

			var records []keyRecord
			if restClient != nil {
				keys, err := restClient.ListAPIKeys(cmd.Context(), strings.TrimSpace(principal))
				if err != nil {
					return err
				}
				records = make([]keyRecord, len(keys))
				for i, k := range keys {
					records[i] = recordFromClient(k)
				}
			} else {
				keys, err := store.ListAPIKeys(cmd.Context(), strings.TrimSpace(principal))
				if err != nil {
					return err
				}
				records = make([]keyRecord, len(keys))
				for i, k := range keys {
					records[i] = recordFromDomain(k)
				}
			}

			if jsonOut {
				return writeJSON(records)
			}
			if len(records) == 0 {
				fmt.Println("No API keys found.")
				return nil
			}
			for _, r := range records {
				status := "active"
				if r.RevokedAt != nil {
					status = "revoked"
				} else if r.ExpiresAt != nil && !time.Now().UTC().Before(*r.ExpiresAt) {
					status = "expired"
				}
				fmt.Printf("%s\t%s\t%s\t%s\tscopes=%s\tstatus=%s\n",
					r.ID, r.KeyPrefix, r.Principal, r.Name, formatScopes(r.Scopes), status)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&principal, "principal", "", "Filter keys by principal")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func newKeyRevokeCmd(opts *cliclient.Options, dbFlag *string) *cobra.Command {
	var jsonOut bool

	cmd := &cobra.Command{
		Use:   "revoke <id>",
		Short: "Revoke a scoped API key",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Resolve(cmd)
			id := strings.TrimSpace(args[0])
			if id == "" {
				return fmt.Errorf("api key ID is required")
			}

			store, restClient, cleanup, err := openKeyBackend(cmd, opts, *dbFlag)
			if err != nil {
				return err
			}
			defer cleanup()

			if restClient != nil {
				if err := restClient.RevokeAPIKey(cmd.Context(), id); err != nil {
					return err
				}
			} else {
				if err := store.RevokeAPIKey(cmd.Context(), id, time.Now().UTC()); err != nil {
					return err
				}
			}

			if jsonOut {
				return writeJSON(map[string]string{"id": id, "status": "revoked"})
			}
			fmt.Printf("Revoked API key %s\n", id)
			return nil
		},
	}

	cmd.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")
	return cmd
}

func openKeyBackend(cmd *cobra.Command, opts *cliclient.Options, dbFlag string) (domain.APIKeyStore, *client.Client, func(), error) {
	if cmd.Flags().Changed("db") {
		if strings.TrimSpace(dbFlag) == "" {
			return nil, nil, nil, fmt.Errorf("--db value must not be empty")
		}
		store, err := infra.Open(dbFlag)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("open database: %w", err)
		}
		return store, nil, func() { _ = store.Close() }, nil
	}

	if opts.HasRemoteConfig() {
		c, err := opts.RESTClient()
		if err != nil {
			return nil, nil, nil, err
		}
		return nil, c, func() {}, nil
	}

	dsn := strings.TrimSpace(os.Getenv("HIVE_DB"))
	if dsn == "" {
		dsn = filepath.Join(config.GetPaths().StateDir, "hive.db")
	}
	store, err := infra.Open(dsn)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open database: %w", err)
	}
	return store, nil, func() { _ = store.Close() }, nil
}

func normalizeScopes(raw []string) ([]string, error) {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !policy.IsKnownCapability(s) {
			return nil, fmt.Errorf("unknown capability scope %q", s)
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out, nil
}

func newAPIKeyID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return "ak_" + hex.EncodeToString(b), nil
}

func writeKeyFile(path, plaintext string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create output directory %q: %w", dir, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open output file %q: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("chmod output file %q: %w", path, err)
	}
	if _, err := f.WriteString(plaintext + "\n"); err != nil {
		_ = f.Close()
		return fmt.Errorf("write output file %q: %w", path, err)
	}
	return f.Close()
}

func recordFromDomain(k *domain.APIKey) keyRecord {
	scopes := k.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return keyRecord{
		ID:         k.ID,
		Name:       k.Name,
		Principal:  k.Principal,
		KeyPrefix:  k.KeyPrefix,
		Scopes:     scopes,
		ExpiresAt:  k.ExpiresAt,
		RevokedAt:  k.RevokedAt,
		LastUsedAt: k.LastUsedAt,
		CreatedAt:  k.CreatedAt,
	}
}

func recordFromClient(k client.APIKey) keyRecord {
	scopes := k.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return keyRecord{
		ID:         k.ID,
		Name:       k.Name,
		Principal:  k.Principal,
		KeyPrefix:  k.KeyPrefix,
		Scopes:     scopes,
		ExpiresAt:  k.ExpiresAt,
		RevokedAt:  k.RevokedAt,
		LastUsedAt: k.LastUsedAt,
		CreatedAt:  k.CreatedAt,
	}
}

func formatScopes(scopes []string) string {
	if len(scopes) == 0 {
		return "*"
	}
	return strings.Join(scopes, ",")
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
