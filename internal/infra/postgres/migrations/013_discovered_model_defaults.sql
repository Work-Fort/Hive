-- +goose Up
-- +goose StatementBegin
ALTER TABLE discovered_models ADD COLUMN default_settings TEXT NOT NULL DEFAULT '{}';
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE discovered_models ADD COLUMN features TEXT NOT NULL DEFAULT '[]';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE discovered_models DROP COLUMN features;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE discovered_models DROP COLUMN default_settings;
-- +goose StatementEnd
