-- The display name (OIDC "name" claim) of each observed OIDC principal, shown
-- by the principal directory (GET /v1/directory/principals). '' when the token
-- carried no name.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE oidc_principals ADD COLUMN display_name TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE oidc_principals DROP COLUMN display_name;
-- +goose StatementEnd
