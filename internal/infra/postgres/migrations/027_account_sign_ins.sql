-- Sign-in of subscription accounts: the account's keeper principal and one
-- sign-in row per account (state, open request, encrypted delivery).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE provider_accounts ADD COLUMN keeper TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE account_sign_ins (
    account           TEXT PRIMARY KEY REFERENCES provider_accounts(name) ON DELETE CASCADE,
    state             TEXT NOT NULL DEFAULT 'sign_in_required',
    connected         BOOLEAN NOT NULL DEFAULT FALSE,
    reason            TEXT NOT NULL DEFAULT '',
    request           TEXT,
    sealed_request_id TEXT,
    sealed            TEXT,
    sealed_at         TIMESTAMPTZ,
    updated_at        TIMESTAMPTZ NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS account_sign_ins;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE provider_accounts DROP COLUMN keeper;
-- +goose StatementEnd
