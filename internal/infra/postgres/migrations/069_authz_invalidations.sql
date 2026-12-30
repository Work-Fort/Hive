-- The log of authorization changes behind GET /v1/authz/invalidations/stream
-- (workfort.hive.v1 authz_invalidation.proto). It has only the IDs of what
-- changed. stream_epoch is random per database, last_seq is the latest number
-- given out, and rows up to dropped_through are no longer kept.
--
-- A transaction updates authz_invalidation_state last, right before its commit:
-- numbers are then in commit order, and the row can't be part of a deadlock.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE authz_invalidation_state (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    stream_epoch    TEXT NOT NULL,
    last_seq        BIGINT NOT NULL DEFAULT 0,
    dropped_through BIGINT NOT NULL DEFAULT 0
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO authz_invalidation_state (id, stream_epoch) VALUES (1, replace(gen_random_uuid()::text, '-', ''));
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE authz_invalidations (
    seq           BIGINT PRIMARY KEY,
    occurred_at   TIMESTAMPTZ NOT NULL,
    kind          TEXT NOT NULL,
    owner         TEXT NOT NULL DEFAULT '',
    device_kind   TEXT NOT NULL DEFAULT '',
    device_serial TEXT NOT NULL DEFAULT '',
    agent_id      TEXT NOT NULL DEFAULT '',
    team_id       TEXT NOT NULL DEFAULT ''
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE authz_invalidations;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE authz_invalidation_state;
-- +goose StatementEnd
