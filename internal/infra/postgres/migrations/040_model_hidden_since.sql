-- When a preset was switched to hidden: the "since" of a hidden model in the
-- model issues. Set when hidden is switched on, cleared when it is switched
-- off; other edits leave it alone.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE model_presets ADD COLUMN hidden_since TIMESTAMPTZ;
UPDATE model_presets SET hidden_since = updated_at WHERE hidden ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE model_presets DROP COLUMN hidden_since;
-- +goose StatementEnd
