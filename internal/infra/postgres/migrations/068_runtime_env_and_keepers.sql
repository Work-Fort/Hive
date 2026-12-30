-- The environment variables of each runtime and the default keepers, which
-- were the flags --runtime-env, --default-keeper and --default-login-keeper.
-- Runtime names are stored in lower case. A runtime without variables keeps
-- its row in runtime_env. A row in setting_imports says that the one-time
-- import of a setting is over, so that nothing deleted comes back.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE runtime_env (
    runtime    TEXT PRIMARY KEY,
    updated_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE runtime_env_vars (
    runtime   TEXT NOT NULL REFERENCES runtime_env(runtime) ON DELETE CASCADE,
    env_key   TEXT NOT NULL,
    env_value TEXT NOT NULL,
    PRIMARY KEY (runtime, env_key)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE keeper_settings (
    id                   INTEGER PRIMARY KEY CHECK (id = 1),
    default_keeper       TEXT NOT NULL DEFAULT '',
    default_login_keeper TEXT NOT NULL DEFAULT '',
    updated_by           TEXT NOT NULL DEFAULT '',
    updated_at           TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE setting_imports (
    setting  TEXT PRIMARY KEY,
    ended_at TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE setting_imports;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE keeper_settings;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE runtime_env_vars;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE runtime_env;
-- +goose StatementEnd
