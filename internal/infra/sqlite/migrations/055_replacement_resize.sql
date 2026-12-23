-- A replacement that resized the stopped VM to its wake spec's size, or
-- tried to, records the old and new size and Nexus's reason for a refusal
-- (JSON domain.VMResize; NULL: no resize).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_replacements ADD COLUMN resize TEXT;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_replacements DROP COLUMN resize;
-- +goose StatementEnd
