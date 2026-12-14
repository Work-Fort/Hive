-- +goose Up
-- +goose StatementBegin
CREATE TABLE policy_groups (
    name        TEXT PRIMARY KEY,
    description TEXT NOT NULL DEFAULT '',
    protected   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE policy_group_members (
    group_name TEXT NOT NULL REFERENCES policy_groups(name) ON DELETE CASCADE,
    principal  TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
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
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE policy_meta (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    revision   BIGINT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO policy_meta (id, revision, updated_at) VALUES (1, 1, NOW());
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
