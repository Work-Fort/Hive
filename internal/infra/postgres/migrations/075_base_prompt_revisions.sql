-- The revision of a base prompt, for writes that must not overwrite a later one
-- (workfort.hive.v1 base_prompt_api.proto). It starts at 1 and goes up with
-- every change; updated_by made that change and is empty for prompts from before
-- this migration. Old versions are not kept.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE base_prompts ADD COLUMN revision INTEGER NOT NULL DEFAULT 1;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE base_prompts ADD COLUMN updated_by TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE base_prompts DROP COLUMN updated_by;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE base_prompts DROP COLUMN revision;
-- +goose StatementEnd
