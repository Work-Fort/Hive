-- What the local-mode seed leaves behind. The row also marks the database as
-- initialized, so that an emptied policy cannot be seeded again.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE local_mode (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    issuer         TEXT NOT NULL,
    jwks_url       TEXT NOT NULL,
    audience       TEXT NOT NULL,
    human_sub      TEXT NOT NULL,
    worker_prefix  TEXT NOT NULL,
    worker_team_id TEXT NOT NULL,
    initialized_at TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS local_mode;
-- +goose StatementEnd
