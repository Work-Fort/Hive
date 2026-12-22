-- +goose Up
-- +goose StatementBegin
CREATE TABLE policy_bundles (
    name        TEXT PRIMARY KEY,
    label       TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    grants_json TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE policy_bundle_assignments (
    id          TEXT PRIMARY KEY,
    bundle      TEXT NOT NULL REFERENCES policy_bundles(name),
    target      TEXT NOT NULL,
    scope_json  TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX idx_policy_bundle_assignments_bundle ON policy_bundle_assignments(bundle);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE policy_bundles_meta (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    revision   BIGINT NOT NULL DEFAULT 1,
    updated_at TEXT NOT NULL
);
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO policy_bundles_meta (id, revision, updated_at) VALUES (1, 1, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS policy_bundles_meta;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS policy_bundle_assignments;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS policy_bundles;
-- +goose StatementEnd
