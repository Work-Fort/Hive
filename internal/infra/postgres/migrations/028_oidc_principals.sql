-- Humans observed authenticating with OIDC tokens: their subject, username,
-- and token groups. Authorization guards use them to keep agents from taking
-- human names and to recognize admins whose rights come from token groups.

-- +goose Up
-- +goose StatementBegin
CREATE TABLE oidc_principals (
    subject      TEXT PRIMARY KEY,
    username     TEXT NOT NULL DEFAULT '',
    groups_json  TEXT NOT NULL DEFAULT '[]',
    last_seen_at TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX idx_oidc_principals_username ON oidc_principals(username);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS oidc_principals;
-- +goose StatementEnd
