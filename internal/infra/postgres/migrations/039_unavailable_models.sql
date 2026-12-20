-- A complete model report marks the models it leaves out as unavailable
-- instead of deleting them: a profile that uses one keeps its metadata. NULL
-- means the model is available.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE discovered_models ADD COLUMN unavailable_since TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE discovered_models DROP COLUMN unavailable_since;
-- +goose StatementEnd
