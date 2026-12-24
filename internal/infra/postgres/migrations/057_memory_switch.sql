-- The memory switch of teams and projects (decision 0047): 'enabled' (the
-- default) or 'disabled'. With memory disabled, provisioning returns no memory
-- for the agents of the team or project and memory writes are refused.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE teams ADD COLUMN memory TEXT NOT NULL DEFAULT 'enabled';
ALTER TABLE projects ADD COLUMN memory TEXT NOT NULL DEFAULT 'enabled';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE projects DROP COLUMN memory;
ALTER TABLE teams DROP COLUMN memory;
-- +goose StatementEnd
