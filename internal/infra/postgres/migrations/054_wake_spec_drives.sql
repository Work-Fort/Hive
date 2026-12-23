-- Further persistent drives of a wake spec (a workspace, a cache), attached
-- after the state and secrets drives when Hive recreates the agent's VM.
-- drives is a JSON array of {"id": ..., "read_only": ...}, in attach order.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_wake_specs ADD COLUMN drives TEXT NOT NULL DEFAULT '[]';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_wake_specs DROP COLUMN drives;
-- +goose StatementEnd
