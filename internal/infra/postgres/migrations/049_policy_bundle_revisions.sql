-- +goose Up
-- +goose StatementBegin
CREATE TABLE policy_bundle_revisions (
    revision         BIGINT PRIMARY KEY,
    sha256           TEXT NOT NULL,
    snapshot_json    TEXT NOT NULL,
    created_by       TEXT NOT NULL DEFAULT '',
    note             TEXT NOT NULL DEFAULT '',
    rolled_back_from BIGINT,
    created_at       TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS policy_bundle_revisions;
-- +goose StatementEnd
