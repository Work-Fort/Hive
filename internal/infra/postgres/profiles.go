// SPDX-License-Identifier: Apache-2.0
package postgres

// NOTE: this file is shared verbatim (modulo the package clause) with
// internal/infra/postgres/profiles.go. Dialect differences live in
// profiles_dialect.go.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Work-Fort/Hive/internal/domain"
)

type rowScanner interface{ Scan(dest ...any) error }

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// --- provider accounts ---

const providerAccountCols = "name, kind, base_url, credential_ref, runtime, harness, provider, description, " +
	"tier, routable, allot_provider, allot_account, keeper, created_at, updated_at"

func scanProviderAccount(row rowScanner) (*domain.ProviderAccount, error) {
	var a domain.ProviderAccount
	if err := row.Scan(&a.Name, &a.Kind, &a.BaseURL, &a.CredentialRef, &a.Runtime, &a.Harness, &a.Provider,
		&a.Description, &a.Tier, &a.Routable, &a.AllotProvider, &a.AllotAccount, &a.Keeper,
		profileTime{&a.CreatedAt}, profileTime{&a.UpdatedAt}); err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) CreateProviderAccount(ctx context.Context, a *domain.ProviderAccount) error {
	now := time.Now().UTC()
	a.CreatedAt, a.UpdatedAt = now, now
	_, err := s.db.ExecContext(ctx, profileQ(
		"INSERT INTO provider_accounts ("+providerAccountCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		a.Name, a.Kind, a.BaseURL, a.CredentialRef, a.Runtime, a.Harness, a.Provider, a.Description,
		domain.NormalizeAccountTier(a.Tier), a.Routable, a.AllotProvider, a.AllotAccount, a.Keeper,
		profileTS(now), profileTS(now))
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: provider account %q", domain.ErrAlreadyExists, a.Name)
		}
		return fmt.Errorf("insert provider account: %w", err)
	}
	return nil
}

func (s *Store) GetProviderAccount(ctx context.Context, name string) (*domain.ProviderAccount, error) {
	a, err := scanProviderAccount(s.db.QueryRowContext(ctx, profileQ(
		"SELECT "+providerAccountCols+" FROM provider_accounts WHERE name = ?"), name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: provider account %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("get provider account: %w", err)
	}
	return a, nil
}

func (s *Store) ListProviderAccounts(ctx context.Context) ([]*domain.ProviderAccount, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+providerAccountCols+" FROM provider_accounts ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("list provider accounts: %w", err)
	}
	defer rows.Close()
	out := []*domain.ProviderAccount{}
	for rows.Next() {
		a, err := scanProviderAccount(rows)
		if err != nil {
			return nil, fmt.Errorf("scan provider account: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProviderAccount(ctx context.Context, a *domain.ProviderAccount) error {
	a.UpdatedAt = time.Now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	var oldKind, oldKeeper string
	err = tx.QueryRowContext(ctx, profileQ("SELECT kind, keeper FROM provider_accounts WHERE name = ?"+profileForUpdate), a.Name).
		Scan(&oldKind, &oldKeeper)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: provider account %q", domain.ErrNotFound, a.Name)
	}
	if err != nil {
		return fmt.Errorf("get provider account: %w", err)
	}
	if _, err := tx.ExecContext(ctx, profileQ(
		`UPDATE provider_accounts SET kind = ?, base_url = ?, credential_ref = ?, runtime = ?, harness = ?,
		 provider = ?, description = ?, tier = ?, routable = ?, allot_provider = ?, allot_account = ?,
		 keeper = ?, updated_at = ? WHERE name = ?`),
		a.Kind, a.BaseURL, a.CredentialRef, a.Runtime, a.Harness, a.Provider, a.Description,
		domain.NormalizeAccountTier(a.Tier), a.Routable, a.AllotProvider, a.AllotAccount,
		a.Keeper, profileTS(a.UpdatedAt), a.Name); err != nil {
		return fmt.Errorf("update provider account: %w", err)
	}
	// A new kind or keeper invalidates the sign-in.
	if oldKind != a.Kind || oldKeeper != a.Keeper {
		if _, err := tx.ExecContext(ctx, profileQ("DELETE FROM account_sign_ins WHERE account = ?"), a.Name); err != nil {
			return fmt.Errorf("delete account sign-in: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func (s *Store) DeleteProviderAccount(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, profileQ("DELETE FROM provider_accounts WHERE name = ?"), name)
	if err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: provider account %q is referenced by a profile", domain.ErrHasDependencies, name)
		}
		return fmt.Errorf("delete provider account: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: provider account %q", domain.ErrNotFound, name)
	}
	return nil
}

// --- model presets ---

const modelPresetCols = "name, provider_pattern, model_pattern, priority, settings, description, hidden, hidden_since, tier, created_at, updated_at"

func scanModelPreset(row rowScanner) (*domain.ModelPreset, error) {
	var p domain.ModelPreset
	var settings string
	var hiddenSince any
	if err := row.Scan(&p.Name, &p.ProviderPattern, &p.ModelPattern, &p.Priority, &settings, &p.Description, &p.Hidden,
		&hiddenSince, &p.Tier, profileTime{&p.CreatedAt}, profileTime{&p.UpdatedAt}); err != nil {
		return nil, err
	}
	if hiddenSince != nil {
		var t time.Time
		if err := (profileTime{&t}).Scan(hiddenSince); err != nil {
			return nil, fmt.Errorf("scan hidden_since of preset %q: %w", p.Name, err)
		}
		p.HiddenSince = &t
	}
	m, err := domain.DecodeSettings(settings)
	if err != nil {
		return nil, fmt.Errorf("decode preset settings: %w", err)
	}
	p.Settings = m
	return &p, nil
}

func (s *Store) CreateModelPreset(ctx context.Context, p *domain.ModelPreset) error {
	settings, err := domain.EncodeSettings(p.Settings)
	if err != nil {
		return fmt.Errorf("encode preset settings: %w", err)
	}
	now := time.Now().UTC()
	p.CreatedAt, p.UpdatedAt = now, now
	var hiddenSince any
	p.HiddenSince = nil
	if p.Hidden {
		hiddenSince = profileTS(now)
		p.HiddenSince = &now
	}
	_, err = s.db.ExecContext(ctx, profileQ(
		"INSERT INTO model_presets ("+modelPresetCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		p.Name, p.ProviderPattern, p.ModelPattern, p.Priority, settings, p.Description, p.Hidden, hiddenSince, string(p.Tier), profileTS(now), profileTS(now))
	if err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: model preset %q", domain.ErrAlreadyExists, p.Name)
		}
		return fmt.Errorf("insert model preset: %w", err)
	}
	return nil
}

func (s *Store) GetModelPreset(ctx context.Context, name string) (*domain.ModelPreset, error) {
	p, err := scanModelPreset(s.db.QueryRowContext(ctx, profileQ(
		"SELECT "+modelPresetCols+" FROM model_presets WHERE name = ?"), name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: model preset %q", domain.ErrNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("get model preset: %w", err)
	}
	return p, nil
}

func (s *Store) ListModelPresets(ctx context.Context) ([]*domain.ModelPreset, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+modelPresetCols+" FROM model_presets ORDER BY priority, name")
	if err != nil {
		return nil, fmt.Errorf("list model presets: %w", err)
	}
	defer rows.Close()
	out := []*domain.ModelPreset{}
	for rows.Next() {
		p, err := scanModelPreset(rows)
		if err != nil {
			return nil, fmt.Errorf("scan model preset: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateModelPreset(ctx context.Context, p *domain.ModelPreset) error {
	settings, err := domain.EncodeSettings(p.Settings)
	if err != nil {
		return fmt.Errorf("encode preset settings: %w", err)
	}
	p.UpdatedAt = time.Now().UTC()
	res, err := s.db.ExecContext(ctx, profileQ(
		`UPDATE model_presets SET provider_pattern = ?, model_pattern = ?, priority = ?, settings = ?,
		 description = ?, hidden = ?, tier = ?,
		 hidden_since = CASE WHEN ? THEN COALESCE(hidden_since, ?) ELSE NULL END,
		 updated_at = ? WHERE name = ?`),
		p.ProviderPattern, p.ModelPattern, p.Priority, settings, p.Description, p.Hidden, string(p.Tier),
		p.Hidden, profileTS(p.UpdatedAt), profileTS(p.UpdatedAt), p.Name)
	if err != nil {
		return fmt.Errorf("update model preset: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: model preset %q", domain.ErrNotFound, p.Name)
	}
	return nil
}

func (s *Store) DeleteModelPreset(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, profileQ("DELETE FROM model_presets WHERE name = ?"), name)
	if err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: model preset %q is referenced by a profile", domain.ErrHasDependencies, name)
		}
		return fmt.Errorf("delete model preset: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: model preset %q", domain.ErrNotFound, name)
	}
	return nil
}

// --- discovered models ---

func (s *Store) AddDiscoveredModels(ctx context.Context, account string, models []domain.DiscoveredModel, maxTotal int) (int, error) {
	return s.ReportDiscoveredModels(ctx, account, models, maxTotal, false)
}

// ReportDiscoveredModels is AddDiscoveredModels; with complete, every other
// model of the account is marked unavailable in the same transaction.
func (s *Store) ReportDiscoveredModels(ctx context.Context, account string, models []domain.DiscoveredModel, maxTotal int, complete bool) (int, error) {
	if complete && len(models) == 0 {
		return 0, fmt.Errorf("%w: a complete model report must list at least one model", domain.ErrInvalidProfile)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	// Lock the account row (Postgres) so concurrent additions cannot
	// overshoot maxTotal.
	var locked string
	err = tx.QueryRowContext(ctx, profileQ("SELECT name FROM provider_accounts WHERE name = ?"+profileForUpdate), account).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: provider account %q", domain.ErrNotFound, account)
	}
	if err != nil {
		return 0, fmt.Errorf("check provider account: %w", err)
	}

	existing := map[string]struct{}{}
	rows, err := tx.QueryContext(ctx, profileQ("SELECT model_id FROM discovered_models WHERE account = ?"), account)
	if err != nil {
		return 0, fmt.Errorf("list discovered models: %w", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan discovered model: %w", err)
		}
		existing[id] = struct{}{}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	added := 0
	seen := map[string]struct{}{}
	for _, m := range models {
		if _, ok := existing[m.ModelID]; ok {
			continue
		}
		if _, ok := seen[m.ModelID]; ok {
			continue
		}
		seen[m.ModelID] = struct{}{}
		added++
	}
	if maxTotal > 0 && len(existing)+added > maxTotal {
		return 0, fmt.Errorf("%w: account %q would hold %d models (max %d)",
			domain.ErrInvalidProfile, account, len(existing)+added, maxTotal)
	}

	now := profileTS(time.Now().UTC())
	for _, m := range models {
		settings, err := domain.EncodeSettings(m.DefaultSettings)
		if err != nil {
			return 0, fmt.Errorf("encode default settings: %w", err)
		}
		features, err := domain.EncodeFeatures(m.Features)
		if err != nil {
			return 0, fmt.Errorf("encode features: %w", err)
		}
		if _, err := tx.ExecContext(ctx, profileQ(
			`INSERT INTO discovered_models (account, model_id, display_name, context_window, context_window_known,
			   max_context_window, auto_compact_token_limit, effective_context_window_percent, default_settings, features,
			   canonical_model, allot_group, discovered_at, last_seen_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (account, model_id) DO UPDATE SET
			   display_name = CASE WHEN ? AND excluded.display_name = '' THEN discovered_models.display_name ELSE excluded.display_name END,
			   context_window = CASE WHEN ? AND NOT excluded.context_window_known THEN discovered_models.context_window ELSE excluded.context_window END,
			   context_window_known = excluded.context_window_known OR (? AND discovered_models.context_window_known),
			   max_context_window = CASE WHEN ? AND excluded.max_context_window IS NULL THEN discovered_models.max_context_window ELSE excluded.max_context_window END,
			   auto_compact_token_limit = CASE WHEN ? AND excluded.auto_compact_token_limit IS NULL THEN discovered_models.auto_compact_token_limit ELSE excluded.auto_compact_token_limit END,
			   effective_context_window_percent = CASE WHEN ? AND excluded.effective_context_window_percent IS NULL THEN discovered_models.effective_context_window_percent ELSE excluded.effective_context_window_percent END,
			   default_settings = CASE WHEN ? AND excluded.default_settings = '{}' THEN discovered_models.default_settings ELSE excluded.default_settings END,
			   features = CASE WHEN ? AND excluded.features = '[]' THEN discovered_models.features ELSE excluded.features END,
			   canonical_model = CASE WHEN excluded.canonical_model = '' THEN discovered_models.canonical_model ELSE excluded.canonical_model END,
			   allot_group = CASE WHEN excluded.allot_group = '' THEN discovered_models.allot_group ELSE excluded.allot_group END,
			   last_seen_at = excluded.last_seen_at,
			   unavailable_since = NULL`),
			account, m.ModelID, m.DisplayName, m.ContextWindow, m.ContextWindowKnown || m.ContextWindow > 0,
			m.MaxContextWindow, m.AutoCompactTokenLimit, m.EffectiveContextWindowPercent,
			settings, features, m.CanonicalModel, m.AllotGroup, now, now,
			complete, complete, complete, complete, complete, complete, complete, complete); err != nil {
			return 0, fmt.Errorf("upsert discovered model: %w", err)
		}
	}
	if complete {
		reported := map[string]struct{}{}
		for _, m := range models {
			reported[m.ModelID] = struct{}{}
		}
		for id := range existing {
			if _, ok := reported[id]; ok {
				continue
			}
			// Keep the first time a model went missing.
			if _, err := tx.ExecContext(ctx, profileQ(
				`UPDATE discovered_models SET unavailable_since = ?
				 WHERE account = ? AND model_id = ? AND unavailable_since IS NULL`), now, account, id); err != nil {
				return 0, fmt.Errorf("mark model unavailable: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return added, nil
}

func (s *Store) ListDiscoveredModels(ctx context.Context, account string) ([]*domain.DiscoveredModel, error) {
	rows, err := s.db.QueryContext(ctx, profileQ(
		`SELECT account, model_id, display_name, context_window, context_window_known,
			   max_context_window, auto_compact_token_limit, effective_context_window_percent, default_settings, features, canonical_model, allot_group,
		   discovered_at, last_seen_at, unavailable_since
		 FROM discovered_models WHERE account = ? ORDER BY model_id`), account)
	if err != nil {
		return nil, fmt.Errorf("list discovered models: %w", err)
	}
	defer rows.Close()
	out := []*domain.DiscoveredModel{}
	for rows.Next() {
		var m domain.DiscoveredModel
		var settings, features string
		var unavailable any
		if err := rows.Scan(&m.Account, &m.ModelID, &m.DisplayName, &m.ContextWindow, &m.ContextWindowKnown,
			&m.MaxContextWindow, &m.AutoCompactTokenLimit, &m.EffectiveContextWindowPercent, &settings, &features,
			&m.CanonicalModel, &m.AllotGroup, profileTime{&m.DiscoveredAt}, profileTime{&m.LastSeenAt}, &unavailable); err != nil {
			return nil, fmt.Errorf("scan discovered model: %w", err)
		}
		if unavailable != nil {
			var t time.Time
			if err := (profileTime{&t}).Scan(unavailable); err != nil {
				return nil, fmt.Errorf("scan unavailable_since of %q: %w", m.ModelID, err)
			}
			m.UnavailableSince = &t
		}
		if m.DefaultSettings, err = domain.DecodeSettings(settings); err != nil {
			return nil, fmt.Errorf("decode default settings of %q: %w", m.ModelID, err)
		}
		if m.Features, err = domain.DecodeFeatures(features); err != nil {
			return nil, fmt.Errorf("decode features of %q: %w", m.ModelID, err)
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

// --- credential inventory ---

func (s *Store) ReplaceCredentialInventory(ctx context.Context, source string, refs []string, seenAt time.Time) ([]*domain.CredentialRefEntry, error) {
	if err := domain.ValidateCredentialSource(source); err != nil {
		return nil, err
	}
	refs, err := domain.NormalizeCredentialRefs(refs)
	if err != nil {
		return nil, err
	}
	// PostgreSQL stores microseconds; return exactly what a later list does.
	seenAt = seenAt.UTC().Truncate(time.Microsecond)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	// Serialize writers: concurrent replacements must not merge their refs.
	if credentialInventoryLock != "" {
		if _, err := tx.ExecContext(ctx, credentialInventoryLock); err != nil {
			return nil, fmt.Errorf("lock credential inventory: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, profileQ("DELETE FROM credential_inventory WHERE source = ?"), source); err != nil {
		return nil, fmt.Errorf("clear credential inventory: %w", err)
	}
	out := make([]*domain.CredentialRefEntry, len(refs))
	for i, ref := range refs {
		if _, err := tx.ExecContext(ctx, profileQ(
			"INSERT INTO credential_inventory (source, ref, last_seen_at) VALUES (?, ?, ?)"),
			source, ref, profileTS(seenAt)); err != nil {
			return nil, fmt.Errorf("insert credential ref: %w", err)
		}
		out[i] = &domain.CredentialRefEntry{Source: source, Ref: ref, LastSeenAt: seenAt}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return out, nil
}

func (s *Store) ListCredentialInventory(ctx context.Context, source string) ([]*domain.CredentialRefEntry, error) {
	q := "SELECT source, ref, last_seen_at FROM credential_inventory"
	var args []any
	if source != "" {
		if err := domain.ValidateCredentialSource(source); err != nil {
			return nil, err
		}
		q += " WHERE source = ?"
		args = append(args, source)
	}
	rows, err := s.db.QueryContext(ctx, profileQ(q), args...)
	if err != nil {
		return nil, fmt.Errorf("list credential inventory: %w", err)
	}
	defer rows.Close()
	out := []*domain.CredentialRefEntry{}
	for rows.Next() {
		var e domain.CredentialRefEntry
		if err := rows.Scan(&e.Source, &e.Ref, profileTime{&e.LastSeenAt}); err != nil {
			return nil, fmt.Errorf("scan credential ref: %w", err)
		}
		out = append(out, &e)
	}
	// Sorted here, not in SQL: PostgreSQL's order depends on its collation.
	slices.SortFunc(out, func(a, b *domain.CredentialRefEntry) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.Ref, b.Ref))
	})
	return out, rows.Err()
}

// --- agent / team profiles ---

func scanProfileSpec(row rowScanner, ownerID *string) (*domain.ProfileSpec, error) {
	var spec domain.ProfileSpec
	var account, preset sql.NullString
	var settings, routing string
	if err := row.Scan(ownerID, &account, &preset, &spec.Model, &settings, &routing, &spec.UpdatedBy,
		profileTime{&spec.UpdatedAt}); err != nil {
		return nil, err
	}
	spec.Account, spec.Preset = account.String, preset.String
	m, err := domain.DecodeSettings(settings)
	if err != nil {
		return nil, fmt.Errorf("decode profile settings: %w", err)
	}
	spec.Settings = m
	if spec.Routing, err = domain.DecodeRouting(routing); err != nil {
		return nil, fmt.Errorf("decode profile routing: %w", err)
	}
	return &spec, nil
}

func (s *Store) getProfile(ctx context.Context, table, keyCol, id string) (string, *domain.ProfileSpec, error) {
	var owner string
	spec, err := scanProfileSpec(s.db.QueryRowContext(ctx, profileQ(
		"SELECT "+keyCol+", account, preset, model, settings, routing, updated_by, updated_at FROM "+table+" WHERE "+keyCol+" = ?"), id), &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, fmt.Errorf("%w: profile for %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return "", nil, fmt.Errorf("get profile: %w", err)
	}
	return owner, spec, nil
}

func putProfile(ctx context.Context, q provisioningExecer, table, keyCol, id string, spec *domain.ProfileSpec) error {
	settings, err := domain.EncodeSettings(spec.Settings)
	if err != nil {
		return fmt.Errorf("encode profile settings: %w", err)
	}
	routing, err := domain.EncodeRouting(spec.Routing)
	if err != nil {
		return fmt.Errorf("encode profile routing: %w", err)
	}
	spec.UpdatedAt = time.Now().UTC()
	_, err = q.ExecContext(ctx, profileQ(
		"INSERT INTO "+table+" ("+keyCol+`, account, preset, model, settings, routing, updated_by, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (`+keyCol+`) DO UPDATE SET account = excluded.account, preset = excluded.preset,
		   model = excluded.model, settings = excluded.settings, routing = excluded.routing,
		   updated_by = excluded.updated_by, updated_at = excluded.updated_at`),
		id, nullIfEmpty(spec.Account), nullIfEmpty(spec.Preset), spec.Model, settings, routing, spec.UpdatedBy,
		profileTS(spec.UpdatedAt))
	if err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: profile references a missing owner, account or preset", domain.ErrNotFound)
		}
		return fmt.Errorf("put profile: %w", err)
	}
	return nil
}

func (s *Store) deleteProfile(ctx context.Context, table, keyCol, id string) error {
	res, err := s.db.ExecContext(ctx, profileQ("DELETE FROM "+table+" WHERE "+keyCol+" = ?"), id)
	if err != nil {
		return fmt.Errorf("delete profile: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: profile for %q", domain.ErrNotFound, id)
	}
	return nil
}

func (s *Store) GetAgentProfile(ctx context.Context, agentID string) (*domain.AgentProfile, error) {
	owner, spec, err := s.getProfile(ctx, "agent_profiles", "agent_id", agentID)
	if err != nil {
		return nil, err
	}
	return &domain.AgentProfile{AgentID: owner, ProfileSpec: *spec}, nil
}

func (s *Store) PutAgentProfile(ctx context.Context, p *domain.AgentProfile) error {
	return putProfile(ctx, s.referringTo(p.AgentID), "agent_profiles", "agent_id", p.AgentID, &p.ProfileSpec)
}

func (s *Store) DeleteAgentProfile(ctx context.Context, agentID string) error {
	return s.deleteProfile(ctx, "agent_profiles", "agent_id", agentID)
}

func (s *Store) GetTeamProfile(ctx context.Context, teamID string) (*domain.TeamProfile, error) {
	owner, spec, err := s.getProfile(ctx, "team_profiles", "team_id", teamID)
	if err != nil {
		return nil, err
	}
	return &domain.TeamProfile{TeamID: owner, ProfileSpec: *spec}, nil
}

func (s *Store) PutTeamProfile(ctx context.Context, p *domain.TeamProfile) error {
	return putProfile(ctx, s.db, "team_profiles", "team_id", p.TeamID, &p.ProfileSpec)
}

func (s *Store) DeleteTeamProfile(ctx context.Context, teamID string) error {
	return s.deleteProfile(ctx, "team_profiles", "team_id", teamID)
}

// --- revisions ---

func (s *Store) GetProfileRevision(ctx context.Context, agentID string) (*domain.ProfileRevision, error) {
	r := &domain.ProfileRevision{AgentID: agentID}
	err := s.db.QueryRowContext(ctx, profileQ(
		"SELECT profile_revision, restart_requested_revision, resolved_hash FROM agent_profile_revisions WHERE agent_id = ?"),
		agentID).Scan(&r.ProfileRevision, &r.RestartRequestedRevision, &r.ResolvedHash)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get profile revision: %w", err)
	}
	return r, nil
}

func (s *Store) AdvanceProfileRevision(ctx context.Context, agentID, hash string, force, restart bool) (*domain.ProfileRevision, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit

	if _, err := tx.ExecContext(ctx, profileQ(
		"INSERT INTO agent_profile_revisions (agent_id) VALUES (?) ON CONFLICT (agent_id) DO NOTHING"), agentID); err != nil {
		if isForeignKeyViolation(err) {
			return nil, fmt.Errorf("%w: agent %q", domain.ErrNotFound, agentID)
		}
		return nil, fmt.Errorf("init profile revision: %w", err)
	}
	r := &domain.ProfileRevision{AgentID: agentID}
	if err := tx.QueryRowContext(ctx, profileQ(
		"SELECT profile_revision, restart_requested_revision, resolved_hash FROM agent_profile_revisions WHERE agent_id = ?"+profileForUpdate),
		agentID).Scan(&r.ProfileRevision, &r.RestartRequestedRevision, &r.ResolvedHash); err != nil {
		return nil, fmt.Errorf("read profile revision: %w", err)
	}
	if !force && r.ResolvedHash == hash {
		return r, tx.Commit()
	}
	r.ProfileRevision++
	r.ResolvedHash = hash
	if restart {
		r.RestartRequestedRevision = r.ProfileRevision
	}
	if _, err := tx.ExecContext(ctx, profileQ(
		`UPDATE agent_profile_revisions SET profile_revision = ?, restart_requested_revision = ?, resolved_hash = ?
		 WHERE agent_id = ?`),
		r.ProfileRevision, r.RestartRequestedRevision, r.ResolvedHash, agentID); err != nil {
		return nil, fmt.Errorf("advance profile revision: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return r, nil
}

// --- applied profile ---

func (s *Store) GetAppliedProfile(ctx context.Context, agentID string) (*domain.AppliedProfile, error) {
	var (
		rev      sql.NullInt64
		at       string
		runtimes string
		applied  = &domain.AppliedProfile{AgentID: agentID}
	)
	err := s.db.QueryRowContext(ctx, profileQ(
		`SELECT applied_profile_revision, applied_runtime, applied_harness, applied_model, applied_at, applied_runtimes
		 FROM agent_profile_revisions WHERE agent_id = ?`), agentID).
		Scan(&rev, &applied.Runtime, &applied.Harness, &applied.Model, &at, &runtimes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get applied profile: %w", err)
	}
	if !rev.Valid {
		return nil, nil
	}
	applied.Revision = rev.Int64
	if runtimes != "" {
		applied.Runtimes = strings.Split(runtimes, ",")
	}
	if at != "" {
		if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
			applied.AppliedAt = t.UTC()
		}
	}
	return applied, nil
}

func (s *Store) RecordAppliedProfile(ctx context.Context, a *domain.AppliedProfile) error {
	if a.AppliedAt.IsZero() {
		a.AppliedAt = time.Now().UTC()
	}
	_, err := s.referringTo(a.AgentID).ExecContext(ctx, profileQ(
		`INSERT INTO agent_profile_revisions
		   (agent_id, applied_profile_revision, applied_runtime, applied_harness, applied_model, applied_at, applied_runtimes)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (agent_id) DO UPDATE SET
		   applied_profile_revision = excluded.applied_profile_revision,
		   applied_runtime = excluded.applied_runtime, applied_harness = excluded.applied_harness,
		   applied_model = excluded.applied_model, applied_at = excluded.applied_at,
		   applied_runtimes = excluded.applied_runtimes`),
		a.AgentID, a.Revision, a.Runtime, a.Harness, a.Model, a.AppliedAt.UTC().Format(time.RFC3339Nano), strings.Join(a.Runtimes, ","))
	if err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: agent %q", domain.ErrNotFound, a.AgentID)
		}
		return fmt.Errorf("record applied profile: %w", err)
	}
	return nil
}
