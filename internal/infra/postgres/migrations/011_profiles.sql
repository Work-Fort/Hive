-- +goose Up
-- +goose StatementBegin
CREATE TABLE provider_accounts (
    name           TEXT PRIMARY KEY,
    kind           TEXT NOT NULL,
    base_url       TEXT NOT NULL DEFAULT '',
    credential_ref TEXT NOT NULL DEFAULT '',
    runtime        TEXT NOT NULL DEFAULT '',
    harness        TEXT NOT NULL DEFAULT '',
    provider       TEXT NOT NULL DEFAULT '',
    description    TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE model_presets (
    name             TEXT PRIMARY KEY,
    provider_pattern TEXT NOT NULL DEFAULT '',
    model_pattern    TEXT NOT NULL DEFAULT '',
    priority         INTEGER NOT NULL DEFAULT 100,
    settings         TEXT NOT NULL DEFAULT '{}',
    description      TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE discovered_models (
    account        TEXT NOT NULL REFERENCES provider_accounts(name) ON DELETE CASCADE,
    model_id       TEXT NOT NULL,
    display_name   TEXT NOT NULL DEFAULT '',
    context_window BIGINT NOT NULL DEFAULT 0,
    discovered_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (account, model_id)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE agent_profiles (
    agent_id   TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    account    TEXT REFERENCES provider_accounts(name),
    preset     TEXT REFERENCES model_presets(name),
    model      TEXT NOT NULL DEFAULT '',
    settings   TEXT NOT NULL DEFAULT '{}',
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE team_profiles (
    team_id    TEXT PRIMARY KEY REFERENCES teams(id) ON DELETE CASCADE,
    account    TEXT REFERENCES provider_accounts(name),
    preset     TEXT REFERENCES model_presets(name),
    model      TEXT NOT NULL DEFAULT '',
    settings   TEXT NOT NULL DEFAULT '{}',
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE agent_profile_revisions (
    agent_id                   TEXT PRIMARY KEY REFERENCES agents(id) ON DELETE CASCADE,
    profile_revision           BIGINT NOT NULL DEFAULT 0,
    restart_requested_revision BIGINT NOT NULL DEFAULT 0,
    resolved_hash              TEXT NOT NULL DEFAULT ''
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_profile_revisions;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS team_profiles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_profiles;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS discovered_models;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS model_presets;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS provider_accounts;
-- +goose StatementEnd
