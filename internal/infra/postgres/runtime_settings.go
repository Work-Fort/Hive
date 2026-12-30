// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: shared verbatim (modulo package clause and the lock statement) with
// internal/infra/sqlite/runtime_settings.go.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

// The settings with a one-time import (setting_imports).
const (
	importRuntimeEnv = "runtime-env"
	importKeepers    = "keepers"
)

// settingTx runs fn in a transaction that no other write of these settings
// or import runs beside.
func (s *Store) settingTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	if settingImportsLock != "" {
		if _, err := tx.ExecContext(ctx, settingImportsLock); err != nil {
			return fmt.Errorf("lock setting imports: %w", err)
		}
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func importEnded(ctx context.Context, q rowQuerier, setting string) (bool, error) {
	var n int
	if err := q.QueryRowContext(ctx, profileQ("SELECT COUNT(*) FROM setting_imports WHERE setting = ?"), setting).Scan(&n); err != nil {
		return false, fmt.Errorf("read setting import: %w", err)
	}
	return n > 0, nil
}

func endImport(ctx context.Context, tx *sql.Tx, setting string, now time.Time) error {
	if _, err := tx.ExecContext(ctx, profileQ("INSERT INTO setting_imports (setting, ended_at) VALUES (?, ?) ON CONFLICT (setting) DO NOTHING"),
		setting, profileTS(now)); err != nil {
		return fmt.Errorf("end setting import: %w", err)
	}
	return nil
}

// ListRuntimeEnv returns every entry ordered by runtime.
func (s *Store) ListRuntimeEnv(ctx context.Context) ([]*domain.RuntimeEnv, error) {
	// One statement, so that no write is half seen.
	rows, err := s.db.QueryContext(ctx, "SELECT e.runtime, e.updated_by, e.created_at, e.updated_at, v.env_key, v.env_value "+
		"FROM runtime_env e LEFT JOIN runtime_env_vars v ON v.runtime = e.runtime")
	if err != nil {
		return nil, fmt.Errorf("list runtime env: %w", err)
	}
	defer rows.Close()
	byRuntime := map[string]*domain.RuntimeEnv{}
	out := []*domain.RuntimeEnv{}
	for rows.Next() {
		var e domain.RuntimeEnv
		var key, value sql.NullString
		if err := rows.Scan(&e.Runtime, &e.UpdatedBy, profileTime{&e.CreatedAt}, profileTime{&e.UpdatedAt}, &key, &value); err != nil {
			return nil, fmt.Errorf("scan runtime env: %w", err)
		}
		entry := byRuntime[e.Runtime]
		if entry == nil {
			entry = &e
			entry.Env = map[string]string{}
			byRuntime[e.Runtime] = entry
			out = append(out, entry)
		}
		if key.Valid {
			entry.Env[key.String] = value.String
		}
	}
	// Sorted here: the order of the database depends on its collation.
	slices.SortFunc(out, func(a, b *domain.RuntimeEnv) int { return cmp.Compare(a.Runtime, b.Runtime) })
	return out, rows.Err()
}

// PutRuntimeEnv creates or replaces the entry of e's runtime.
func (s *Store) PutRuntimeEnv(ctx context.Context, e *domain.RuntimeEnv) error {
	if err := e.Normalize(); err != nil {
		return err
	}
	now := time.Now().UTC()
	return s.settingTx(ctx, func(tx *sql.Tx) error {
		if err := putRuntimeEnv(ctx, tx, e, now); err != nil {
			return err
		}
		return endImport(ctx, tx, importRuntimeEnv, now)
	})
}

func putRuntimeEnv(ctx context.Context, tx *sql.Tx, e *domain.RuntimeEnv, now time.Time) error {
	if err := tx.QueryRowContext(ctx, profileQ("INSERT INTO runtime_env (runtime, updated_by, created_at, updated_at) VALUES (?, ?, ?, ?) "+
		"ON CONFLICT (runtime) DO UPDATE SET updated_by = excluded.updated_by, updated_at = excluded.updated_at RETURNING created_at, updated_at"),
		e.Runtime, e.UpdatedBy, profileTS(now), profileTS(now)).Scan(profileTime{&e.CreatedAt}, profileTime{&e.UpdatedAt}); err != nil {
		return fmt.Errorf("put runtime env: %w", err)
	}
	if _, err := tx.ExecContext(ctx, profileQ("DELETE FROM runtime_env_vars WHERE runtime = ?"), e.Runtime); err != nil {
		return fmt.Errorf("replace runtime env: %w", err)
	}
	for _, k := range e.Names() {
		if _, err := tx.ExecContext(ctx, profileQ("INSERT INTO runtime_env_vars (runtime, env_key, env_value) VALUES (?, ?, ?)"),
			e.Runtime, k, e.Env[k]); err != nil {
			return fmt.Errorf("put runtime env variable %s: %w", k, err)
		}
	}
	return nil
}

// DeleteRuntimeEnv deletes the entry of runtime.
func (s *Store) DeleteRuntimeEnv(ctx context.Context, runtime string) error {
	runtime, err := domain.NormalizeRuntimeEnvName(runtime)
	if err != nil {
		return err
	}
	return s.settingTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, profileQ("DELETE FROM runtime_env WHERE runtime = ?"), runtime)
		if err != nil {
			return fmt.Errorf("delete runtime env: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: runtime environment %s", domain.ErrNotFound, runtime)
		}
		return endImport(ctx, tx, importRuntimeEnv, time.Now().UTC())
	})
}

// RuntimeEnvImported reports whether the one-time import is over.
func (s *Store) RuntimeEnvImported(ctx context.Context) (bool, error) {
	return importEnded(ctx, s.db, importRuntimeEnv)
}

// ImportRuntimeEnv stores envs unless the one-time import is over.
func (s *Store) ImportRuntimeEnv(ctx context.Context, envs []*domain.RuntimeEnv) (bool, error) {
	if len(envs) == 0 {
		return false, nil
	}
	imported := false
	err := s.settingTx(ctx, func(tx *sql.Tx) error {
		if ended, err := importEnded(ctx, tx, importRuntimeEnv); err != nil || ended {
			return err
		}
		if err := domain.NormalizeRuntimeEnvs(envs); err != nil {
			return err
		}
		now := time.Now().UTC()
		for _, e := range envs {
			if err := putRuntimeEnv(ctx, tx, e, now); err != nil {
				return err
			}
		}
		imported = true
		return endImport(ctx, tx, importRuntimeEnv, now)
	})
	return imported && err == nil, err
}

// GetKeeperSettings returns the default keepers.
func (s *Store) GetKeeperSettings(ctx context.Context) (domain.KeeperSettings, error) {
	return getKeeperSettings(ctx, s.db)
}

func getKeeperSettings(ctx context.Context, q rowQuerier) (domain.KeeperSettings, error) {
	var k domain.KeeperSettings
	err := q.QueryRowContext(ctx, "SELECT default_keeper, default_login_keeper FROM keeper_settings WHERE id = 1").Scan(&k.DefaultKeeper, &k.DefaultLoginKeeper)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.KeeperSettings{}, fmt.Errorf("get keeper settings: %w", err)
	}
	return k, nil
}

// UpdateKeeperSettings applies u and returns the result.
func (s *Store) UpdateKeeperSettings(ctx context.Context, u domain.KeeperSettingsUpdate, updatedBy string) (domain.KeeperSettings, error) {
	if err := u.Validate(); err != nil {
		return domain.KeeperSettings{}, err
	}
	if u.Empty() {
		return s.GetKeeperSettings(ctx)
	}
	var k domain.KeeperSettings
	err := s.settingTx(ctx, func(tx *sql.Tx) (err error) {
		k, err = updateKeeperSettings(ctx, tx, u, updatedBy)
		return err
	})
	return k, err
}

// updateKeeperSettings stores u, which is valid and not empty, and ends the
// one-time import.
func updateKeeperSettings(ctx context.Context, tx *sql.Tx, u domain.KeeperSettingsUpdate, updatedBy string) (domain.KeeperSettings, error) {
	k, err := getKeeperSettings(ctx, tx)
	if err != nil {
		return k, err
	}
	k = u.Apply(k)
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, profileQ("INSERT INTO keeper_settings (id, default_keeper, default_login_keeper, updated_by, updated_at) VALUES (1, ?, ?, ?, ?) "+
		"ON CONFLICT (id) DO UPDATE SET default_keeper = excluded.default_keeper, default_login_keeper = excluded.default_login_keeper, "+
		"updated_by = excluded.updated_by, updated_at = excluded.updated_at"),
		k.DefaultKeeper, k.DefaultLoginKeeper, updatedBy, profileTS(now)); err != nil {
		return k, fmt.Errorf("put keeper settings: %w", err)
	}
	return k, endImport(ctx, tx, importKeepers, now)
}

// KeeperSettingsImported reports whether the one-time import is over.
func (s *Store) KeeperSettingsImported(ctx context.Context) (bool, error) {
	return importEnded(ctx, s.db, importKeepers)
}

// ImportKeeperSettings stores k unless the one-time import is over.
func (s *Store) ImportKeeperSettings(ctx context.Context, k domain.KeeperSettings, updatedBy string) (bool, error) {
	k = k.Trimmed()
	if k == (domain.KeeperSettings{}) {
		return false, nil
	}
	imported := false
	err := s.settingTx(ctx, func(tx *sql.Tx) error {
		if ended, err := importEnded(ctx, tx, importKeepers); err != nil || ended {
			return err
		}
		if err := k.Update().Validate(); err != nil {
			return err
		}
		imported = true
		_, err := updateKeeperSettings(ctx, tx, k.Update(), updatedBy)
		return err
	})
	return imported && err == nil, err
}
