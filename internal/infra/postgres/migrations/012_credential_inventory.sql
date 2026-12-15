-- +goose Up
-- +goose StatementBegin
CREATE TABLE credential_inventory (
    source       TEXT NOT NULL,
    ref          TEXT NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (source, ref)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS credential_inventory;
-- +goose StatementEnd
