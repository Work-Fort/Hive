-- +goose Up
-- +goose StatementBegin
CREATE TABLE policy_groups (
    name        TEXT PRIMARY KEY,
    description TEXT NOT NULL DEFAULT '',
    protected   INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE policy_group_members (
    group_name TEXT NOT NULL REFERENCES policy_groups(name) ON DELETE CASCADE,
    principal  TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (group_name, principal)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE policy_rules (
    id                TEXT PRIMARY KEY,
    team              TEXT NOT NULL,
    principals_json   TEXT NOT NULL,
    capabilities_json TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE policy_meta (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    revision   BIGINT NOT NULL DEFAULT 1,
    updated_at TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO policy_meta (id, revision, updated_at) VALUES (1, 1, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS policy_meta;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS policy_rules;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS policy_group_members;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS policy_groups;
-- +goose StatementEnd
