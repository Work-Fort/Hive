-- Model tiers and the scaffold memory load. A model preset may carry a tier (frontier, standard, basic; empty = not set, resolved as
-- standard). Memory documents may have load scaffold.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE model_presets ADD COLUMN tier TEXT NOT NULL DEFAULT '' CHECK (tier IN ('', 'frontier', 'standard', 'basic'));
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents
    DROP CONSTRAINT documents_load_mode_check,
    ADD CONSTRAINT documents_load_mode_check CHECK (load_mode IN ('always', 'reference', 'scaffold'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
UPDATE documents SET load_mode = 'reference' WHERE load_mode = 'scaffold';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE documents
    DROP CONSTRAINT documents_load_mode_check,
    ADD CONSTRAINT documents_load_mode_check CHECK (load_mode IN ('always', 'reference'));
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE model_presets DROP COLUMN tier;
-- +goose StatementEnd
