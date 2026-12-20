-- A complete model report marks the models it leaves out as unavailable
-- instead of deleting them: a profile that uses one keeps its metadata. NULL
-- means the model is available. A hidden preset hides the models it matches
-- (an admin's choice that a live report cannot undo).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE discovered_models ADD COLUMN unavailable_since TIMESTAMPTZ;
ALTER TABLE model_presets ADD COLUMN hidden BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE discovered_models DROP COLUMN unavailable_since;
ALTER TABLE model_presets DROP COLUMN hidden;
-- +goose StatementEnd
