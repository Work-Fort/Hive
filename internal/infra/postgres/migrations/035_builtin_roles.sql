-- Built-in roles ship inside the Hive binary (for example "onboarding").
-- Hive ensures them on every start and updates them in place when the
-- embedded bundle version is newer. The API treats them as read-only.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE roles ADD COLUMN builtin BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE roles ADD COLUMN builtin_version INTEGER NOT NULL DEFAULT 0;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE roles DROP COLUMN builtin_version;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE roles DROP COLUMN builtin;
-- +goose StatementEnd
